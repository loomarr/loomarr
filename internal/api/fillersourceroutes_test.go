package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/api"
	fillerapi "github.com/loomarr/loomarr/internal/api/filler"
	setupapi "github.com/loomarr/loomarr/internal/api/setup"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/records"
)

func sourceReq(t *testing.T, method, url, body, token string) *http.Response {
	t.Helper()
	var rdr *bytes.Reader
	if body == "" {
		rdr = bytes.NewReader(nil)
	} else {
		rdr = bytes.NewReader([]byte(body))
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

// Registering a source records that it EXISTS and is allowed. It must not download anything —
// that is the ingest path, and a composed pull goes through the approval gate.
func TestAddFillerSource_RegistersEnabledAndDownloadsNothing(t *testing.T) {
	srv, st, ff := newFillerServer(t)

	res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
		`{"kind":"archive","uri":"https://archive.org/details/classic_tv_commercials","country":"us"}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var body struct {
		ID      string `json:"id"`
		Label   string `json:"label"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.ID != "archive:classic_tv_commercials" {
		t.Errorf("id = %q, want the parsed identifier", body.ID)
	}
	// ⚠ A Go bool zero-values to false, so a source registered "off" is the failure mode this
	// asserts against: it would sit in the UI switched off, never fetch, and look like a bug.
	if !body.Enabled {
		t.Error("a newly registered source is switched off")
	}
	if ff.syncs != 0 {
		t.Errorf("registering triggered %d syncs — it must download nothing", ff.syncs)
	}

	// ⚠ Counted over the REGISTERED rows, not the whole table. V37's migration seeds the two
	// config-backed singletons (`folder`, `library`) so the flat list can still say "not
	// configured", so a total-row count would be asserting on the migration rather than on what
	// this request did.
	got := registeredSources(t, st)
	if len(got) != 1 {
		t.Fatalf("store holds %d registered sources, want 1", len(got))
	}
	if !got[0].Enabled {
		t.Error("persisted source is disabled")
	}
	if got[0].Geography != (pod.Geography{Country: "US"}) {
		t.Errorf("persisted geography = %+v", got[0].Geography)
	}
}

// registeredSources returns the DOWNLOADABLE rows — archive collections and YouTube playlists —
// skipping the folder/library rows migration 00029 materialises on every install, so a test
// asserting "this request registered one source" is not really asserting on the migration.
//
// ⚠ Since V38c an operator can ADD folders and libraries too (§10), so this no longer means
// "everything the operator added". A test about those kinds must read the whole table; see
// TestAddFillerSource_AcceptsFoldersAndLibraries.
func registeredSources(t *testing.T, st records.Combined) []records.FillerSource {
	t.Helper()
	all, err := st.ListFillerSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []records.FillerSource
	for _, s := range all {
		if s.Kind != "folder" && s.Kind != "library" {
			out = append(out, s)
		}
	}
	return out
}

// An unparseable paste must be refused, not turned into a row that can never fetch.
func TestAddFillerSource_RefusesSomethingThatIsNotACollection(t *testing.T) {
	srv, st, _ := newFillerServer(t)

	res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
		`{"kind":"archive","uri":"https://example.com/some/page"}`, adminToken)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	if got := registeredSources(t, st); len(got) != 0 {
		t.Errorf("stored %d sources for an unparseable uri", len(got))
	}
}

// V37: YouTube is a registrable source kind, not only an ingest URL. The pre-V37 handler
// hardcoded kind="archive" and ran every URI through `archiveIdentifier`, which rejects anything
// containing a dot — so a playlist URL 400'd with a message about archive.org collections.
func TestAddFillerSource_RegistersAYouTubePlaylist(t *testing.T) {
	srv, st, _ := newFillerServer(t)

	res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
		`{"kind":"youtube","uri":"https://www.youtube.com/playlist?list=PL123"}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	got := registeredSources(t, st)
	if len(got) != 1 {
		t.Fatalf("registered %d sources, want 1", len(got))
	}
	if got[0].Kind != "youtube" {
		t.Errorf("kind = %q, want youtube", got[0].Kind)
	}
	// ⚠ The row id is namespaced by kind. With one table holding both vocabularies, a bare
	// identifier lets a YouTube row silently UPSERT over an archive row that parsed to the
	// same string.
	if got[0].ID == "" || got[0].ID[:8] != "youtube:" {
		t.Errorf("id = %q, want a youtube:-namespaced id", got[0].ID)
	}
}

// ⚠ Registration is STRICTER than ingest, deliberately. `clipfetch.KindForURL` defaults an
// unknown host to YouTube because yt-dlp handles the widest set of sites — right for an admin
// pasting one URL and watching it work, wrong for a row that persists and fetches unattended.
//
// The host check is exact for a security reason as well as a correctness one: "youtube.com.evil
// .test" CONTAINS the string, and a substring check would register an attacker-chosen host.
func TestAddFillerSource_RefusesANearMissYouTubeHost(t *testing.T) {
	srv, st, _ := newFillerServer(t)

	for _, uri := range []string{
		"https://youtube.com.evil.test/playlist?list=PL1",
		"https://notyoutube.com/playlist?list=PL1",
		"https://example.com/watch?v=abc",
		// A bare host identifies nothing to fetch.
		"https://youtube.com",
	} {
		res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
			`{"kind":"youtube","uri":"`+uri+`"}`, adminToken)
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", uri, res.StatusCode)
		}
	}
	if got := registeredSources(t, st); len(got) != 0 {
		t.Errorf("stored %d sources for URLs that are not YouTube", len(got))
	}
}

// Folders and libraries are ADDABLE (§10 V38c). ⚠ Refusing them as config-backed singletons
// would be the opposite rule: V38c allows many of each, and the maintainer's 2026-08-02 decision
// returned `library` to being scanned for real — so the dialog offering three kinds must not be
// refused by two of them.
func TestAddFillerSource_AcceptsFoldersAndLibraries(t *testing.T) {
	srv, st, _ := newFillerServer(t)

	for _, tc := range []struct{ kind, uri, want string }{
		{"folder", "/data/other", "/data/other"},
		// Cleaned, so a trailing slash does not create a second row watching one directory —
		// the duplicate the dropped singleton index no longer prevents.
		{"folder", "/mnt/ads/", "/mnt/ads"},
		// A library source is a folder of the household's library (#2151 decision 36).
		{"library", "/media/commercials/", "/media/commercials"},
	} {
		res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
			`{"kind":"`+tc.kind+`","uri":"`+tc.uri+`"}`, adminToken)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s %q: status = %d, want 200", tc.kind, tc.uri, res.StatusCode)
		}
	}

	// ⚠ Read the WHOLE table, not registeredSources — that helper filters out `folder` and
	// `library` as config-backed singletons, which is the very assumption this test disproves.
	all, err := st.ListFillerSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var folders, libraries int
	for _, s := range all {
		switch s.Kind {
		case "folder":
			folders++
		case "library":
			libraries++
		}
	}
	// Two ADDED folders plus whatever migration 00029 seeded — the point is that a second folder
	// is now possible at all, which the singleton index used to forbid.
	if folders < 2 {
		t.Errorf("folder rows = %d, want at least the 2 just added — many folders is the V38c change", folders)
	}
	if libraries < 1 {
		t.Errorf("library rows = %d, want at least the 1 just added", libraries)
	}
}

// A folder path must be ABSOLUTE and must not need cleaning. A relative path resolves against
// Loomarr's working directory — an implementation detail that differs between a container and a
// `go run` — so "ads" would silently mean different directories in dev and in production, and the
// only symptom would be an empty catalog.
func TestAddFillerSource_RefusesUnusableFolderPaths(t *testing.T) {
	srv, st, _ := newFillerServer(t)

	before := len(registeredSources(t, st))
	for _, uri := range []string{
		"ads",          // relative
		"data/filler",  // relative
		"/data/../etc", // needs cleaning; not what the operator typed
		"/",            // scanning the filesystem root
		"   ",          // blank
	} {
		res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
			`{"kind":"folder","uri":"`+uri+`"}`, adminToken)
		if res.StatusCode != http.StatusBadRequest && res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%q: status = %d, want 400", uri, res.StatusCode)
		}
	}
	if got := len(registeredSources(t, st)); got != before {
		t.Errorf("registered sources went %d → %d — an unusable folder path was stored", before, got)
	}
}

// The switch flips the column, and — the part worth pinning — leaves the clips alone. The
// Sources tab tells the operator "clips already in the catalog stay put"; that is a promise.
func TestSetFillerSourceEnabled_DisablingKeepsTheClips(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	ctx := context.Background()
	if err := st.UpsertFillerSource(ctx, records.NewFillerSource("classic", "archive", "classic", "Classic", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	seedClip(t, st, "classic/ad.mp4", "commercial", 1992, "kids", "toys")

	res := sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/classic", `{"enabled":false}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}

	got := registeredSources(t, st)
	if len(got) != 1 {
		t.Fatalf("registered sources = %d, want 1", len(got))
	}
	if got[0].Enabled {
		t.Error("source still enabled after being switched off")
	}
	if _, err := st.GetClip(ctx, "classic/ad.mp4"); err != nil {
		t.Errorf("disabling a source removed its clip: %v — the switch is not a delete", err)
	}
}

// #5142: a source Loomarr switched on stays Loomarr's through an edit that doesn't name the switch,
// and becomes the operator's when they add it themselves. An edit that names nothing is refused.
func TestSetFillerSourceEnabled_OnlyNamingTheSwitchTakesItFromLoomarr(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	ctx := context.Background()
	offered := filler.CuratedSource{Kind: "archive", Target: "classic_tv_commercials", Label: "Classic", Notes: "n"}
	id := offered.SourceID()
	if _, err := st.OfferCuratedSources(ctx, filler.CuratedList{Version: "v1", Sources: []filler.CuratedSource{offered}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SwitchCuratedSources(ctx, nil, map[string]bool{id: true}); err != nil {
		t.Fatal(err)
	}
	expect := func(when string, reason records.SwitchReason, country string) {
		t.Helper()
		got := registeredSources(t, st)
		if len(got) != 1 || !got[0].Enabled || got[0].SwitchedOnFor != reason || got[0].Geography.Country != country {
			t.Fatalf("%s: sources = %+v, want one on, switched on for %q, covering %q", when, got, reason, country)
		}
	}

	if res := sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/"+id, `{"geography":{"country":"CA"}}`, adminToken); res.StatusCode != http.StatusOK {
		t.Fatalf("change the area: status = %d, want 200", res.StatusCode)
	}
	expect("after an area-only edit", records.SwitchedForChannels, "CA")

	if res := sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/"+id, `{}`, adminToken); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("change nothing: status = %d, want 422", res.StatusCode)
	}

	if res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
		`{"kind":"archive","uri":"https://archive.org/details/classic_tv_commercials","country":"us"}`, adminToken); res.StatusCode != http.StatusOK {
		t.Fatalf("add it by hand: status = %d, want 200", res.StatusCode)
	}
	expect("after adding it by hand", "", "US")
}

// A curated source arrives switched off. Adding it by hand is asking for it, so it is switched on.
func TestAddFillerSource_SwitchesOnOneAlreadyOffered(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	offered := filler.CuratedSource{Kind: "archive", Target: "classic_tv_commercials", Label: "Classic", Notes: "n"}
	if _, err := st.OfferCuratedSources(context.Background(), filler.CuratedList{Version: "v1", Sources: []filler.CuratedSource{offered}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources",
		`{"kind":"archive","uri":"https://archive.org/details/classic_tv_commercials"}`, adminToken); res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if got := registeredSources(t, st); len(got) != 1 || !got[0].Enabled {
		t.Fatalf("sources = %+v, want the added one on", got)
	}
}

// A row with no work behind it gets no switch, and asking for one is refused rather than
// silently accepted. Storing a flag nothing reads is how a control that changes nothing ships.
//
// ⚠ `library` USED TO BE IN THIS LIST and no longer is. V35 refused it because nothing scanned a
// media-server library; V38c restored the scan (§10), so the row has real work to stop and a real
// switch.
//
// ⚠ **`remote` used to be the case this test pinned, and it was pinning a guard that could not
// fire.** V37 retired the container, so from that point no read model could produce the id and no
// client could send it — the guard read as protection while protecting nothing, and this test
// stayed green by asserting a 409 for a row that did not exist. V51c replaces it with the derived
// PROVIDER nodes, which are real ids the read model emits on every request, so the same guard now
// covers a case an operator can actually reach.
//
// The container reasoning was right all along and is unchanged: a group's children carry the
// switches, so storing a flag on the group would be a control that changes nothing.
func TestSetFillerSourceEnabled_RefusesRowsWithNothingToStop(t *testing.T) {
	srv, _, _ := newFillerServer(t)

	for _, id := range []string{"provider:archive", "provider:youtube"} {
		res := sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/"+id, `{"enabled":false}`, adminToken)
		if res.StatusCode != http.StatusConflict {
			t.Errorf("%s: status = %d, want 409", id, res.StatusCode)
		}
	}
}

// Per-source fetch overrides (§10 V38c). ⚠ THREE distinct states, all reachable, because a busy
// archive collection and a small playlist want different numbers and one global figure serves
// neither. The store column is nullable for this reason; this test proves the HTTP layer can
// actually express what the column can hold — the columns shipped in an earlier V38c step with
// no route reaching them, which is the declared-but-unconsumed shape §15 forbids.
func TestSetFillerSourceFetchPolicy_ThreeStatesAllReachable(t *testing.T) {
	srv, st, _ := newFillerServerWithConfig(t, nil, func(key string) string {
		if key == "filler.home_country" {
			return "US"
		}
		return ""
	})
	ctx := context.Background()
	source := records.NewFillerSource("classic", "archive", "classic", "Classic", time.Now().UTC())
	source.Geography.Country = "US"
	if err := st.UpsertFillerSource(ctx, source); err != nil {
		t.Fatal(err)
	}

	sourceByID := func(id string) records.FillerSource {
		t.Helper()
		all, err := st.ListFillerSources(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range all {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("source %q not found", id)
		return records.FillerSource{}
	}

	// 1. A custom policy — poll this source on its own schedule.
	res := sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/classic",
		`{"enabled":true,"automaticDownloads":{"mode":"custom","everySeconds":900,"maxPerCheck":5}}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	got := sourceByID("classic")
	if got.FetchEverySeconds == nil || *got.FetchEverySeconds != 900 {
		t.Errorf("FetchEverySeconds = %v, want 900", got.FetchEverySeconds)
	}
	if got.FetchMaxPerRun == nil || *got.FetchMaxPerRun != 5 {
		t.Errorf("FetchMaxPerRun = %v, want 5", got.FetchMaxPerRun)
	}
	// The resolved behaviour, not just the column: 900s wins over the global.
	if every, ok := got.FetchEvery(time.Hour); !ok || every != 15*time.Minute {
		t.Errorf("FetchEvery = %v/%v, want 15m and pollable", every, ok)
	}
	var projected fillerapi.FillerSourceDTO
	for _, row := range sourcesFrom(t, srv) {
		if row.ID == "classic" {
			projected = row
		}
	}
	if projected.AutomaticDownloads == nil || projected.AutomaticDownloads.Mode != "custom" ||
		projected.AutomaticDownloads.EverySeconds != 900 || projected.AutomaticDownloads.MaxPerCheck != 5 {
		t.Fatalf("projected automatic downloads = %+v, want custom 900s/5", projected.AutomaticDownloads)
	}
	if projected.AutomaticDownloads.Summary != "Every 15 minutes, up to 5 clips each check." {
		t.Fatalf("summary = %q, want server-authored custom policy", projected.AutomaticDownloads.Summary)
	}
	if projected.AutomaticDownloads.NextCheckAt == "" {
		t.Fatal("next automatic check is absent for an enabled, due custom source")
	}

	// A source switch changes only enabled. It must not silently clear timing hidden in the sheet.
	res = sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/classic", `{"enabled":false}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("switch-only status = %d, want 200", res.StatusCode)
	}
	got = sourceByID("classic")
	if got.FetchEverySeconds == nil || *got.FetchEverySeconds != 900 || got.FetchMaxPerRun == nil || *got.FetchMaxPerRun != 5 {
		t.Fatalf("switch-only PATCH changed policy to %v/%v", got.FetchEverySeconds, got.FetchMaxPerRun)
	}

	// 2. Never — explicit and distinct from inheriting defaults.
	res = sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/classic",
		`{"enabled":true,"automaticDownloads":{"mode":"never"}}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	got = sourceByID("classic")
	if got.FetchEverySeconds == nil || *got.FetchEverySeconds != 0 {
		t.Fatalf("FetchEverySeconds = %v, want a stored 0 (never)", got.FetchEverySeconds)
	}
	if _, ok := got.FetchEvery(time.Hour); ok {
		t.Error("a source set to never-fetch is still pollable — 0 was read as 'inherit'")
	}
	for _, row := range sourcesFrom(t, srv) {
		if row.ID == "classic" {
			projected = row
		}
	}
	if projected.AutomaticDownloads == nil || projected.AutomaticDownloads.Mode != "never" ||
		projected.AutomaticDownloads.NextCheckAt != "" ||
		projected.AutomaticDownloads.Summary != "Doesn’t download automatically. You can still look for clips yourself." {
		t.Fatalf("never policy projection = %+v", projected.AutomaticDownloads)
	}
	// Never clears the custom cap; it is irrelevant while automatic downloads are off and defaults
	// should be restored if the operator later switches back to them.
	if got.FetchMaxPerRun != nil {
		t.Errorf("FetchMaxPerRun = %v, want nil — an omitted field means inherit", *got.FetchMaxPerRun)
	}

	// 3. Cleared back to inheriting the global. This is a real action an operator takes, so it
	// must be expressible — an override that can be set but never removed is a one-way door.
	res = sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/classic",
		`{"enabled":true,"automaticDownloads":{"mode":"defaults"}}`, adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	got = sourceByID("classic")
	if got.FetchEverySeconds != nil || got.FetchMaxPerRun != nil {
		t.Errorf("overrides = %v/%v, want both nil — the source cannot be returned to the global",
			got.FetchEverySeconds, got.FetchMaxPerRun)
	}
	if every, ok := got.FetchEvery(time.Hour); !ok || every != time.Hour {
		t.Errorf("FetchEvery = %v/%v, want the global hour back", every, ok)
	}
}

// ⚠ `maxPerCheck: 0` is REFUSED, not stored. "Fetch nothing per check" is what never already
// says, and letting it be said twice invites the two to disagree —
// a source scheduled to poll but capped at nothing looks enabled and does nothing.
func TestSetFillerSourceFetchPolicy_RefusesAZeroCap(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	ctx := context.Background()
	if err := st.UpsertFillerSource(ctx,
		records.NewFillerSource("classic", "archive", "classic", "Classic", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}

	res := sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/classic",
		`{"enabled":true,"automaticDownloads":{"mode":"custom","everySeconds":900,"maxPerCheck":0}}`, adminToken)
	if res.StatusCode != http.StatusUnprocessableEntity && res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want a validation refusal", res.StatusCode)
	}
}

func TestListFillerSources_ProjectsDurableRetryAsTheNextAutomaticCheck(t *testing.T) {
	// The fetch cadence is unanswered, so it reads the declared default of 6h.
	srv, st, _ := newFillerServerWithRuntimeConfig(t, nil, mapSettings{"filler.home_country": "US"}, nil)
	ctx := t.Context()
	src := records.NewFillerSource("retrying", "archive", "retrying", "Retrying", time.Now().UTC())
	if err := st.UpsertFillerSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	claimAt := time.Now().UTC().Truncate(time.Second)
	leaseUntil := claimAt.Add(30 * time.Minute)
	claimed, err := st.ClaimFillerSourceCheck(ctx, src.ID, time.Time{}, claimAt, leaseUntil)
	if err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	retryAt := claimAt.Add(45 * time.Minute)
	if err := st.FailFillerSourceCheck(ctx, src.ID, leaseUntil, retryAt); err != nil {
		t.Fatal(err)
	}

	for _, row := range sourcesFrom(t, srv) {
		if row.ID != src.ID {
			continue
		}
		if row.AutomaticDownloads == nil || row.AutomaticDownloads.NextCheckAt != retryAt.Format(time.RFC3339) {
			t.Fatalf("automatic downloads = %+v, want retry at %s", row.AutomaticDownloads, retryAt.Format(time.RFC3339))
		}
		return
	}
	t.Fatal("retrying source was not projected")
}

// Deleting forgets the registration. ⚠ It must NOT take the clips: they are real files, already
// tagged and possibly pinned into a channel.
func TestDeleteFillerSource_ForgetsTheSourceNotTheClips(t *testing.T) {
	srv, st, _ := newFillerServer(t)
	ctx := context.Background()
	if err := st.UpsertFillerSource(ctx, records.NewFillerSource("classic", "archive", "classic", "Classic", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	seedClip(t, st, "classic/ad.mp4", "commercial", 1992, "kids", "toys")

	if res := sourceReq(t, http.MethodDelete, srv.URL+"/v1/filler/sources/classic", "", adminToken); res.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", res.StatusCode)
	}
	if got := registeredSources(t, st); len(got) != 0 {
		t.Errorf("%d registered sources remain", len(got))
	}
	if _, err := st.GetClip(ctx, "classic/ad.mp4"); err != nil {
		t.Errorf("deleting a source removed its clip: %v", err)
	}
}

// The derived rows describe configuration; deleting one would have to mean "unset filler.dir",
// which belongs in Settings where the consequence is legible.
func TestDeleteFillerSource_RefusesTheDerivedRows(t *testing.T) {
	srv, _, _ := newFillerServer(t)

	// ⚠ `remote` is NOT in this list any more (V37). It was the CONTAINER row the archive
	// collections nested under; the flat list has no container, so there is no such id to
	// protect — it 404s as an unknown source, which is the honest answer.
	for _, id := range []string{"folder", "library"} {
		res := sourceReq(t, http.MethodDelete, srv.URL+"/v1/filler/sources/"+id, "", adminToken)
		if res.StatusCode != http.StatusConflict {
			t.Errorf("%s: status = %d, want 409", id, res.StatusCode)
		}
	}
}

// §19 negatives: these routes name filesystem paths and change what gets downloaded.
func TestFillerSourceRoutes_RequireAdmin(t *testing.T) {
	srv, _, _ := newFillerServer(t)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/v1/filler/sources", `{"uri":"classic"}`},
		{http.MethodGet, "/v1/filler/providers/archive/suggestions?q=classic", ""},
		{http.MethodPost, "/v1/filler/providers/archive/resolve", `{"input":"classic"}`},
		{http.MethodPatch, "/v1/filler/sources/classic", `{"enabled":false}`},
		{http.MethodDelete, "/v1/filler/sources/classic", ""},
	} {
		res := sourceReq(t, tc.method, srv.URL+tc.path, tc.body, "")
		if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusNoContent {
			t.Errorf("%s %s succeeded with no credential (%d)", tc.method, tc.path, res.StatusCode)
		}
	}
}

// An operator-added folder or library RENDERS as its own row (§10 V38c).
//
// ⚠ The list used to skip the `folder` and `library` KINDS wholesale, because migration 00029
// materialises one seeded row of each whose live state comes from configuration — emitting the
// stored copy too would list the drop-folder twice. Correct while there was exactly one of each;
// once V38c made them addable, that filter hid every source an operator added. They would POST,
// get a 200, and never see the row again.
func TestListFillerSources_ShowsOperatorAddedFoldersAndLibraries(t *testing.T) {
	srv, _, _ := newFillerServer(t)

	for _, body := range []string{
		`{"kind":"folder","uri":"/mnt/extra-ads"}`,
		`{"kind":"library","uri":"/media/commercials"}`,
	} {
		if res := sourceReq(t, http.MethodPost, srv.URL+"/v1/filler/sources", body, adminToken); res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", body, res.StatusCode)
		}
	}

	res := sourceReq(t, http.MethodGet, srv.URL+"/v1/filler/sources", "", adminToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var body struct {
		Sources []struct {
			ID         string `json:"id"`
			Kind       string `json:"kind"`
			Target     string `json:"target"`
			Switchable bool   `json:"switchable"`
			Removable  bool   `json:"removable"`
		} `json:"sources"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	byTarget := map[string]bool{}
	for _, s := range body.Sources {
		byTarget[s.Target] = true
	}
	if !byTarget["/mnt/extra-ads"] {
		t.Errorf("the added folder is missing from %d rows — an operator adds a source and never sees it", len(body.Sources))
	}
	if !byTarget["/media/commercials"] {
		t.Error("the added library is missing from the list")
	}

	// ⚠ The configured drop-folder must still appear EXACTLY ONCE. The skip exists to stop the
	// seeded row double-listing it, and narrowing that skip must not have reopened it.
	seen := 0
	for _, s := range body.Sources {
		if s.ID == "folder" || s.Target == "/data/filler" {
			seen++
		}
	}
	if seen > 1 {
		t.Errorf("the drop-folder appears %d times — the seeded row is double-listing", seen)
	}

	// An added library is a real source doing real work, so it has a switch and can be forgotten.
	for _, s := range body.Sources {
		if s.Target == "/media/commercials" {
			if !s.Switchable {
				t.Error("an added library has no switch — V38c made it scanned, so there is work to stop")
			}
			if !s.Removable {
				t.Error("an added library cannot be removed")
			}
		}
	}
}

// ⚠ An UNCONFIGURED source offers no "Fetch now". The seeded YouTube row ships with an empty uri
// — §10 forbids Loomarr recommending a playlist, so the operator brings one — and the button was
// offered anyway because the DTO asked "does the ingest route exist" (a fact about the INSTALL)
// rather than "does this row have anything to fetch". A control that cannot work is worse than no
// control, and this is the shape §10 forbids by name.
func TestListFillerSources_NoFetchButtonWithNothingToFetch(t *testing.T) {
	srv, st, _ := newFillerServerWithConfig(t, nil, func(key string) string {
		if key == "filler.home_country" {
			return "US"
		}
		return ""
	})
	ctx := context.Background()

	// A YouTube row with no playlist yet — exactly how migration 00034 seeds it.
	unconfigured := records.NewFillerSource("youtube", "youtube", "", "YouTube", time.Now().UTC())
	if err := st.UpsertFillerSource(ctx, unconfigured); err != nil {
		t.Fatal(err)
	}
	// And one that IS configured, so this test cannot pass by reporting false for everything.
	if err := st.UpsertFillerSource(ctx,
		records.NewFillerSource("youtube:PL1", "youtube", "https://www.youtube.com/playlist?list=PL1",
			"My playlist", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}

	res := sourceReq(t, http.MethodGet, srv.URL+"/v1/filler/sources", "", adminToken)
	var body struct {
		Sources []struct {
			ID        string `json:"id"`
			Fetchable bool   `json:"fetchable"`
		} `json:"sources"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	byID := map[string]bool{}
	for _, s := range body.Sources {
		byID[s.ID] = s.Fetchable
	}
	if byID["youtube"] {
		t.Error("an unconfigured YouTube row offers Fetch now — there is no playlist to enumerate")
	}
	if !byID["youtube:PL1"] {
		t.Error("a configured playlist cannot be fetched — the guard is too broad")
	}
}

func TestListFillerSources_ProjectsInheritedLocationAndReadiness(t *testing.T) {
	srv, st, _ := newFillerServerWithConfig(t, nil, func(key string) string {
		return map[string]string{"filler.home_country": "US", "filler.home_place": "4560349"}[key]
	})
	ctx := context.Background()

	inherited := records.NewFillerSource("archive:inherited", "archive", "inherited", "Inherited", time.Now().UTC())
	if err := st.UpsertFillerSource(ctx, inherited); err != nil {
		t.Fatal(err)
	}
	overridden := records.NewFillerSource("archive:canada", "archive", "canada", "Canada", time.Now().UTC())
	overridden.Geography = pod.Geography{Country: "CA"}
	if err := st.UpsertFillerSource(ctx, overridden); err != nil {
		t.Fatal(err)
	}

	res := sourceReq(t, http.MethodGet, srv.URL+"/v1/filler/sources", "", adminToken)
	var body struct {
		Sources []struct {
			ID               string   `json:"id"`
			Readiness        string   `json:"readiness"`
			Ready            bool     `json:"ready"`
			LocationSource   string   `json:"locationSource"`
			EffectiveCountry string   `json:"effectiveCountry"`
			Actions          []string `json:"actions"`
		} `json:"sources"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	byID := map[string]struct {
		readiness, source, country string
		ready                      bool
		actions                    []string
	}{}
	for _, row := range body.Sources {
		byID[row.ID] = struct {
			readiness, source, country string
			ready                      bool
			actions                    []string
		}{row.Readiness, row.LocationSource, row.EffectiveCountry, row.Ready, row.Actions}
	}
	// A source inherits the installation country; the household's place is not a source's.
	got := byID["archive:inherited"]
	if !got.ready || got.readiness != "ready" || got.source != "installation" ||
		got.country != "US" || !slices.Contains(got.actions, "fetch") {
		t.Fatalf("inherited source projection = %+v", got)
	}
	got = byID["archive:canada"]
	if got.ready || got.readiness != "out_of_area" || got.source != "source" {
		t.Fatalf("overridden source projection = %+v", got)
	}
}

// pinnedFolderSettings refuses every write the way an environment-pinned key does.
type pinnedFolderSettings struct{ *fakeSettings }

func (pinnedFolderSettings) Patch(_ context.Context, edits map[string]string, _ string) []setupapi.SettingResult {
	out := make([]setupapi.SettingResult, 0, len(edits))
	for key := range edits {
		out = append(out, setupapi.SettingResult{Key: key, Status: "pinned"})
	}
	return out
}

// A refused edit saves nothing. The drop-folder's switch is a setting, and the environment can pin
// it; the PATCH then answers 409. It used to write the coverage first, so the operator was told
// "that switch is set by the environment" about an edit that had in fact changed the source's
// country, and nothing on the page said so.
func TestSetFillerSourceEnabled_RefusedFolderSwitchLeavesTheCoverageAlone(t *testing.T) {
	st := openTestStore(t, t.TempDir()+"/pinned.db")
	t.Cleanup(func() { _ = st.Close() })
	clearSeededSources(t, st)
	ctx := context.Background()
	if err := st.UpsertFillerSource(ctx, records.NewFillerSource("folder", "folder", "/data/filler", "Drop folder", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFillerSourceGeography(ctx, "folder", pod.Geography{Country: "US"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.Router(slog.New(slog.DiscardHandler), api.Options{
		Store:    st,
		Auth:     testAuthorizer{},
		Log:      slog.New(slog.DiscardHandler),
		Settings: pinnedFolderSettings{&fakeSettings{}},
	}))
	t.Cleanup(srv.Close)

	res := sourceReq(t, http.MethodPatch, srv.URL+"/v1/filler/sources/folder",
		`{"enabled":false,"geography":{"country":"CA"}}`, adminToken)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for an environment-pinned switch", res.StatusCode)
	}
	got, err := st.ListFillerSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Geography.Country != "US" {
		t.Fatalf("sources after a refused edit = %+v, want the country still US", got)
	}
}

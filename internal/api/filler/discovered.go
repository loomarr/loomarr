package filler

// DiscoveredClip is one candidate the operator could add (§10, V33).
//
// ⚠ NOT a ClipDTO: nothing has been downloaded, so it has no path and no tags — only what the
// source knows about it. Reusing ClipDTO would advertise fields that are structurally
// unavailable at this stage.
//
// ⚠ DurationMS and Height are absent from a SEARCH and filled by a follow-up enrich call (V35),
// so a client must treat them as arriving late rather than as missing. They are on this struct
// rather than a separate type because a row gains them in place.
type DiscoveredClip struct {
	// ID is the source's identifier — what an ingest would be given to fetch it.
	ID string `json:"id"`
	// Title as the source has it; may be empty, in which case a client shows the id.
	Title string `json:"title,omitempty"`
	// Year the source catalogued it under; 0 when it declares none, which is common.
	//
	// ⚠ A WEAK hint, never a clip's era. It is when the ITEM was catalogued — for a
	// compilation upload that is often the upload year, not the broadcast year — which is the
	// same trap §10 records for yt-dlp's `upload_date`.
	Year int `json:"year,omitempty"`
	// URL is the item's page, so an operator can look at it before adding it.
	URL string `json:"url"`
	// Date is the source's catalogued date (RFC3339), absent when it declares none.
	//
	// ⚠ Carries Year's weak-hint caveat, and the live data shows it: one pinned item is dated
	// 1996 while archive.org's `publicdate` for it is 2023. Rendered for a human to read;
	// never used to set a clip's era.
	Date string `json:"date,omitempty"`
	// DurationMS is the item's runtime. ⚠ ABSENT means unknown, never zero-length — archive.org
	// has not probed every item's files, and a client must render "—" rather than "0:00", which
	// would claim the clip is empty. Costs a per-item metadata call (see clipfetch.enrich).
	DurationMS int `json:"durationMs,omitempty"`
	// Height is the best available derivative's vertical resolution, rendered as a quality hint
	// ("480p"). Absent means unknown, on the same terms as DurationMS.
	Height int `json:"height,omitempty"`
	// ThumbnailURL is archive.org's own item thumbnail. Free — a stable URL pattern needing no
	// API call — which is why it is built here rather than fetched.
	ThumbnailURL string `json:"thumbnailUrl,omitempty"`
	// EmbedURL plays the item in its provider's own player; absent when it cannot be embedded.
	EmbedURL string `json:"embedUrl,omitempty"`
}

// DiscoveredClipStats is what a per-item metadata call learns about one result (§10, V35) —
// the two fields a search cannot afford to include.
//
// ⚠ A separate type rather than reusing DiscoveredClip, because the enrich response must not be
// able to CONTRADICT the search: returning whole clips would let a second call disagree about a
// title or a URL the client already rendered, and there is no rule for which one wins. This
// carries only what the metadata call is authoritative for.
type DiscoveredClipStats struct {
	// DurationMS is the runtime. ⚠ Only ever present when known: an id archive.org has not
	// probed is OMITTED from the map, never returned as 0, since 0 and "unknown" render
	// differently and only one of them is true.
	DurationMS int `json:"durationMs,omitempty"`
	// Height is the best derivative's vertical resolution — the "480p" quality hint.
	Height int `json:"height,omitempty"`
}

package filler

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/loomarr/loomarr/internal/filler/acquisition"
	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/split"
)

type consumedAcquisitionAuthority struct {
	artifact acquisition.Artifact
}

func (a *consumedAcquisitionAuthority) AcquisitionArtifactForClip(
	_ context.Context,
	_, clipHash string,
) (acquisition.Artifact, bool, error) {
	return a.artifact, clipHash == a.artifact.ClipHash, nil
}

func (a *consumedAcquisitionAuthority) AcquisitionHasArtifacts(_ context.Context, acquisitionID string) (bool, error) {
	return acquisitionID == a.artifact.AcquisitionID, nil
}

func (a *consumedAcquisitionAuthority) AcquiredBytes(_ context.Context, acquisitionID, sha256 string) (acquisition.Artifact, bool, error) {
	return a.artifact, acquisitionID == a.artifact.AcquisitionID && sha256 == a.artifact.MediaSHA256, nil
}

func (a *consumedAcquisitionAuthority) UpsertAcquisitionArtifacts(
	_ context.Context,
	artifacts []acquisition.Artifact,
) error {
	if len(artifacts) == 1 {
		a.artifact = artifacts[0]
	}
	return nil
}

type consumedV66Fixture struct {
	syncer       *Syncer
	authority    *consumedAcquisitionAuthority
	clip         cliplibrary.RawClip
	masterPath   string
	playbackPath string
}

func newConsumedV66Fixture(t *testing.T) consumedV66Fixture {
	t.Helper()
	root := t.TempDir()
	sourcePath := filepath.Join(root, "source.mp4")
	if err := os.WriteFile(sourcePath, []byte("exact acquired source bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceSHA, sourceBytes, err := asset.FileSHA256(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	sourceHash, err := asset.ClipID(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	masterRel := filepath.ToSlash(filepath.Join(
		split.MediaAssetRootName, asset.MasterDirName, sourceSHA[:2], sourceSHA[2:4], sourceSHA+".mp4",
	))
	masterPath := filepath.Join(root, filepath.FromSlash(masterRel))
	if err := os.MkdirAll(filepath.Dir(masterPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(sourcePath, masterPath); err != nil {
		t.Fatal(err)
	}

	playbackHash := writeContentAddressedClip(t, root, []byte("conditioned playback derivative"), ".mp4")
	playbackRel := filepath.ToSlash(cliplibrary.ClipRelPath(playbackHash, ".mp4"))
	playbackPath := filepath.Join(root, filepath.FromSlash(playbackRel))
	playbackSHA, playbackBytes, err := asset.FileSHA256(playbackPath)
	if err != nil {
		t.Fatal(err)
	}

	manifest := screeningSubjectManifest(t)
	manifest.SourceMaster = asset.Identity{
		Role: asset.RoleSourceMaster, SHA256: sourceSHA, Bytes: sourceBytes,
		ClipHash: sourceHash, Path: masterRel,
	}
	manifest.Evidence = nil
	manifest.Playback.Asset = asset.Identity{
		Role: asset.RolePlayback, SHA256: playbackSHA, Bytes: playbackBytes,
		ClipHash: playbackHash, Path: playbackRel,
	}
	manifest.Playback.InputSHA256 = sourceSHA
	if err := manifest.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := asset.WriteSidecarTags(playbackPath, asset.SidecarTags{
		SourceID: "archive:classic", AcquisitionID: "acq-1", MediaAssets: &manifest,
	}, true); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1_800_000_000, 0).UTC()
	authority := &consumedAcquisitionAuthority{artifact: acquisition.Artifact{
		ID: "artifact-1", AcquisitionID: "acq-1", SourceID: "archive:classic",
		Provider: "archive", SourceURL: "https://archive.example/details/one",
		MediaPath: "retired-intake-name.mp4", MediaSHA256: sourceSHA, MediaBytes: sourceBytes,
		ClipHash: playbackHash, State: acquisition.ArtifactConsumed, CompletedAt: now, UpdatedAt: now,
	}}
	syncer := &Syncer{dir: root, acquisitions: authority, now: func() time.Time { return now }}
	return consumedV66Fixture{
		syncer: syncer, authority: authority,
		clip:       cliplibrary.RawClip{ID: playbackHash, Path: playbackRel},
		masterPath: masterPath, playbackPath: playbackPath,
	}
}

func TestAuthorizeAcquisitionAcceptsConsumedPlaybackBoundToExactSourceMaster(t *testing.T) {
	fixture := newConsumedV66Fixture(t)

	artifact, found, err := fixture.syncer.authorizeAcquisition(t.Context(), fixture.clip)
	if err != nil || !found || artifact.State != acquisition.ArtifactConsumed {
		t.Fatalf("consumed V66 acquisition = %+v, found=%v, error=%v", artifact, found, err)
	}
	if fixture.authority.artifact.State != acquisition.ArtifactConsumed || fixture.authority.artifact.RepairReason != "" {
		t.Fatalf("consumed V66 acquisition was moved to repair: %+v", fixture.authority.artifact)
	}
}

// A Ready clip's master is released (#3855): the file is gone and the sidecar keeps its digest
// with no path. The next scan must neither send the acquisition to repair nor lose the path the
// acquisition last recorded.
func TestAuthorizeAcquisitionAcceptsAReleasedSourceMaster(t *testing.T) {
	fixture := newConsumedV66Fixture(t)
	tags, ok := asset.ReadSidecarTags(fixture.playbackPath)
	if !ok {
		t.Fatal("fixture sidecar unreadable")
	}
	tags.MediaAssets.SourceMaster.Path = ""
	if err := asset.WriteSidecarTags(fixture.playbackPath, tags, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fixture.masterPath); err != nil {
		t.Fatal(err)
	}
	before := fixture.authority.artifact.MediaPath

	artifact, found, err := fixture.syncer.authorizeAcquisition(t.Context(), fixture.clip)
	if err != nil || !found || artifact.State != acquisition.ArtifactConsumed {
		t.Fatalf("released-master acquisition = %+v, found=%v, error=%v", artifact, found, err)
	}
	if got := fixture.authority.artifact; got.State == acquisition.ArtifactRepair || got.MediaPath != before {
		t.Fatalf("released-master acquisition record = %+v, want consumed with media path %q kept", got, before)
	}
}

func TestAuthorizeAcquisitionDoesNotRecoverDriftedConsumedV66Assets(t *testing.T) {
	tests := []struct {
		name string
		path func(consumedV66Fixture) string
	}{
		{name: "source master", path: func(f consumedV66Fixture) string { return f.masterPath }},
		{name: "playback derivative", path: func(f consumedV66Fixture) string { return f.playbackPath }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newConsumedV66Fixture(t)
			path := test.path(fixture)
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body[0] ^= 0xff
			if err := os.WriteFile(path, body, 0o600); err != nil {
				t.Fatal(err)
			}

			_, found, err := fixture.syncer.authorizeAcquisition(t.Context(), fixture.clip)
			if err == nil || !found {
				t.Fatalf("drifted V66 acquisition found=%v, error=%v", found, err)
			}
			if fixture.authority.artifact.State != acquisition.ArtifactRepair || fixture.authority.artifact.RepairReason == "" {
				t.Fatalf("drifted V66 acquisition escaped repair: %+v", fixture.authority.artifact)
			}
		})
	}
}

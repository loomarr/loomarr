package upkeep

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/split"
	"github.com/loomarr/loomarr/internal/media/tools"
)

// UnnamedEvery is how often a pass looks for files nothing names. The look walks the whole asset
// tree and reads every clip's sidecar, and leftovers appear only as often as an encode fails.
const UnnamedEvery = 24 * time.Hour

// EvidenceRest is how old an evidence copy nothing names must be to go. The copy is built before its
// clip's sidecar names it, so a young one may only be waiting to be named.
const EvidenceRest = 7 * 24 * time.Hour

// releaseUnnamed sets aside the originals and evidence copies nothing leads back to (#5126). The
// transcode rung saves both before the clip's sidecar names them, so an encode that fails leaves
// files no other step can find: they stay when the clip is let go, and count against the budget.
//
// An original is the only copy of what was downloaded, so it goes only when the provenance beside it
// names a clip Loomarr fetched and has already let go. An evidence copy is rebuilt from its original
// at need and carries no provenance, so age decides. Neither goes while a sidecar cannot be read,
// since that one might name it.
func (j *Job) releaseUnnamed(ctx context.Context, res *Result) error {
	if now := j.now(); !j.lookedForUnnamed.IsZero() && now.Sub(j.lookedForUnnamed) < UnnamedEvery {
		return nil
	}
	masters, err := j.retainedMedia(ctx, asset.MasterDirName)
	if err != nil {
		return err
	}
	evidence, err := j.retainedMedia(ctx, split.MediaEvidenceDirName)
	if err != nil {
		return err
	}
	if len(masters)+len(evidence) == 0 {
		j.lookedForUnnamed = j.now()
		return nil
	}
	// The files are listed before the sidecars are read, so one saved and named in between is named.
	// A clip on disk the catalog does not list yet, as after a database restore, still names its files.
	filed, err := j.filedClips(ctx)
	if err != nil {
		return err
	}
	referenced, err := j.referencedAssets(ctx, filed...)
	if err != nil {
		return err
	}
	if len(referenced.Unreadable()) > 0 {
		return nil
	}
	sources, err := j.store.ListSplitSources(ctx)
	if err != nil {
		return err
	}
	unnamed := func(rel string) bool { return !referenced.Named(rel) && !slices.Contains(sources, rel) }
	for _, rel := range masters {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !unnamed(rel) {
			continue
		}
		gone, err := j.clipLetGo(ctx, rel)
		if err != nil {
			return err
		}
		if gone {
			j.setUnnamedAside(rel, res)
		}
	}
	builtBy := j.now().Add(-EvidenceRest)
	for _, rel := range evidence {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !unnamed(rel) {
			continue
		}
		if info, err := os.Lstat(j.full(rel)); err == nil && info.ModTime().Before(builtBy) {
			j.setUnnamedAside(rel, res)
		}
	}
	j.lookedForUnnamed = j.now()
	return nil
}

// retainedMedia lists the media files of one asset tree by their path under the clip folder.
func (j *Job) retainedMedia(ctx context.Context, tree string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(j.full(path.Join(split.MediaAssetRootName, tree)), func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !d.Type().IsRegular() || strings.HasSuffix(full, ".info.json") {
			return nil
		}
		rel, err := filepath.Rel(j.clipDir, full)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out, err
}

// filedClips is the id of every clip with a sidecar in the clip folder. A folder that cannot be read
// is an error, since the clips in it might name anything.
func (j *Job) filedClips(ctx context.Context) ([]string, error) {
	var out []string
	err := filepath.WalkDir(j.clipDir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			// Clips are filed in folders of two hex digits, so nothing else at the top can hold one.
			if filepath.Dir(full) == filepath.Clean(j.clipDir) && len(d.Name()) != 2 {
				return filepath.SkipDir
			}
			return nil
		}
		id, isSidecar := strings.CutSuffix(d.Name(), ".info.json")
		if _, err := cliplibrary.ClipPath(j.clipDir, id, ""); isSidecar && err == nil {
			out = append(out, id)
		}
		return nil
	})
	return out, err
}

// clipLetGo reports whether the provenance beside an original names a clip Loomarr fetched, let go,
// and has not put back on the conveyor.
func (j *Job) clipLetGo(ctx context.Context, rel string) (bool, error) {
	tags, ok := asset.ReadSidecarTags(j.full(rel))
	if !ok || tags.MediaAssets == nil || tags.MediaAssets.SourceMaster.ClipHash == "" {
		return false, nil
	}
	row, found, err := j.store.GetClipPipeline(ctx, tags.MediaAssets.SourceMaster.ClipHash)
	if err != nil {
		return false, err
	}
	return found && row.AcquisitionID != "" && !row.FilesDeletedAt.IsZero() && row.Disposition.Terminal(), nil
}

// setUnnamedAside moves a leftover and the provenance beside it to quarantine. The media goes first:
// while it is in place, its provenance is what identifies it.
func (j *Job) setUnnamedAside(rel string, res *Result) {
	full := j.full(rel)
	info, err := os.Lstat(full)
	if err != nil {
		return
	}
	for _, f := range []string{full, tools.SidecarPathFor(full)} {
		if err := j.bin.Put([]string{f})[f]; err != nil {
			j.warn("upkeep: a file no clip names could not be moved to quarantine, so it stays where it is", "file", f, "err", err)
			return
		}
		if f == full {
			res.Unnamed++
			res.UnnamedBytes += info.Size()
		}
	}
}

func (j *Job) full(rel string) string { return filepath.Join(j.clipDir, filepath.FromSlash(rel)) }

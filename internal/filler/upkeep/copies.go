package upkeep

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/loomarr/loomarr/internal/filler/asset"
	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/identity"
	"github.com/loomarr/loomarr/internal/media/tools"
)

// CopyRest is how long a copy's files stay in place once it is off the catalog, whatever the Tunarr lists
// say (#5169). A break may have been assembled with it just before, and a list that reconcile was about to
// send then is not seen. Quarantine is no help there: it moves the file away.
const CopyRest = 24 * time.Hour

// releaseCopies sets aside the files of every copy the identity job merged into a better one, or the
// defect floor retired, at least CopyRest ago. One still on a Tunarr channel's list stays until it is
// off: reconcile writes a live channel's list every few minutes, but not a paused one's, which Tunarr
// goes on airing. The lists are the ones the pass began with, since a copy off the catalog joins none.
//
// What is on disk says which copies still have files, so a move that failed or was cut short is tried
// again, however long ago the copy went.
func (j *Job) releaseCopies(ctx context.Context, res *Result) error {
	hashes, err := j.store.ListRetiredCopies(ctx, j.now().UTC().Add(-CopyRest))
	if err != nil {
		return err
	}
	var referenced *identity.AssetRefs
	var waits error
	for _, hash := range hashes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, full, found := j.copyFile(hash)
		if !found {
			continue
		}
		if j.listsErr != nil || j.lists[hash] {
			waits = j.listsErr
			continue
		}
		if _, state := asset.ReadSidecarTagsState(full); state == asset.SidecarInvalid {
			// Nobody can mend the sidecar of a copy that is on no page, and while it is there no original
			// can be told to be unshared. An original it named stays behind.
			if _, ok := j.moveAside(hash, full, []string{full, tools.SidecarPathFor(full)}); ok {
				res.Quarantined++
				res.Copies++
			}
			continue
		}
		if referenced == nil {
			if referenced, err = j.referencedAssets(ctx); err != nil {
				return err
			}
		}
		// An encode can file a merged copy's very bytes again, as a clip of its own.
		if clip, found, err := j.store.GetClip(ctx, hash); err != nil {
			return err
		} else if found && clip.RemovedAt.IsZero() {
			continue
		}
		if _, ok := j.putAside(hash, rel, full, referenced); ok {
			res.Quarantined++
			res.Copies++
		}
	}
	return waits
}

// restingCopies is how many bytes of files wait out CopyRest. They go within a day whatever else does.
func (j *Job) restingCopies(ctx context.Context) (int64, error) {
	now := j.now().UTC()
	all, err := j.store.ListRetiredCopies(ctx, now)
	if err != nil {
		return 0, err
	}
	rested, err := j.store.ListRetiredCopies(ctx, now.Add(-CopyRest))
	if err != nil {
		return 0, err
	}
	due := make(map[string]bool, len(rested))
	for _, hash := range rested {
		due[hash] = true
	}
	var referenced *identity.AssetRefs
	var size int64
	for _, hash := range all {
		if due[hash] {
			continue
		}
		rel, full, found := j.copyFile(hash)
		if !found {
			continue
		}
		if referenced == nil {
			if referenced, err = j.referencedAssets(ctx); err != nil {
				return 0, err
			}
		}
		tags, _ := asset.ReadSidecarTags(full)
		files, err := identity.OwnFiles(j.clipDir, rel, tags, referenced)
		if err != nil {
			continue // its files don't go while it is so
		}
		for _, f := range files {
			if info, err := os.Stat(f); err == nil {
				size += info.Size()
			}
		}
	}
	return size, nil
}

// copyFile is where a retired copy's files are, from the clip folder and in full, or found is false when
// it has none left.
func (j *Job) copyFile(hash string) (rel, full string, found bool) {
	rel, found, err := cliplibrary.FiledClip(j.clipDir, hash)
	if err != nil {
		j.warn("upkeep: a retired copy's files could not be looked for; the next pass tries again", "clip", hash, "err", err)
		return "", "", false
	}
	return rel, filepath.Join(j.clipDir, filepath.FromSlash(rel)), found
}

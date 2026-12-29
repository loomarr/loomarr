package upkeep

import (
	"context"
	"path/filepath"
	"time"

	"github.com/loomarr/loomarr/internal/filler/cliplibrary"
	"github.com/loomarr/loomarr/internal/filler/identity"
)

// CopyRest is how long a copy's files stay in place once it is off the catalog. A Tunarr channel's list
// has the copy until reconcile writes it again, every few minutes while Tunarr is up, and until then
// Tunarr may open the file for a break (#5169). Quarantine is no help there: it moves the file away.
const CopyRest = 24 * time.Hour

// releaseCopies sets aside the files of every copy the identity job merged into a better one, or the
// defect floor retired, at least CopyRest ago. Neither copy can come back on air meanwhile: the store
// has it off the catalog for good.
//
// What is on disk says which copies still have files, so a move that failed or was cut short is tried
// again, however long ago the copy went.
func (j *Job) releaseCopies(ctx context.Context, res *Result) error {
	hashes, err := j.store.ListRetiredCopies(ctx, j.now().UTC().Add(-CopyRest))
	if err != nil {
		return err
	}
	var referenced *identity.AssetRefs
	for _, hash := range hashes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, found, err := cliplibrary.FiledClip(j.clipDir, hash)
		if err != nil {
			j.warn("upkeep: a retired copy's files could not be looked for; the next pass tries again", "clip", hash, "err", err)
			continue
		}
		if !found {
			continue
		}
		if referenced == nil {
			if referenced, err = j.referencedAssets(ctx); err != nil {
				return err
			}
		}
		if _, ok := j.putAside(hash, rel, filepath.Join(j.clipDir, filepath.FromSlash(rel)), referenced); ok {
			res.Quarantined++
			res.Copies++
		}
	}
	return nil
}

package storeadapter

import (
	"context"
	"errors"
	"time"

	"github.com/loomarr/loomarr/internal/filler/identity"
	"github.com/loomarr/loomarr/internal/filler/pipelinestate"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// Identity bridges the store → identity.Store (#2033). It translates the catalog listing, which
// carries admission time and what fetched each clip, and the merge record; the rest passes through.
type Identity struct {
	identityRows
	st IdentityStore
}

// NewIdentity returns the identity job's store over st.
func NewIdentity(st IdentityStore) Identity { return Identity{identityRows: st, st: st} }

func (a Identity) ListIdentityClips(ctx context.Context) ([]identity.IdentityClip, error) {
	clips, err := a.st.ListClips(ctx, clipstore.ClipFilter{IncludeHeld: true, IncludeComposites: true, IncludeRemoved: true})
	if err != nil {
		return nil, err
	}
	// A corrupt defect row is omitted and that copy ranks as unmeasured; the rest still rank.
	records, err := a.st.ListClipDefects(ctx)
	if err != nil && !errors.Is(err, clipstore.ErrCorruptClipDefects) {
		return nil, err
	}
	rows, err := a.st.ListClipPipelines(ctx, pipelinestate.PipelineFilter{})
	if err != nil {
		return nil, err
	}
	fetchedBy := make(map[string]string, len(rows))
	for _, row := range rows {
		fetchedBy[row.ClipHash] = row.AcquisitionID
	}
	out := make([]identity.IdentityClip, len(clips))
	for i, c := range clips {
		out[i] = identity.IdentityClip{Clip: c, AcquisitionID: fetchedBy[c.Hash]}
		if r, ok := records[c.Hash]; ok {
			out[i].Defects = &r
		}
	}
	return out, nil
}

func (a Identity) ListWantedCopies(ctx context.Context) ([]identity.WantedCopy, error) {
	wanted, err := a.st.ListWantedCopies(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]identity.WantedCopy, len(wanted))
	for i, w := range wanted {
		out[i] = identity.WantedCopy{ClipHash: w.ClipHash, Path: w.Path}
	}
	return out, nil
}

// HasAcquisition reports whether the database holds a download.
func (a Identity) HasAcquisition(ctx context.Context, id string) (bool, error) {
	_, err := a.st.GetAcquisitionRun(ctx, id, time.Now())
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (a Identity) MergeInferiorCopy(ctx context.Context, c identity.InferiorCopy) error {
	return a.st.MergeInferiorCopy(ctx, clipstore.InferiorCopy{
		ClipHash: c.ClipHash, SourceHash: c.SourceHash, SurvivorHash: c.SurvivorHash, DecidedAt: c.DecidedAt,
	})
}

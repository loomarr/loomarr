package storeadapter

import (
	"context"

	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
)

// Upkeep bridges the store to the upkeep job (#3855), which lets go of fetched rejects.
type Upkeep struct {
	upkeepRows
	st UpkeepStore
}

// NewUpkeep returns the upkeep job's store over st.
func NewUpkeep(st UpkeepStore) Upkeep { return Upkeep{upkeepRows: st, st: st} }

// GetClip reports an absent clip as not found rather than as an error.
func (a Upkeep) GetClip(ctx context.Context, hash string) (clipstore.Clip, bool, error) {
	return findClip(ctx, a.st, hash)
}

// ListReadyClips is the playable catalog.
func (a Upkeep) ListReadyClips(ctx context.Context) ([]clipstore.Clip, error) {
	return a.st.ListClips(ctx, clipstore.ClipFilter{})
}

// ListClipPaths is every catalogued path, held, composite and removed clips included.
func (a Upkeep) ListClipPaths(ctx context.Context) ([]string, error) {
	return listClipPaths(ctx, a.st)
}

// ListSplitSources is the file every waiting split proposal is cut from. A proposal that has not
// resolved its source yet names none.
func (a Upkeep) ListSplitSources(ctx context.Context) ([]string, error) {
	proposals, err := a.st.ListSplitProposals(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range proposals {
		if p.Source.Path != "" {
			out = append(out, p.Source.Path)
		}
	}
	return out, nil
}

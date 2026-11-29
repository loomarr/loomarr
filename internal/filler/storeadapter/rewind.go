package storeadapter

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/filler/splitjob"
	"github.com/loomarr/loomarr/internal/filler/splitstage"
)

// SplitProposalArtworkOwner is the image owner kind of a split proposal's segment artwork.
const SplitProposalArtworkOwner = "filler_split_proposal"

// DeleteSplitProposalArtwork drops the image references a split proposal's segments hold.
func DeleteSplitProposalArtwork(ctx context.Context, st imageRefDeleter, proposalID string) {
	if st == nil || proposalID == "" {
		return
	}
	// Best effort, matching channel deletion: the image GC is intentionally eventual and a
	// temporary orphan must never turn a successful proposal transaction into a false failure.
	_ = st.DeleteImageRefs(ctx, SplitProposalArtworkOwner, proposalID)
}

// Rewind bridges the store → filler.RewindStore — the invalidation seam behind
// re-running a stage (§10 V51b).
//
// ⚠ Every method here is an EXISTING single writer, called with the "not yet" value it already
// defines. Rewind introduces no new writer of any clip column, which is what keeps the
// single-writer story the store conformance suite pins.
type Rewind struct {
	rewindRows
	splitstage.ClipStore
	st splitProposalDeleter
}

// NewRewind returns the rewind seam over st.
func NewRewind(st RewindStore) Rewind {
	return Rewind{rewindRows: st, ClipStore: st, st: st}
}

// DeleteSplitProposal drops the proposal's artwork with it.
func (a Rewind) DeleteSplitProposal(ctx context.Context, id string) error {
	return deleteSplitProposal(ctx, a.st, id)
}

// deleteSplitProposal removes a proposal and, once it is gone, its artwork.
func deleteSplitProposal(ctx context.Context, st splitProposalDeleter, id string) error {
	err := st.DeleteSplitProposal(ctx, id)
	if err == nil {
		DeleteSplitProposalArtwork(ctx, st, id)
	}
	return err
}

// Sweep bridges the store → splitjob.SweepStore (§10 V54).
//
// ⚠ It exists for ONE translation: `records.SweepableProposal` → `splitjob.SweepableProposal`. The
// domain must not import the store (Tier 3), and the store's row type is a query result rather
// than a domain concept, so the two are deliberately separate structs with the same shape.
type Sweep struct {
	sweepRows
	st SweepStore
}

// NewSweep returns the split sweeper's store over st.
func NewSweep(st SweepStore) Sweep { return Sweep{sweepRows: st, st: st} }

func (a Sweep) ListSweepableSplitProposals(ctx context.Context, before time.Time) ([]splitjob.SweepableProposal, error) {
	rows, err := a.st.ListSweepableSplitProposals(ctx, before)
	if err != nil {
		return nil, err
	}
	out := make([]splitjob.SweepableProposal, len(rows))
	for i, r := range rows {
		out[i] = splitjob.SweepableProposal{
			ProposalID: r.ProposalID, ClipHash: r.ClipHash, ClipPath: r.ClipPath, Segments: r.Segments,
		}
	}
	return out, nil
}

// DeleteSplitProposal drops the proposal's artwork with it.
func (a Sweep) DeleteSplitProposal(ctx context.Context, id string) error {
	return deleteSplitProposal(ctx, a.st, id)
}

package proposalstore

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
	"github.com/loomarr/loomarr/internal/proposals"
)

// StatusReader is the proposal reads keyed by a proposal status. The status type belongs to the
// proposals domain, so the role sits beside the Store that implements it and the aggregate store
// embeds it without importing that domain.
type StatusReader interface {
	ListProposalsByStatus(ctx context.Context, status proposals.Status) ([]Proposal, error)
	// NewestProposalByStatusForJob is the binder's bind target: the most recent proposal for
	// one job in one status. Newest wins because a refine produces a newer approved proposal
	// for the same job and the channel must bind to THAT (§7). Indexed on job_id (00037).
	NewestProposalByStatusForJob(ctx context.Context, jobID string, status proposals.Status) (Proposal, error)
}

// SubmittedStatus is the status of a proposal still waiting on a decision.
const SubmittedStatus = proposals.Submitted

// IsApproved reports whether the proposal carries the approved decision.
func (p Proposal) IsApproved() bool { return p.Status == proposals.Approved }

// IsDenied reports whether the proposal carries the denied decision.
func (p Proposal) IsDenied() bool { return p.Status == proposals.Denied }

// AsDenied returns the proposal with the denied decision.
func (p Proposal) AsDenied() Proposal {
	p.Status = proposals.Denied
	return p
}

// NamedTitleKeys returns the provisioning key of every pick the proposal's lineup, acquisitions
// and alternates name. A pick whose identity does not resolve to a key is skipped.
func (p Proposal) NamedTitleKeys() []provision.Key {
	var keys []provision.Key
	for _, list := range p.pickLists() {
		for _, pick := range list {
			if key, err := pick.Key(); err == nil {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// NamedLibraryItemIDs returns the library item id of every pick the proposal names: its lineup,
// acquisitions, alternates and refused picks.
func (p Proposal) NamedLibraryItemIDs() []string {
	var ids []string
	for _, list := range p.pickLists() {
		for _, pick := range list {
			ids = append(ids, pick.LibraryItemID)
		}
	}
	for _, refused := range p.Body.Refused {
		ids = append(ids, refused.Item.LibraryItemID)
	}
	return ids
}

func (p Proposal) pickLists() [][]proposals.ProposalItem {
	return [][]proposals.ProposalItem{p.Body.Lineup, p.Body.Acquisitions, p.Body.Alternates}
}

// JobLock is what a decision's transaction learned from locking the job a proposal came from.
// The zero value is a job that does not exist.
type JobLock struct{ status proposals.JobStatus }

// LockJob reads the job's status under a row lock on q, so a revision cannot start between the
// read and the decision. A missing job returns sql.ErrNoRows and a zero JobLock.
func LockJob(ctx context.Context, q storedb.Querier, dialect storedb.Dialect, rebind storedb.Placeholder, jobID string) (JobLock, error) {
	var status proposals.JobStatus
	query := storedb.LockRows(dialect, `SELECT status FROM proposal_jobs WHERE id = ?`)
	if err := q.QueryRowContext(ctx, rebind(query), jobID).Scan(&status); err != nil {
		return JobLock{}, err
	}
	return JobLock{status: status}, nil
}

// RevisionActive reports whether the job is generating a replacement, which closes the approval
// gate until it settles.
func (l JobLock) RevisionActive() bool {
	return l.status == proposals.JobQueued || l.status == proposals.JobRunning
}

// RevisionFailed reports whether the job's replacement failed, leaving the earlier submitted
// proposal as the preserved fallback.
func (l JobLock) RevisionFailed() bool { return l.status == proposals.JobFailed }

// ResolveFailedRevision settles a failed revision Journey as done in the decision's transaction,
// leaving the failed Attempt in history.
func ResolveFailedRevision(ctx context.Context, q storedb.Querier, rebind storedb.Placeholder, jobID string, at time.Time) error {
	_, err := q.ExecContext(ctx, rebind(
		`UPDATE proposal_jobs
		    SET status='done', last_error='', failure_code='', failure_trace_json=NULL, updated_at=?
		  WHERE id=? AND status='failed'`), storedb.Epoch(at), jobID)
	return err
}

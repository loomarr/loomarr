package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/loomarr/loomarr/internal/library/provision"
	"github.com/loomarr/loomarr/internal/people/notifications"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
	"github.com/loomarr/loomarr/internal/platform/store/identitystore"
	"github.com/loomarr/loomarr/internal/platform/store/proposalstore"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
	"github.com/loomarr/loomarr/internal/proposals"
)

// ProposalApproval is the complete durable consequence of one approval decision.
// Titles are ordered because the first candidate for a key wins: an in-library
// available record precedes any acquisition copy of the same title.
type ProposalApproval struct {
	Proposal proposalstore.Proposal
	Titles   []provision.Record
	Channel  channelstore.Channel
}

type encodedApprovalTitle struct {
	record provision.Record
	json   string
}

// CommitProposalApproval is the approval gate's persistence boundary. The proposal
// compare-and-swap and every insert-only title write commit together or not at all.
func (s *sqlStore) CommitProposalApproval(ctx context.Context, commit ProposalApproval) (int, error) {
	return s.commitProposalApproval(ctx, commit, nil)
}

func (s *sqlStore) CommitProposalApprovalGuarded(
	ctx context.Context,
	commit ProposalApproval,
	guard ProposalApprovalGuard,
) (int, error) {
	if guard == nil {
		return 0, fmt.Errorf("approve proposal %s: guard is nil", commit.Proposal.ID)
	}
	return s.commitProposalApproval(ctx, commit, guard)
}

func (s *sqlStore) commitProposalApproval(
	ctx context.Context,
	commit ProposalApproval,
	guard ProposalApprovalGuard,
) (int, error) {
	if commit.Proposal.Status != proposals.Approved {
		return 0, fmt.Errorf("approve proposal %s: terminal status is %q", commit.Proposal.ID, commit.Proposal.Status)
	}
	if err := validateApprovalChannel(commit.Proposal, commit.Channel); err != nil {
		return 0, fmt.Errorf("approve proposal %s: %w", commit.Proposal.ID, err)
	}
	// Deduplicate before sorting so the caller's first candidate for a key still wins
	// (available lineup records intentionally precede acquisition copies). Sorting the
	// unique keys gives every concurrent Postgres transaction the same unique-index lock
	// order; opposite proposal order must not turn overlapping approvals into a deadlock.
	encoded := make([]encodedApprovalTitle, 0, len(commit.Titles))
	seen := make(map[provision.Key]bool, len(commit.Titles))
	for _, rec := range commit.Titles {
		if seen[rec.Key] {
			continue
		}
		if err := validateApprovalTitle(rec); err != nil {
			return 0, fmt.Errorf("approve proposal %s: %w", commit.Proposal.ID, err)
		}
		seen[rec.Key] = true
		blob, err := json.Marshal(rec.Title)
		if err != nil {
			return 0, fmt.Errorf("approve proposal %s: marshal title %s: %w", commit.Proposal.ID, rec.Key, err)
		}
		encoded = append(encoded, encodedApprovalTitle{record: rec, json: string(blob)})
	}
	sort.Slice(encoded, func(i, j int) bool { return encoded[i].record.Key < encoded[j].record.Key })

	orderKey := approvalOrderKey(commit.Proposal)
	if s.dialect == storedb.DialectSQLite {
		release, err := s.acquireSQLiteApprovalOrder(ctx, orderKey)
		if err != nil {
			return 0, err
		}
		defer release()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("approve proposal %s: begin: %w", commit.Proposal.ID, err)
	}
	defer func() { _ = tx.Rollback() }()

	switch s.dialect {
	case storedb.DialectSQLite:
		// The process semaphore above is the complete lock domain: SQLite is
		// explicitly single-instance.
	case storedb.DialectPostgres:
		const lockSQL = `SELECT pg_advisory_xact_lock(hashtextextended(current_database() || ':' || $1, 0))`
		if _, err := tx.ExecContext(ctx, lockSQL, "loomarr:proposal-approval:"+orderKey); err != nil {
			return 0, fmt.Errorf("approve proposal %s: acquire requester ordering: %w", commit.Proposal.ID, err)
		}
	default:
		return 0, fmt.Errorf("approve proposal %s: unsupported store dialect %q", commit.Proposal.ID, s.dialect)
	}

	if guard != nil {
		if err := guard(ctx, proposalApprovalTxReader{s: s, tx: tx}); err != nil {
			return 0, fmt.Errorf("approve proposal %s: guard: %w", commit.Proposal.ID, err)
		}
	}

	// Proposal revision and approval serialize on the stable Job row. Generating
	// a replacement temporarily closes the approval gate; a failed replacement
	// leaves the old submitted proposal intact and terminal, so it can be approved.
	jobStatusQuery := storedb.LockRows(s.dialect, `SELECT status FROM proposal_jobs WHERE id = ?`)
	var jobStatus proposals.JobStatus
	err = tx.QueryRowContext(ctx, s.ph(jobStatusQuery), commit.Proposal.JobID).Scan(&jobStatus)
	if err == nil && (jobStatus == proposals.JobQueued || jobStatus == proposals.JobRunning) {
		return 0, fmt.Errorf("%w: proposal %s", proposalstore.ErrProposalRevisionActive, commit.Proposal.ID)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("approve proposal %s: read job status: %w", commit.Proposal.ID, err)
	}

	p := commit.Proposal
	body, err := proposalstore.EncodeProposalBody(p)
	if err != nil {
		return 0, err
	}
	decidedBy, decidedVia := proposalstore.DecisionArgs(p)
	result, err := tx.ExecContext(ctx, s.ph(
		`UPDATE proposals SET status=?, created_by=`+proposalstore.MemberValue+`,
		   decided_by=`+proposalstore.MemberValue+`, decided_via=?, deny_reason=?,
		   mod_summary=?, note=?, proposal_json=?, approved_at=?, updated_at=?
		 WHERE id=? AND status='submitted'`),
		p.Status, p.CreatedBy, decidedBy, decidedVia, p.DenyReason, p.ModSummary, p.Note,
		body, epoch(p.ApprovedAt), epoch(p.UpdatedAt), p.ID)
	if err != nil {
		return 0, fmt.Errorf("approve proposal %s: %w", p.ID, err)
	}
	if err := proposalDecisionResult(ctx, tx, s.ph(`SELECT status FROM proposals WHERE id = ?`), p.ID, result); err != nil {
		return 0, err
	}
	if jobStatus == proposals.JobFailed {
		// The operator chose the preserved fallback after its replacement failed.
		// Resolve the stable Journey in the same transaction as approval while
		// retaining the failed Attempt as honest execution history.
		if _, err := tx.ExecContext(ctx, s.ph(
			`UPDATE proposal_jobs
			    SET status='done', last_error='', failure_code='', failure_trace_json=NULL, updated_at=?
			  WHERE id=? AND status='failed'`), epoch(p.UpdatedAt), p.JobID); err != nil {
			return 0, fmt.Errorf("approve proposal %s: resolve failed revision: %w", p.ID, err)
		}
	}

	// The supersession guard must share the approval transaction. A check in the
	// coordinator alone has a gap: a newer proposal can commit after that check but
	// before this approval plans, letting the older planner read the newer channel
	// revision and successfully CAS an older lineup over it. Channel revision protects
	// stale snapshots; this protects stale proposal decisions.
	//
	// Run it after the submitted->approved CAS so SQLite takes its write lock before
	// reading the comparison set; a deferred read transaction upgraded after another
	// commit can otherwise fail with SQLITE_BUSY_SNAPSHOT instead of a domain result.
	// The transaction rolls this status change back when a superseder exists.
	// Compare against the candidate row's persisted job/time, not caller fields. Epoch
	// seconds cannot order a tie, so equal timestamps fail closed instead of guessing.
	//
	// Supersession is per CHANNEL: a refine and a re-curation are different jobs for one channel,
	// so a newer approved proposal of any job that names or originated the planned channel
	// supersedes an older candidate, or the older replace-lineup bind would drop the newer
	// additions.
	var supersedingID string
	err = tx.QueryRowContext(ctx, s.ph(
		`SELECT newer.id
		   FROM proposals newer
		   JOIN proposals candidate ON candidate.id = ?
		  WHERE newer.status = 'approved'
		    AND newer.id <> candidate.id
		    AND newer.created_at >= candidate.created_at
		    AND (newer.job_id = candidate.job_id
		         OR newer.job_id IN (SELECT id FROM proposal_jobs WHERE channel_id = ?)
		         OR newer.job_id = (SELECT NULLIF(intent_ref, '') FROM channels WHERE id = ?))
		  LIMIT 1`), p.ID, commit.Channel.ID, commit.Channel.ID).Scan(&supersedingID)
	if err == nil {
		return 0, fmt.Errorf("%w: proposal %s is preceded by approved proposal %s",
			proposalstore.ErrProposalSuperseded, p.ID, supersedingID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("approve proposal %s: check supersession: %w", p.ID, err)
	}

	enqueued := 0
	for _, item := range encoded {
		r := item.record
		// A pending row (a title a lineup names that nothing has asked for) is no record, so the
		// approval writes over it; a real record is left as it is.
		result, err := tx.ExecContext(ctx, s.ph(
			`INSERT INTO titles
			   (key, title_json, state, library_id, requested_at, deadline, attempts, last_error, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET
			   title_json=excluded.title_json, state=excluded.state, library_id=excluded.library_id,
			   requested_at=excluded.requested_at, deadline=excluded.deadline, attempts=excluded.attempts,
			   last_error=excluded.last_error, updated_at=excluded.updated_at
			 WHERE titles.state = ?`),
			string(r.Key), item.json, string(r.State), storedb.OptionalID(r.LibraryID),
			epoch(r.RequestedAt), epoch(r.Deadline), r.Attempts, r.LastError, epoch(r.UpdatedAt),
			storedb.PendingTitle)
		if err != nil {
			return 0, fmt.Errorf("approve proposal %s: insert title %s: %w", p.ID, r.Key, err)
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("approve proposal %s: count title %s: %w", p.ID, r.Key, err)
		}
		if inserted == 1 && r.State == provision.Wanted {
			enqueued++
		}
	}
	if err := s.validateApprovalBinding(ctx, tx, p, commit.Channel); err != nil {
		return 0, fmt.Errorf("approve proposal %s: %w", p.ID, err)
	}
	if _, err := channelstore.SaveChannelIn(ctx, s.channelCluster, tx, commit.Channel); err != nil {
		if isConstraintViolation(err) {
			return 0, fmt.Errorf("%w: %v", channelstore.ErrChannelConflict, err)
		}
		return 0, fmt.Errorf("approve proposal %s: %w", p.ID, err)
	}
	if p.CreatedBy != "" {
		for _, item := range encoded {
			if err := identitystore.InsertNotificationReferenceRecipient(
				ctx, tx, s.ph, notifications.ReferenceTitle, string(item.record.Key), p.CreatedBy, epoch(p.UpdatedAt),
			); err != nil {
				return 0, fmt.Errorf("approve proposal %s: record title notification provenance: %w", p.ID, err)
			}
		}
		if err := identitystore.InsertNotificationReferenceRecipient(
			ctx, tx, s.ph, notifications.ReferenceChannel, commit.Channel.ID, p.CreatedBy, epoch(p.UpdatedAt),
		); err != nil {
			return 0, fmt.Errorf("approve proposal %s: record channel notification provenance: %w", p.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("approve proposal %s: commit: %w", p.ID, err)
	}
	return enqueued, nil
}

func approvalOrderKey(p proposalstore.Proposal) string {
	if p.CreatedBy != "" {
		return "requester:" + p.CreatedBy
	}
	// A proposal without a requester cannot use the per-user auto-approve grant,
	// but its manual decision still receives stable ordering for retries.
	return "proposal:" + p.ID
}

func (s *sqlStore) acquireSQLiteApprovalOrder(ctx context.Context, key string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	candidate := make(chan struct{}, 1)
	candidate <- struct{}{}
	actual, _ := s.approvalLocks.LoadOrStore(key, candidate)
	lock := actual.(chan struct{})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-lock:
	}
	return func() { lock <- struct{}{} }, nil
}

// proposalApprovalTxReader is the guard's transaction-bound adapter. It exposes
// exactly the three reads quota accounting needs; no caller can escape to the pool
// while assuming the transaction-scoped Postgres ordering still fences its view.
type proposalApprovalTxReader struct {
	s  *sqlStore
	tx *sql.Tx
}

func (r proposalApprovalTxReader) GetUser(ctx context.Context, id string) (identitystore.User, error) {
	return identitystore.GetUserIn(ctx, r.tx, r.s.ph, id)
}

func (r proposalApprovalTxReader) ListProposalsByCreator(ctx context.Context, userID string) ([]proposalstore.Proposal, error) {
	creator, args := proposalstore.CreatorMatch("created_by", userID)
	rows, err := r.tx.QueryContext(ctx, r.s.ph(proposalstore.ProposalSelect+` WHERE `+creator+` ORDER BY created_at DESC`), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out, err := proposalstore.ScanProposals(rows)
	if err != nil {
		return nil, err
	}
	return out, rows.Err() // ScanProposals checks it too; naming it here keeps the invariant visible to rowserrcheck
}

func (r proposalApprovalTxReader) GetTitle(ctx context.Context, key provision.Key) (provision.Record, error) {
	return scanTitle(r.tx.QueryRowContext(ctx, r.s.ph(`SELECT `+titleColumns+` FROM titles WHERE key = ? AND state <> ?`),
		string(key), storedb.PendingTitle))
}

// isConstraintViolation is storedb.IsConstraintViolation under the name this package's 14 call
// sites already use.
func isConstraintViolation(err error) bool { return storedb.IsConstraintViolation(err) }

func validateApprovalChannel(p proposalstore.Proposal, ch channelstore.Channel) error {
	if err := ch.Validate(); err != nil {
		return fmt.Errorf("invalid channel: %w", err)
	}
	// The policy is checked inside the transaction (validateApprovalBinding), against the policy the
	// channel already stores: a rule an older writer allowed is kept, not re-judged.
	if !ch.FromRequest {
		return fmt.Errorf("channel %s was not made from a request", ch.ID)
	}
	return nil
}

// validateApprovalBinding checks, inside the approval transaction, that the planned channel is
// the one the proposal's job belongs to: the channel a refine or re-curation job names, or the
// channel the job originated. A job with no channel yet may only create one it originates.
func (s *sqlStore) validateApprovalBinding(ctx context.Context, q channelstore.DB, p proposalstore.Proposal, ch channelstore.Channel) error {
	bound, err := channelstore.ChannelForJobIn(ctx, s.channelCluster, q, p.JobID)
	switch {
	case err == nil:
		if bound.ID != ch.ID {
			// The plan predates a competing approval that bound the job first. The caller
			// reloads and replans, exactly as for a lost uniqueness race.
			return fmt.Errorf("%w: proposal job %q belongs to channel %s, not %s", channelstore.ErrChannelConflict, p.JobID, bound.ID, ch.ID)
		}
		if err := ch.Policy.ValidateKeeping(bound.Policy); err != nil {
			return fmt.Errorf("invalid channel policy: %w", err)
		}
		return nil
	case errors.Is(err, ErrNotFound):
		if ch.IntentRef != p.JobID {
			return fmt.Errorf("new channel %s intent ref %q does not match proposal job %q", ch.ID, ch.IntentRef, p.JobID)
		}
		if err := ch.Policy.Validate(); err != nil {
			return fmt.Errorf("invalid channel policy: %w", err)
		}
		return nil
	default:
		return err
	}
}

func validateApprovalTitle(rec provision.Record) error {
	wantKey, err := rec.Title.Key()
	if err != nil {
		return fmt.Errorf("invalid title %s: %w", rec.Key, err)
	}
	if rec.Key == "" || rec.Key != wantKey {
		return fmt.Errorf("title key %q does not match %q", rec.Key, wantKey)
	}
	switch rec.State {
	case provision.Available:
		if rec.LibraryID == "" {
			return fmt.Errorf("available title %s has no library id", rec.Key)
		}
	case provision.Wanted:
		if rec.Deadline.IsZero() {
			return fmt.Errorf("wanted title %s has no deadline", rec.Key)
		}
	default:
		return fmt.Errorf("title %s has invalid approval state %q", rec.Key, rec.State)
	}
	return nil
}

// CommitProposalDenial makes denial the other side of the same terminal-decision
// race. It deliberately updates only decision-owned fields.
func (s *sqlStore) CommitProposalDenial(ctx context.Context, p proposalstore.Proposal) error {
	if p.Status != proposals.Denied {
		return fmt.Errorf("deny proposal %s: terminal status is %q", p.ID, p.Status)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("deny proposal %s: begin: %w", p.ID, err)
	}
	defer func() { _ = tx.Rollback() }()
	jobStatusQuery := storedb.LockRows(s.dialect, `SELECT status FROM proposal_jobs WHERE id = ?`)
	var jobStatus proposals.JobStatus
	err = tx.QueryRowContext(ctx, s.ph(jobStatusQuery), p.JobID).Scan(&jobStatus)
	if err == nil && (jobStatus == proposals.JobQueued || jobStatus == proposals.JobRunning) {
		return fmt.Errorf("%w: proposal %s", proposalstore.ErrProposalRevisionActive, p.ID)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("deny proposal %s: read job status: %w", p.ID, err)
	}
	denied := p
	denied.Status = proposals.Denied
	decidedBy, decidedVia := proposalstore.DecisionArgs(denied)
	result, err := tx.ExecContext(ctx, s.ph(
		`UPDATE proposals SET status='denied', decided_by=`+proposalstore.MemberValue+`, decided_via=?, deny_reason=?, updated_at=?
		 WHERE id=? AND status='submitted'`),
		decidedBy, decidedVia, p.DenyReason, epoch(p.UpdatedAt), p.ID)
	if err != nil {
		return fmt.Errorf("deny proposal %s: %w", p.ID, err)
	}
	if err := proposalDecisionResult(ctx, tx, s.ph(`SELECT status FROM proposals WHERE id = ?`), p.ID, result); err != nil {
		return err
	}
	if jobStatus == proposals.JobFailed {
		// Dismissing the preserved fallback resolves the failed revision Journey
		// just as approving it does, while the failed Attempt remains in history.
		if _, err := tx.ExecContext(ctx, s.ph(
			`UPDATE proposal_jobs
			    SET status='done', last_error='', failure_code='', failure_trace_json=NULL, updated_at=?
			  WHERE id=? AND status='failed'`), epoch(p.UpdatedAt), p.JobID); err != nil {
			return fmt.Errorf("deny proposal %s: resolve failed revision: %w", p.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("deny proposal %s: commit: %w", p.ID, err)
	}
	return nil
}

type proposalStatusReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func proposalDecisionResult(ctx context.Context, q proposalStatusReader, statusQuery, id string, result sql.Result) error {
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("decide proposal %s: affected rows: %w", id, err)
	}
	if n == 1 {
		return nil
	}
	var status string
	err = q.QueryRowContext(ctx, statusQuery, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("decide proposal %s: read status: %w", id, err)
	}
	return proposalstore.ErrProposalNotSubmitted
}

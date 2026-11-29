package proposalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/loomarr/loomarr/internal/platform/store/storedb"
	"github.com/loomarr/loomarr/internal/proposals"
)

// CommitSuggestionSuccess is the generation-success persistence boundary. A
// proposal cannot become visible unless its job becomes done in the same commit.
func (s *Store) CommitSuggestionSuccess(
	ctx context.Context,
	jobID string,
	expectedAttempt int,
	p Proposal,
	updatedAt time.Time,
) error {
	if p.JobID != jobID {
		return fmt.Errorf("complete suggestion job %s: proposal belongs to job %s", jobID, p.JobID)
	}
	if p.Status != proposals.Submitted {
		return fmt.Errorf("complete suggestion job %s: proposal status is %q", jobID, p.Status)
	}

	tx, err := s.h.Begin(ctx)
	if err != nil {
		return fmt.Errorf("complete suggestion job %s: begin: %w", jobID, err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, s.h.Rebind(
		`UPDATE proposal_jobs SET status='done', last_error='', failure_code='', failure_trace_json=NULL, updated_at=?
		  WHERE id=? AND status='running' AND attempts=? AND created_by IS NOT DISTINCT FROM ?`),

		storedb.Epoch(updatedAt), jobID, expectedAttempt, storedb.OptionalID(p.CreatedBy))
	if err != nil {
		return fmt.Errorf("complete suggestion job %s: transition: %w", jobID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("complete suggestion job %s: transition count: %w", jobID, err)
	}
	if affected != 1 {
		var status, createdBy string
		err := tx.QueryRowContext(ctx, s.h.Rebind(`SELECT status, created_by FROM proposal_jobs WHERE id = ?`), jobID).
			Scan(&status, (*storedb.OptionalID)(&createdBy))
		if errors.Is(err, sql.ErrNoRows) {
			return storedb.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("complete suggestion job %s: read status: %w", jobID, err)
		}
		if createdBy != p.CreatedBy {
			return fmt.Errorf("%w: job %s belongs to %q, proposal belongs to %q",
				ErrJobOwnershipMismatch, jobID, createdBy, p.CreatedBy)
		}
		return fmt.Errorf("%w: job %s has status %s", ErrJobNotRunning, jobID, status)
	}
	result, err = tx.ExecContext(ctx, s.h.Rebind(
		`UPDATE proposal_job_attempts
		    SET status='succeeded', completed_at=?, failure_code=''
		  WHERE job_id=? AND attempt=? AND workflow_version=? AND status='running'`),

		storedb.Epoch(updatedAt), jobID, expectedAttempt, ProposalWorkflowVersion)
	if err != nil {
		return fmt.Errorf("complete suggestion job %s: close Attempt %d: %w", jobID, expectedAttempt, err)
	}
	affected, err = result.RowsAffected()
	if err != nil || affected != 1 {
		return fmt.Errorf("%w: job %s Attempt %d is missing or terminal", ErrJobNotRunning, jobID, expectedAttempt)
	}

	// Proposal timestamps are stored at second precision. Make successive
	// executions on a stable channel job strictly monotonic so "newest" remains
	// causal even when a refine finishes in the same wall-clock second.
	var latestCreatedAt sql.NullInt64
	if err := tx.QueryRowContext(ctx, s.h.Rebind(
		`SELECT MAX(created_at) FROM proposals WHERE job_id = ?`),
		jobID).Scan(&latestCreatedAt); err != nil {
		return fmt.Errorf("complete suggestion job %s: read latest proposal: %w", jobID, err)
	}
	if latestCreatedAt.Valid && storedb.Epoch(p.CreatedAt) <= latestCreatedAt.Int64 {
		p.CreatedAt = storedb.FromEpoch(latestCreatedAt.Int64 + 1)
		if p.UpdatedAt.Before(p.CreatedAt) {
			p.UpdatedAt = p.CreatedAt
		}
		if _, err := tx.ExecContext(ctx, s.h.Rebind(
			`UPDATE proposal_jobs SET updated_at=? WHERE id=?`),
			storedb.Epoch(p.CreatedAt), jobID); err != nil {
			return fmt.Errorf("complete suggestion job %s: order completion: %w", jobID, err)
		}
	}

	// A successful Proposal revision replaces the prior review atomically. Until
	// this commit the prior submitted row remains the fallback; once the new row is
	// durable it must leave the approval queue in the same transaction.
	if _, err := tx.ExecContext(ctx, s.h.Rebind(
		`UPDATE proposals SET status='superseded', updated_at=? WHERE job_id=? AND status='submitted'`),

		storedb.Epoch(p.CreatedAt), jobID); err != nil {
		return fmt.Errorf("complete suggestion job %s: supersede prior proposal: %w", jobID, err)
	}

	if err := insertProposalTx(ctx, tx, s, p); err != nil {
		return fmt.Errorf("complete suggestion job %s: %w", jobID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("complete suggestion job %s: commit: %w", jobID, err)
	}
	return nil
}

// ReviseSubmittedProposal starts a replacement generation without making the
// current review disappear. The exact newest submitted proposal and the terminal
// execution are one compare-and-swap, so approval, another revision, or a newer
// result cannot race this request into a second actionable branch.
func (s *Store) ReviseSubmittedProposal(
	ctx context.Context,
	jobID, proposalID string,
	expectedAttempt int,
	intentJSON, intentHash string,
	deadline, updatedAt time.Time,
) error {
	tx, err := s.h.Begin(ctx)
	if err != nil {
		return fmt.Errorf("revise proposal %s: begin: %w", proposalID, err)
	}
	defer func() { _ = tx.Rollback() }()

	lockQuery := storedb.LockRows(s.h.Dialect(), `SELECT status FROM proposal_jobs WHERE id = ?`)
	var status proposals.JobStatus
	if err := tx.QueryRowContext(ctx, s.h.Rebind(lockQuery), jobID).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return storedb.ErrNotFound
	} else if err != nil {
		return fmt.Errorf("revise proposal %s: lock job: %w", proposalID, err)
	}
	if status != proposals.JobDone && status != proposals.JobFailed {
		return ErrProposalNotRevisable
	}

	result, err := tx.ExecContext(ctx, s.h.Rebind(
		`UPDATE proposal_jobs
		    SET kind='suggest', status='queued', intent_json=?, intent_hash=?, last_error='',
		        failure_code='', failure_trace_json=NULL, deadline=?, updated_at=?
		  WHERE id=? AND status IN ('done', 'failed') AND attempts=?
		    AND ? = (
		        SELECT p.id FROM proposals p
		         WHERE p.job_id=proposal_jobs.id AND p.created_by IS NOT DISTINCT FROM proposal_jobs.created_by
		         ORDER BY p.created_at DESC, p.id DESC
		         LIMIT 1
		    )
		    AND EXISTS (
		        SELECT 1 FROM proposals p
		         WHERE p.id=? AND p.job_id=proposal_jobs.id AND p.created_by IS NOT DISTINCT FROM proposal_jobs.created_by
		           AND p.status='submitted'
		    )`),

		intentJSON, intentHash, storedb.Epoch(deadline), storedb.Epoch(updatedAt), jobID, expectedAttempt,
		proposalID, proposalID,
	)
	if err != nil {
		return fmt.Errorf("revise proposal %s: transition: %w", proposalID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("revise proposal %s: transition count: %w", proposalID, err)
	}
	if affected != 1 {
		return ErrProposalNotRevisable
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("revise proposal %s: commit: %w", proposalID, err)
	}
	return nil
}

// CommitSuggestionFailure is the generation-failure persistence boundary. It
// updates only lifecycle fields and loses safely if another execution has
// already replaced this attempt.
func (s *Store) CommitSuggestionFailure(
	ctx context.Context,
	jobID string,
	expectedAttempt int,
	cause, failureCode, failureTraceJSON string,
	updatedAt time.Time,
) error {
	tx, err := s.h.Begin(ctx)
	if err != nil {
		return fmt.Errorf("fail suggestion job %s: begin: %w", jobID, err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, s.h.Rebind(
		`UPDATE proposal_jobs
		    SET status='failed', last_error=?, failure_code=?, failure_trace_json=?, updated_at=?
		  WHERE id=? AND status='running' AND attempts=?`),

		cause, failureCode, storedb.OptionalJSON(failureTraceJSON), storedb.Epoch(updatedAt), jobID, expectedAttempt)
	if err != nil {
		return fmt.Errorf("fail suggestion job %s: transition: %w", jobID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("fail suggestion job %s: transition count: %w", jobID, err)
	}
	if affected != 1 {
		var status string
		err = tx.QueryRowContext(ctx, s.h.Rebind(`SELECT status FROM proposal_jobs WHERE id = ?`), jobID).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return storedb.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("fail suggestion job %s: read status: %w", jobID, err)
		}
		return fmt.Errorf("%w: job %s has status %s or a newer attempt", ErrJobNotRunning, jobID, status)
	}
	result, err = tx.ExecContext(ctx, s.h.Rebind(
		`UPDATE proposal_job_attempts
		    SET status='failed', completed_at=?, failure_code=?
		  WHERE job_id=? AND attempt=? AND workflow_version=? AND status='running'`),

		storedb.Epoch(updatedAt), failureCode, jobID, expectedAttempt, ProposalWorkflowVersion)
	if err != nil {
		return fmt.Errorf("fail suggestion job %s: close Attempt %d: %w", jobID, expectedAttempt, err)
	}
	affected, err = result.RowsAffected()
	if err != nil || affected != 1 {
		return fmt.Errorf("%w: job %s Attempt %d is missing or terminal", ErrJobNotRunning, jobID, expectedAttempt)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("fail suggestion job %s: commit: %w", jobID, err)
	}
	return nil
}

// CreateSuggestionResult records a proposal that needed no generation (a library channel idea,
// #1720) as one finished request lifecycle: the done job, its succeeded Attempt 1, and the
// submitted proposal, in one transaction. It is CloneSuggestionSuccess without a cache source, so
// the request reads exactly like a generated one to the queue, the journey and the approver.
func (s *Store) CreateSuggestionResult(ctx context.Context, job Job, p Proposal) error {
	if job.Status != proposals.JobDone {
		return fmt.Errorf("record suggestion job %s: status is %q", job.ID, job.Status)
	}
	if p.JobID != job.ID || p.CreatedBy != job.CreatedBy || p.Status != proposals.Submitted {
		return fmt.Errorf("record suggestion job %s: proposal %s must be the job's own submitted proposal", job.ID, p.ID)
	}

	tx, err := s.h.Begin(ctx)
	if err != nil {
		return fmt.Errorf("record suggestion job %s: begin: %w", job.ID, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, s.h.Rebind(
		`INSERT INTO proposal_jobs (id, kind, status, intent_json, intent_hash, created_by, last_error, failure_code,
		                    workflow_version, reached_live, deadline, attempts, created_at, updated_at, failure_trace_json, channel_id)
		 VALUES (?, ?, ?, ?, ?, `+MemberValue+`, '', '', ?, ?, ?, 1, ?, ?, NULL, ?)`),

		job.ID, job.Kind, job.Status, jobIntent(job.IntentJSON), job.IntentHash, job.CreatedBy,
		ProposalWorkflowVersion, job.ReachedLive, storedb.Epoch(job.Deadline),
		storedb.Epoch(job.CreatedAt), storedb.Epoch(job.UpdatedAt), storedb.OptionalID(job.ChannelID)); err != nil {
		return fmt.Errorf("record suggestion job %s: create job: %w", job.ID, err)
	}
	if _, err := tx.ExecContext(ctx, s.h.Rebind(
		`INSERT INTO proposal_job_attempts
		    (job_id, attempt, workflow_version, status, started_at, completed_at, failure_code)
		 VALUES (?, 1, ?, 'succeeded', ?, ?, '')`),

		job.ID, ProposalWorkflowVersion, storedb.Epoch(job.CreatedAt), storedb.Epoch(job.UpdatedAt)); err != nil {
		return fmt.Errorf("record suggestion job %s: create Attempt: %w", job.ID, err)
	}
	if err := insertProposalTx(ctx, tx, s, p); err != nil {
		return fmt.Errorf("record suggestion job %s: %w", job.ID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record suggestion job %s: commit: %w", job.ID, err)
	}
	return nil
}

// CloneSuggestionSuccess copies only cached proposal content. The new job and
// proposal are a fresh request lifecycle owned by the current caller.
func (s *Store) CloneSuggestionSuccess(
	ctx context.Context,
	sourceJobID string,
	job Job,
	proposalID string,
) (Proposal, error) {
	if job.Status != proposals.JobDone {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: new status is %q", job.ID, job.Status)
	}

	tx, err := s.h.Begin(ctx)
	if err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: begin: %w", job.ID, err)
	}
	defer func() { _ = tx.Rollback() }()

	// Acquire SQLite's WAL write snapshot before reading the cache source. If the
	// source changes concurrently, the later SELECT still sees one coherent
	// snapshot instead of failing a deferred read-to-write upgrade.
	if _, err := tx.ExecContext(ctx, s.h.Rebind(
		`INSERT INTO proposal_jobs (id, kind, status, intent_json, intent_hash, created_by, last_error, failure_code,
		                    workflow_version, reached_live, deadline, attempts, created_at, updated_at, failure_trace_json)
		 VALUES (?, ?, ?, ?, ?, `+MemberValue+`, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),

		job.ID, job.Kind, job.Status, jobIntent(job.IntentJSON), job.IntentHash, job.CreatedBy, "", "",
		workflowVersionForCreate(job.WorkflowVersion), job.ReachedLive, storedb.Epoch(job.Deadline), job.Attempts,
		storedb.Epoch(job.CreatedAt), storedb.Epoch(job.UpdatedAt), nil); err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: create job: %w", job.ID, err)
	}

	var proposalJSON string
	if err := tx.QueryRowContext(ctx, s.h.Rebind(
		`SELECT p.proposal_json
		   FROM proposal_jobs j
		   JOIN proposals p ON p.id = (
		       SELECT p2.id FROM proposals p2
		        WHERE p2.job_id = j.id AND p2.created_by IS NOT DISTINCT FROM j.created_by
		        ORDER BY p2.created_at DESC, p2.id DESC
		        LIMIT 1
		   )
		  WHERE j.id = ? AND j.status = 'done' AND j.kind = 'suggest'
		    AND j.intent_hash = ?`),

		sourceJobID, job.IntentHash).
		Scan(&proposalJSON); errors.Is(err, sql.ErrNoRows) {
		return Proposal{}, storedb.ErrNotFound
	} else if err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: read source result: %w", job.ID, err)
	}

	body, err := decodeProposalBody(proposalID, proposalJSON)
	if err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: %w", job.ID, err)
	}
	p := Proposal{
		ID: proposalID, JobID: job.ID, Status: proposals.Submitted, CreatedBy: job.CreatedBy,
		Body: body, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt,
	}
	if err := insertProposalTx(ctx, tx, s, p); err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: %w", job.ID, err)
	}
	if _, err := tx.ExecContext(ctx, s.h.Rebind(
		`INSERT INTO proposal_job_attempts
		    (job_id, attempt, workflow_version, status, started_at, completed_at, failure_code)
		 VALUES (?, 1, ?, 'succeeded', ?, ?, '')`),

		job.ID, ProposalWorkflowVersion, storedb.Epoch(job.CreatedAt), storedb.Epoch(job.UpdatedAt)); err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: create cached Attempt: %w", job.ID, err)
	}
	if _, err := tx.ExecContext(ctx, s.h.Rebind(
		`UPDATE proposal_jobs SET workflow_version=?, attempts=1 WHERE id=?`),

		ProposalWorkflowVersion, job.ID); err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: version cached result: %w", job.ID, err)
	}
	if err := tx.Commit(); err != nil {
		return Proposal{}, fmt.Errorf("clone suggestion job %s: commit: %w", job.ID, err)
	}
	return p, nil
}

func insertProposalTx(ctx context.Context, tx storedb.Querier, s *Store, p Proposal) error {
	body, err := EncodeProposalBody(p)
	if err != nil {
		return err
	}
	decidedBy, decidedVia := DecisionArgs(p)
	_, err = tx.ExecContext(ctx, s.h.Rebind(
		`INSERT INTO proposals (id, job_id, status, created_by, decided_by, decided_via, deny_reason, mod_summary, note,
		                        proposal_json, approved_at, created_at, updated_at)
		 VALUES (?, ?, ?, `+MemberValue+`, `+MemberValue+`, ?, ?, ?, ?, ?, ?, ?, ?)`),

		p.ID, storedb.OptionalID(p.JobID), p.Status, p.CreatedBy, decidedBy, decidedVia, p.DenyReason, p.ModSummary, p.Note,
		body, storedb.Epoch(p.ApprovedAt), storedb.Epoch(p.CreatedAt), storedb.Epoch(p.UpdatedAt))
	if err != nil {
		return fmt.Errorf("create proposal %s: %w", p.ID, err)
	}
	return nil
}

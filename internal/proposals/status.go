package proposals

// Status is where a proposal is in the approval queue: submitted, then approved or denied.
type Status string

const (
	Submitted Status = "submitted"
	Approved  Status = "approved"
	Denied    Status = "denied"
)

// JobStatus is where a generation job is in its lifecycle: queued, then running, then done or
// failed.
type JobStatus string

const (
	JobQueued  JobStatus = "queued"
	JobRunning JobStatus = "running"
	JobDone    JobStatus = "done"
	JobFailed  JobStatus = "failed"
)

package models

import (
	"time"

	"gorm.io/gorm"
)

// RFC-001 §4 Domain Model (JobRun) / PRD §8 Core Job Lifecycle — this struct plays the role of RFC-001's JobRun, collapsed into a single table rather than separate Run/Attempt records
type Task struct {
	gorm.Model
	// PRD §9 Job Identity Requirements — ULID used as the stable, sortable job/run identifier
	JobId string // job id

	// RFC-001 §2 Goals: "tolerate duplicate COMMAND signals"
	IdempotencyKey *string `gorm:"uniqueIndex"`

	TaskName string // task name
	TaskType string // task type
	Payload  string // payload
	// RFC-001 §5 Run State Model: CREATED -> QUEUED -> RUNNING -> SUCCEEDED|FAILED — simplified here to Pending/Queued/Running/Completed as plain strings rather than the full RFC-001 state machine (see internal/jobstate for an unused draft of the fuller model)
	Status     string    `gorm:"default:Pending"` // Pending, Running, Completed
	FinishedAt time.Time //Time finished
	// RFC-002 §4 Domain Model (ScheduleOccurrence.expected_at) / §7 Scheduling Flow — this project stores the due time directly on Task rather than a separate ScheduleDefinition/ScheduleOccurrence model
	RunAt time.Time

	ScheduleId string

	// RFC-002 §8 Schedule Drift: only meaningfully set for tasks spawned from
	// a ScheduleDefinition; stays zero-value for directly-POSTed tasks
	ExpectedAt time.Time

	// RFC-001 §4 Domain Model (ExecutionChain/JobRun): a policy-level retry
	// creates a NEW Task row rather than mutating this one — these three fields
	// preserve the lineage. ExecutionChainId is shared across a task and all
	// its retries; ParentRunId points to the run that caused this one to exist
	// (empty for the original); RetryIndex increments per retry (0 = root).
	ExecutionChainId string // same value across a task and all its retries
	ParentRunId      string // empty for the original task; set to the failed task's JobId for retries
	RetryIndex       int    // 0 for the original, +1 per retry

	// RFC-001 §12: populated only for Rerun/Replay (new execution_chain_id,
	// references the old run) — never set by the current automatic-retry path,
	// which reuses the same execution_chain_id instead via ParentRunId
	SourceRunId string `json:"source_run_id"`

	ScanStatus string // "NOT_SCANNED" (default), "CLEAN", "DETECTED", "TRANSFORMED", "BLOCKED", "SCAN_ERROR" (see scan_status.go)

	Queue string

	// RFC-003 §5: one id that follows the job from creation through Redis to the
	// worker's logs, shared by every retry of the same chain. A caller may supply one
	// (it is validated), otherwise it is generated.
	TraceID string

	// RFC-003 §1: set once the task has been CONFIRMED published to Redis. A task that
	// is Queued with this still empty was marked Queued but never published (Redis was
	// down, or the process died in between) and is republished by the recovery sweep.
	// Server-owned: CreateTask_Direct clears whatever a caller sends.
	PublishedAt *time.Time

	// RFC-002 §11: which occurrence of its schedule produced this run ("<schedule_id>:<expected unix
	// time>"). Empty for a task that did not come from a schedule. Copied onto every event of the run.
	ScheduleOccurrenceId string

	// PRD s9 Job Identity. Both are SERVER-OWNED: whatever a caller sends is replaced (see taskservice.CreateTask_Direct).
	// TriggerType is how this run came to exist (models.TriggerAPI / TriggerSchedule / TriggerRetry / TriggerRerun); empty on runs
	// created before PRD Batch 3. JobDefinitionId is the stable key shared by every run of the same job (models.JobDefinitionFor).
	TriggerType     string `json:"trigger_type"`
	JobDefinitionId string `json:"job_definition_id"`

	// PRD s10.1: caller-supplied descriptive key/values (every value PII-scanned as JOB_METADATA) and this run's own monitoring
	// limit overrides. Both optional.
	Metadata        JobMetadata      `json:"metadata,omitempty" gorm:"type:text"`
	ExecutionConfig *ExecutionConfig `json:"execution_config,omitempty" gorm:"type:text"`
}

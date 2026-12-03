package taskservice

import (
	"fmt"
	"strings"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/monitorrules"
)

// ValidateSubmission (PRD s10.1) returns every reason a POST /tasks body cannot be accepted, so the caller sees them all in one 400.
//   - queue: empty means "the default queue"; anything else must be a queue that exists. It used to be silently overwritten, so a
//     caller who asked for a queue that does not exist believed the job was routed there.
//   - metadata: size-capped, strict keys (see models.ValidateMetadata).
//   - execution_config: positive numbers, consistent with the limits for the job type (see monitorrules.ValidateOverride).
func ValidateSubmission(task models.Task) []string {
	var problems []string

	if q := strings.TrimSpace(task.Queue); q != "" && !cache.ValidQueue(q) {
		problems = append(problems, fmt.Sprintf("queue %q does not exist (available: %s)", task.Queue, strings.Join(cache.AllowedQueues(), ", ")))
	}

	problems = append(problems, models.ValidateMetadata(task.Metadata)...)

	if task.ExecutionConfig != nil {
		problems = append(problems, monitorrules.ValidateOverride(task.TaskType, monitorrules.RunOverride{
			ExpectedDurationSeconds: task.ExecutionConfig.ExpectedDurationSeconds,
			WarningAfterSeconds:     task.ExecutionConfig.WarningAfterSeconds,
			TimeoutSeconds:          task.ExecutionConfig.TimeoutSeconds,
		})...)
	}

	return problems
}

// RunOverrideOf converts a run's stored execution_config for monitorrules; nil when the run has none.
func RunOverrideOf(c *models.ExecutionConfig) *monitorrules.RunOverride {
	if c == nil {
		return nil
	}
	return &monitorrules.RunOverride{ExpectedDurationSeconds: c.ExpectedDurationSeconds, WarningAfterSeconds: c.WarningAfterSeconds, TimeoutSeconds: c.TimeoutSeconds}
}

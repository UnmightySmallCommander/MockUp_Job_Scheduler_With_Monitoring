package taskservice

import (
	"context"
	"log/slog"
	"sort"
	"strconv"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
)

// RFC-006 §8 JOB_METADATA.
//
// Caller-supplied descriptive text on a job is scanned like the payload. TaskName
// is free text that appears in every run list, alert and event, so PII placed in it
// leaks across the whole dashboard even when the payload is clean.
//
// TaskType, Queue, ScheduleId and the chain ids are deliberately NOT scanned. They
// are identifiers used for routing and rule matching; redacting TaskType would
// silently change which handler runs.

const (
	metadataTaskNameKey   = "task_name"
	metadataKeyPrefix     = "metadata." // field path of a metadata value is "metadata.<key>"
	metadataSource        = "JOB_METADATA"
	taskNameWithheld      = "[task name withheld]"
	metadataValueWithheld = "[value withheld]"
)

// scanRank orders scan statuses by severity so two passes can be combined.
var scanRank = map[string]int{"": 0, models.ScanClean: 1, models.ScanDetected: 2, models.ScanTransformed: 3, models.ScanBlocked: 4, models.ScanError: 5}

// mergeScanStatus takes the statuses of two scan passes and returns the more
// severe, by comparing them in the order CLEAN < DETECTED < TRANSFORMED < BLOCKED < SCAN_ERROR. An empty
// status means that pass did not run.
func mergeScanStatus(a string, b string) string {
	if scanRank[b] > scanRank[a] {
		return b
	}
	return a
}

// scanJobMetadata takes the task being created, the active policy and the per-type finding counters shared with the
// payload scan, and returns the metadata scan status ("" if there was nothing to scan), whether a BLOCK rule hit, and
// whether any REDACT, MASK or BLOCK was applied. It scans the task name and (PRD s10.1) every metadata VALUE, in key order so
// finding indices are deterministic. Metadata keys are strict identifiers (models.ValidateMetadata) and are not scanned.
//
// It cannot crash task creation: any panic withholds the text instead.
func scanJobMetadata(ctx context.Context, task *models.Task, policy models.PIIPolicy, counters map[pii.PIIType]int) (status string, blocked bool, applied bool) {
	merge := func(st string, b, a bool) {
		status = mergeScanStatus(status, st)
		blocked = blocked || b
		applied = applied || a
	}

	if task.TaskName != "" {
		name, st, b, a := scanText(ctx, task, policy, counters, task.TaskName, metadataTaskNameKey, taskNameWithheld)
		task.TaskName = name
		merge(st, b, a)
	}

	if len(task.Metadata) > 0 {
		keys := make([]string, 0, len(task.Metadata))
		for k := range task.Metadata {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		clean := make(models.JobMetadata, len(keys))
		for _, k := range keys {
			v, st, b, a := scanText(ctx, task, policy, counters, task.Metadata[k], metadataKeyPrefix+k, metadataValueWithheld)
			clean[k] = v
			merge(st, b, a)
		}
		task.Metadata = clean
	}

	return status, blocked, applied
}

// scanText scans ONE plain-text value and returns the sanitized text, the scan status, whether a BLOCK rule hit and whether
// anything was rewritten. A value is plain text, so it is scanned with Detect (no JSON wrapper). Each finding is given the field
// path fieldPath and matched under source JOB_METADATA, so the policy's rules (including ones with fieldPaths) and the stored
// findings are what they would be for any JOB_METADATA text. REDACT and BLOCK write [Type-Index]; MASK uses pii.Mask. Each
// finding is persisted and each raw value vaulted (BLOCK is not). The counters are shared so a finding's index continues after the
// payload's instead of colliding with it. A panic returns the withheld text.
func scanText(ctx context.Context, task *models.Task, policy models.PIIPolicy, counters map[pii.PIIType]int, text, fieldPath, withheld string) (out string, status string, blocked bool, applied bool) {
	out = text
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic while scanning job metadata, the text will be withheld", "panic", r, "field", fieldPath)
			out = withheld
			status = "SCAN_ERROR"
		}
	}()

	findings, failedDetectors := pii.Detect(text, policy.Spec.Detectors)

	evaluated := make([]pii.EvaluatedFinding, 0, len(findings))
	for _, f := range findings {
		f.FieldPath = fieldPath
		rule := pii.ResolveRule(pii.MatchContext{
			Source:     metadataSource,
			JobType:    task.TaskType,
			Queue:      task.Queue,
			PIIType:    string(f.Type),
			DetectorID: f.DetectorID,
			FieldPath:  fieldPath,
			Confidence: 1.0,
		}, policy)
		evaluated = append(evaluated, pii.EvaluatedFinding{Finding: f, Rule: rule})
	}
	evaluated = pii.ResolveOverlaps(evaluated)
	evaluated = pii.DropIgnored(evaluated) // RFC-006 §11 IGNORE

	status = "CLEAN"
	switch {
	case len(failedDetectors) > 0:
		status = "SCAN_ERROR"
	case len(evaluated) > 0:
		status = "DETECTED"
	}

	var transformations []pii.Transformation
	evidenceFailed := false // RFC-006 fail closed: a record or vault row could not be saved

	for _, ev := range evaluated {
		finding, rule := ev.Finding, ev.Rule
		counters[finding.Type]++

		if _, err := pii.RecordFinding(ctx, database.DB, pii.FindingInput{
			JobID:   task.JobId,
			Source:  metadataSource,
			Index:   counters[finding.Type],
			Finding: finding,
			Rule:    rule,
			Policy:  policy,
		}); err != nil {
			evidenceFailed = true
		}
		events.LogEventWith(ctx, task.JobId, "pii.detected", "api", events.EventContext{ExecutionChainID: task.ExecutionChainId, TraceID: task.TraceID})

		// what replaces the matched text. BLOCK is stored redacted, like REDACT; OBSERVE changes nothing.
		switch rule.Action.Type {
		case "REDACT", "BLOCK":
			applied = true
			// [Type-Index], the same placeholder the payload uses, with the index counters[] just handed this finding's record
			// above -- so a redacted name and its finding row point at each other (PRD §38 "future rehydration").
			// FieldPath is deliberately left empty: this is plain text, so the offsets are into `text` itself and these
			// transformations are applied to it directly, never through the JSON rewrite.
			transformations = append(transformations, pii.Transformation{Start: finding.Start, End: finding.End, Replacement: "[" + string(finding.Type) + "-" + strconv.Itoa(counters[finding.Type]) + "]"})
		case "MASK":
			applied = true
			transformations = append(transformations, pii.Transformation{Start: finding.Start, End: finding.End, Replacement: pii.Mask(finding.Match, rule.Action.Mask)})
		}

		// RFC-006 §11 BLOCK: the task will not run, and a value that must not be processed is also not kept
		if rule.Action.Type == "BLOCK" {
			blocked = true
			continue
		}

		if !pii.StoreRawValues() {
			continue // PII_STORE_RAW_VALUES=false: only the fingerprint is kept (RFC-006 s18)
		}
		encrypted, err := pii.Encrypt(finding.Match)
		if err != nil {
			events.LogEvent(ctx, task.JobId, "pii.encryption.failed", "api")
			continue // no vault entry rather than a fake placeholder, same as the payload path
		}
		if err := database.DB.WithContext(ctx).Create(&models.PIIVault{JobId: task.JobId, Type: string(finding.Type), Index: counters[finding.Type], EncryptedValue: encrypted}).Error; err != nil {
			evidenceFailed = true
		}
	}

	// ApplyTransformations splices from the end of the text backwards, so earlier positions stay correct
	if len(transformations) > 0 {
		// positions came from the NFC form of the text, so they are applied to the NFC form
		out = pii.ApplyTransformations(pii.NormalizeForScan(text), transformations)
	}

	if evidenceFailed {
		events.LogEventWith(ctx, task.JobId, "pii.evidence_write_failed", "api", events.EventContext{ExecutionChainID: task.ExecutionChainId, TraceID: task.TraceID})
		return out, "SCAN_ERROR", true, applied
	}

	return out, status, blocked, applied
}

package models

// Scan statuses (RFC-006 §24, PRD 5). The same words are used for Task.ScanStatus and ExecutionArtifact.ScanStatus.
//
//	NOT_SCANNED  no scan has run
//	SCANNING     an artifact scan has started and not finished (artifacts only: a task is stored after its scan)
//	CLEAN        scanned, nothing found
//	DETECTED     something was found and the policy only observed it: nothing was changed
//	TRANSFORMED  something was found and a REDACT or MASK was applied
//	BLOCKED      a BLOCK rule matched. Before the run it stops the run; after the run it cannot, so the output is stored redacted
//	SCAN_ERROR   the scan could not be trusted
const (
	ScanNotScanned  = "NOT_SCANNED"
	ScanScanning    = "SCANNING"
	ScanClean       = "CLEAN"
	ScanDetected    = "DETECTED"
	ScanTransformed = "TRANSFORMED"
	ScanBlocked     = "BLOCKED"
	ScanError       = "SCAN_ERROR"
)

// ScanOutcome is the status for a scan that found something, from what the policy then did. DETECTED is the floor: the findings
// existed. BLOCKED outranks TRANSFORMED, which outranks DETECTED.
func ScanOutcome(applied, blocked bool) string {
	switch {
	case blocked:
		return ScanBlocked
	case applied:
		return ScanTransformed
	}
	return ScanDetected
}

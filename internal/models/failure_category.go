package models

import (
	"regexp"
	"strings"
)

// RFC-001 §14 Failure Categories. The RFC calls these "suggested" and says they are
// "intentionally broader than concrete exception types". This file is the single place
// that defines them, so a typo in one handler can never create a category the rest of
// the system (the run list's failure_category filter, the timeline, monitoring) has
// never heard of.
const (
	FailureApplicationError    = "APPLICATION_ERROR"
	FailureInvalidInput        = "INVALID_INPUT"
	FailureDependencyError     = "DEPENDENCY_ERROR"
	FailureTimeout             = "TIMEOUT"
	FailureWorkerFailure       = "WORKER_FAILURE"
	FailureInfrastructureError = "INFRASTRUCTURE_ERROR"
	FailureUnknown             = "UNKNOWN"
)

// AllFailureCategories returns the categories in the order the RFC lists them
// (a copy, so callers cannot change the list).
func AllFailureCategories() []string {
	return []string{
		FailureApplicationError,
		FailureInvalidInput,
		FailureDependencyError,
		FailureTimeout,
		FailureWorkerFailure,
		FailureInfrastructureError,
		FailureUnknown,
	}
}

// NormalizeFailureCategory makes sure a failed attempt always carries a real category:
// an empty or unrecognised value becomes UNKNOWN instead of being stored as-is (an empty
// category used to be stored for every retryable failure). Case and surrounding spaces
// are forgiven.
func NormalizeFailureCategory(category string) string {
	c := strings.ToUpper(strings.TrimSpace(category))
	for _, known := range AllFailureCategories() {
		if c == known {
			return c
		}
	}
	return FailureUnknown
}

var errorCodePattern = regexp.MustCompile(`^[A-Z0-9_.-]{1,64}$`)

// NormalizeErrorCode (PRD s19) returns the code to store on a failed attempt: the handler's own code when it is a clean identifier
// (upper-cased, letters/digits/_ . -, 1-64 characters), otherwise the failure category. Anything else a handler sends (a sentence,
// a value copied from the payload) is dropped, because the code is shown and searched everywhere and is not PII-scanned.
func NormalizeErrorCode(code, category string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	if errorCodePattern.MatchString(c) {
		return c
	}
	return NormalizeFailureCategory(category)
}

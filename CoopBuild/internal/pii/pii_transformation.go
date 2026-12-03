package pii

import "sort"

// Transformation is ONE rewrite of ONE stretch of text: replace [Start,End) with Replacement.
//
// The policy decision behind it -- which rule matched, whether that means REDACT, MASK or BLOCK, and what the
// replacement text should say -- is NOT made here. It is made once by the caller that owns the finding counters
// (taskservice.CreateTask_Direct for a submitted task, worker's post-execution scan for what a run produced), so
// there is exactly one place that decides what a placeholder looks like. Building the same list a second time
// inside the JSON rewrite is what let the two paths drift apart: the plain-text path wrote "[Email-2]" while the
// JSON path wrote "[Email-REDACTED]" for the same finding.
//
// Start/End are offsets into the string named by FieldPath -- NOT into the whole payload, unless FieldPath is
// empty. That is the one thing to get right when reading this struct: a JSON finding's offsets are relative to
// its own leaf value, because that is the text the detector was handed.
type Transformation struct {
	Start       int
	End         int
	Replacement string

	// FieldPath is the JSON field whose string value these offsets belong to, in the path text walkJSON and
	// jsonChildPath produce (e.g. "customers[1].phone"). Empty means the offsets are into the payload itself,
	// which is the plain-text fallback path, where the payload is scanned as one flat string.
	FieldPath string

	// Expect is the exact text that must sit at [Start,End) for this transformation to be applied. It is the
	// fail-closed check RFC-006 asks for: if the text there is not what was detected, the offsets are stale or
	// resolved to the wrong string, and the payload must be withheld rather than spliced at the wrong bytes.
	// Empty means "do not verify" -- the plain-text path, where the offsets came from the very string they are
	// applied to a few lines earlier.
	Expect string
}

// ApplyTransformations rewrites text with every transformation in the list. It works back to front so that an
// earlier replacement cannot shift the offsets of a later one.
//
// It does NOT look at FieldPath: the caller has already decided that every transformation here belongs to this
// one string. ApplyTransformationsToJSON is what groups a mixed list by field path first.
func ApplyTransformations(payload string, transformations []Transformation) string {
	sort.Slice(transformations, func(i, j int) bool {
		return transformations[i].Start > transformations[j].Start
	})

	for _, t := range transformations {
		payload = payload[:t.Start] + t.Replacement + payload[t.End:]
	}

	return payload
}

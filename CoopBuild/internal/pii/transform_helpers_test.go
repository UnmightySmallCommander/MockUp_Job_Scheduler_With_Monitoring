package pii

import "strconv"

// transformsFor builds the transformation list exactly the way taskservice.CreateTask_Direct does: one entry per
// REDACT/MASK/BLOCK finding, the "[Type-Index]" placeholder, and the per-type counter that production also writes
// as the PIIVault / PIIRecord Index.
//
// It lives in the tests on purpose. Deciding what a replacement says is the caller's job, not this package's --
// building that list inside the JSON rewrite as well is exactly what let the two paths drift apart ("[Email-2]"
// on the plain-text path, "[Email-REDACTED]" on the JSON one). The tests need the same input production gives
// the applier, so they build it the same way instead of the applier handing it to them.
func transformsFor(evaluated []EvaluatedFinding) []Transformation {
	perType := make(map[PIIType]int)
	var out []Transformation

	for _, e := range evaluated {
		finding, rule := e.Finding, e.Rule
		perType[finding.Type]++

		switch rule.Action.Type {
		case "REDACT", "BLOCK":
			replacement := "[" + string(finding.Type) + "-" + strconv.Itoa(perType[finding.Type]) + "]"
			out = append(out, Transformation{Start: finding.Start, End: finding.End, Replacement: replacement, FieldPath: finding.FieldPath, Expect: finding.Match})
		case "MASK":
			out = append(out, Transformation{Start: finding.Start, End: finding.End, Replacement: Mask(finding.Match, rule.Action.Mask), FieldPath: finding.FieldPath, Expect: finding.Match})
		}
	}
	return out
}

// applyFindings is the old findings-shaped entry point, rebuilt on the current API for the tests that read better
// in terms of findings. Production calls ApplyTransformationsToJSON directly.
func applyFindings(payload string, evaluated []EvaluatedFinding) (string, error) {
	return ApplyTransformationsToJSON(payload, transformsFor(evaluated))
}

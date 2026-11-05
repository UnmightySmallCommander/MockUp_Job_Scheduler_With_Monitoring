package pii

import (
	"MTL_Scheduler_PII_Test/internal/models"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
)

// RFC-006 §5 PII Categories: EMAIL_ADDRESS, PHONE_NUMBER, NATIONAL_ID, PASSPORT_NUMBER, CREDIT_CARD_NUMBER, BANK_ACCOUNT, IP_ADDRESS, PERSON_NAME, ADDRESS, DATE_OF_BIRTH — this project implements a subset: Email, Phone, SSN, CreditCard
type PIIType string

type Finding struct {
	Type       PIIType
	Match      string
	DetectorID string
	// PRD 5 RFC-006 §17 detector_version: the version of the detector that made this finding ("" if the policy gave it none).
	DetectorVersion string
	FieldPath       string
	Start           int
	End             int
	Confidence      int
}

// RFC-006 §7 Scan Pipeline: Content -> Normalizer -> Detector Set -> Candidate Findings -> Policy Evaluation. This function implements the Detector Set stage; there is no Normalizer stage yet
// RFC-006 §5 Detector Definitions: patterns are no longer hardcoded in Go — they are compiled at call-time from the loaded PIIPolicy's detector list, matching the RFC's requirement that detection be policy-driven rather than baked into application code
// RFC-006 §8 Scan Sources: this only scans JOB_PAYLOAD/TASK_NAME-equivalent text passed in as a string, not metadata/results/logs
func Detect(text string, detectors []models.DetectorDefinition) ([]Finding, []string) {
	return DetectAt("", text, detectors)
}

// DetectAt is Detect for a string found at a known field path (PRD 5). The path is what lets a FIELD_NAME detector work; with an
// empty path (plain text, a task name) FIELD_NAME detectors find nothing. Every finding carries its detector's version.
func DetectAt(path string, text string, detectors []models.DetectorDefinition) ([]Finding, []string) {

	text = normalizeText(text) //pii.tools.go

	var findings []Finding
	var failed_det []string

	for _, det := range detectors {
		if !det.Enabled {
			continue
		}

		add := func(start, end int) {
			findings = append(findings, Finding{
				Type:            PIIType(det.PIIType),
				Match:           text[start:end],
				DetectorID:      det.ID,
				DetectorVersion: det.Version,
				FieldPath:       path,
				Start:           start,
				End:             end,
			})
		}

		switch detectorKind(det) { //detector_strategies.go
		case DetectorFieldName:
			// the whole value, and only a non-blank one: an empty field has nothing to protect. With no path the name is empty and matches nothing
			if strings.TrimSpace(text) != "" && fieldNameListed(det.FieldNames, lastFieldName(path)) {
				add(0, len(text))
			}

		case DetectorDictionary:
			re, err := dictionaryRegexp(det.Words)
			if err != nil || len(det.Words) == 0 {
				failed_det = append(failed_det, det.ID)
				slog.Error("invalid detector word list, skipping", "detector_id", det.ID, "error", err)
				continue
			}
			for _, m := range re.FindAllStringIndex(text, -1) {
				add(m[0], m[1])
			}

		case DetectorRegex:
			compiled_pattern, err := regexp.Compile(det.Pattern)
			if err != nil {
				failed_det = append(failed_det, det.ID)
				slog.Error("invalid detector pattern, skipping", "detector_id", det.ID, "error", err)
				continue
			}
			validator := validatorFor(det)
			for _, m := range compiled_pattern.FindAllStringIndex(text, -1) {
				if !passesValidator(validator, text[m[0]:m[1]]) {
					continue // not a real card / citizen id / address: a bare number is not PII
				}
				add(m[0], m[1])
			}

		default:
			failed_det = append(failed_det, det.ID)
			slog.Error("unknown detector type, skipping", "detector_id", det.ID, "type", det.Type)
		}
	}

	return findings, failed_det
}

// TODO: internal/pii/json_scan.go (or add to the existing pii_controller.go)

func DetectJSON(jsonText string, detectors []models.DetectorDefinition, policy models.PIIPolicy, source string, jobType string, queue string) ([]EvaluatedFinding, []string, bool) {
	var parsed interface{}
	if err := json.Unmarshal([]byte(jsonText), &parsed); err != nil {
		return nil, nil, false
	}

	var evaluated []EvaluatedFinding
	var failedDetectors []string

	walkJSON("", parsed, func(path string, value string) {
		findings, failed := DetectAt(path, value, detectors)
		failedDetectors = append(failedDetectors, failed...)

		for _, f := range findings {
			f.FieldPath = path
			ctx := MatchContext{
				Source:     source,
				JobType:    jobType,
				Queue:      queue,
				PIIType:    string(f.Type),
				DetectorID: f.DetectorID,
				FieldPath:  path,
				Confidence: 1.0,
			}
			rule := ResolveRule(ctx, policy)
			evaluated = append(evaluated, EvaluatedFinding{Finding: f, Rule: rule})
		}
	})

	return evaluated, failedDetectors, true
}

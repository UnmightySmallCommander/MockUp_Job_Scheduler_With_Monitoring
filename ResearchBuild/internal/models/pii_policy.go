package models

type PIIPolicy struct {
	APIVersion string
	Kind       string
	Metadata   struct {
		Name     string
		Version  int
		Checksum string
	}
	Spec struct {
		EvaluationMode string // "FIRST_MATCH"
		Defaults       struct {
			Action      string // "OBSERVE"
			OnScanError string // "FAIL_OPEN"
		}
		Detectors []DetectorDefinition
		Rules     []PolicyRule
	}
}

type DetectorDefinition struct {
	ID                string
	PIIType           string
	Type              string // "REGEX" (also ""), "FIELD_NAME", "DICTIONARY"; anything else is refused at load
	Enabled           bool
	Pattern           string // only used if Type == "REGEX"
	MinimumConfidence float64

	// PRD 5 (RFC-006 §5, §17). All four are omitempty and LAST for the reason on MaskConfig.LocalVisiblePrefix: the policy
	// checksum is sha256(json.Marshal(Spec)), so a zero value must marshal to nothing or every existing policy stops loading.
	//
	// Validator: an extra check a REGEX match must pass before it counts, so a bare number is not PII. LUHN, THAI_NATIONAL_ID, IPV4.
	Validator string `json:"validator,omitempty"`
	// FieldNames: a FIELD_NAME detector flags the whole string value of any JSON field whose last path segment is one of these.
	FieldNames []string `json:"fieldNames,omitempty"`
	// Words: a DICTIONARY detector flags each whole-word, case-insensitive occurrence of one of these.
	Words []string `json:"words,omitempty"`
	// Version: the detector's own version (RFC-006 §17 detector_version), copied onto every finding it produces.
	Version string `json:"version,omitempty"`
}

type MatchConditions struct {
	Sources           []string
	JobTypes          []string
	Queues            []string
	FieldPaths        []string
	PIITypes          []string
	DetectorIDs       []string `json:"detectorIds"`
	MinimumConfidence float64
	Labels            []string
}

type PolicyRule struct {
	ID       string          `json:"id"`
	Priority int             `json:"priority"`
	Match    MatchConditions `json:"match"`
	Action   PolicyAction    `json:"action"`
}

type PolicyAction struct {
	Type        string     `json:"type"`
	Replacement string     `json:"replacement"`
	ReasonCode  string     `json:"reasonCode"`
	Mask        MaskConfig `json:"mask"`
}

type MaskConfig struct {
	Strategy          string `json:"strategy"`
	VisibleCharacters int    `json:"visibleCharacters"`
	MaskCharacter     string `json:"maskCharacter"`
	DomainMode        string `json:"domainMode"`

	// RFC-006 §13: how many characters of the part before the "@" stay visible
	// for the EMAIL strategy. Falls back to VisibleCharacters when unset.
	//
	// omitempty is REQUIRED here, not cosmetic. LoadPolicy computes the policy
	// checksum as sha256(json.Marshal(policy.Spec)), so adding a field WITHOUT
	// omitempty would make every existing policy marshal differently, fail its
	// checksum, and refuse to load. With omitempty a zero value is omitted and
	// every existing policy keeps byte-identical output. It must also stay the
	// LAST field so the order of the existing fields is untouched.
	LocalVisiblePrefix int `json:"localVisiblePrefix,omitempty"`
}

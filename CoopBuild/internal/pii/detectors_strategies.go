package pii

import (
	"net"
	"regexp"
	"strings"

	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD 5 (RFC-006 §5): detector strategies and validators beyond a plain regex.
//
//	REGEX       a pattern, optionally narrowed by a Validator so that a bare number is not PII
//	FIELD_NAME  the whole string value of a JSON field whose name is in FieldNames
//	DICTIONARY  each whole-word, case-insensitive occurrence of one of Words
//
// NOT BUILT, on purpose: context-aware (ML) detection and external detector plugins. A policy that names a type other than the
// three above is rejected when it is loaded (ValidatePolicy) instead of being treated as a regex with an empty pattern.

const (
	DetectorRegex      = "REGEX"
	DetectorFieldName  = "FIELD_NAME"
	DetectorDictionary = "DICTIONARY"

	ValidatorLuhn      = "LUHN"
	ValidatorThaiNatID = "THAI_NATIONAL_ID"
	ValidatorIP        = "IP"
)

var knownValidators = []string{ValidatorLuhn, ValidatorThaiNatID, ValidatorIP}

// detectorKind is the strategy of a detector; an empty Type has always meant REGEX.
func detectorKind(det models.DetectorDefinition) string {
	if det.Type == "" {
		return DetectorRegex
	}
	return det.Type
}

// validatorFor is the validator that applies to a REGEX detector. A CreditCard detector with no validator named keeps the Luhn check
// it always had, so a policy written before PRD 5 behaves the same.
func validatorFor(det models.DetectorDefinition) string {
	if det.Validator == "" && det.PIIType == "CreditCard" {
		return ValidatorLuhn
	}
	return det.Validator
}

// passesValidator reports whether a regex match is accepted by the named validator. An unknown validator rejects (fails closed for
// the finding, not the scan): ValidatePolicy refuses such a policy before it can be active.
func passesValidator(name, match string) bool {
	switch name {
	case "":
		return true
	case ValidatorLuhn:
		return isValidLuhn(match)
	case ValidatorThaiNatID:
		return isValidThaiNationalID(match)
	case ValidatorIP:
		return net.ParseIP(match) != nil
	}
	return false
}

// isValidThaiNationalID checks the 13-digit Thai citizen id: the first digit is 1-8 and the last digit is the mod-11 check digit of
// the first twelve (weights 13 down to 2). Dashes and spaces are ignored. A random 13-digit number passes about 1 time in 10.
func isValidThaiNationalID(s string) bool {
	digits := make([]int, 0, 13)
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits = append(digits, int(r-'0'))
		case r == '-' || r == ' ':
		default:
			return false
		}
	}
	if len(digits) != 13 || digits[0] == 0 || digits[0] == 9 {
		return false
	}
	sum := 0
	for i := 0; i < 12; i++ {
		sum += digits[i] * (13 - i)
	}
	return (11-sum%11)%10 == digits[12]
}

// lastFieldName is the name of the last segment of a field path, without any array index: "a.b[2].fullName" -> "fullName",
// "xs[0]" -> "xs". Keys are escaped by jsonChildPath (a dot inside a key is `\.`), so only an unescaped dot splits.
func lastFieldName(path string) string {
	start := 0
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '\\':
			i++
		case '.':
			start = i + 1
		}
	}
	name := path[start:]
	for strings.HasSuffix(name, "]") {
		open := strings.LastIndex(name, "[")
		if open <= 0 {
			break
		}
		name = name[:open]
	}
	return strings.ReplaceAll(name, `\`, "")
}

// normName makes a field name easy to compare against a policy's FieldNames list, regardless of how either
// side was typed: it strips underscores, hyphens, and spaces, then lowercases what's left. So "full_name",
// "Full-Name", and "full name" all normalize to "fullname" and are treated as the same field.
func normName(s string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(s))
}

// fieldNameListed reports whether name (a JSON field's own key) matches any entry in list (a FIELD_NAME
// detector's configured FieldNames), comparing both sides after normName so formatting differences in the
// policy file don't cause a miss. An empty/blank name never matches anything, even against an empty entry.
func fieldNameListed(list []string, name string) bool {
	n := normName(name)
	if n == "" {
		return false
	}
	for _, f := range list {
		if normName(f) == n {
			return true
		}
	}
	return false
}

// dictionaryRegexp builds the whole-word, case-insensitive matcher for a word list.
func dictionaryRegexp(words []string) (*regexp.Regexp, error) {
	parts := make([]string, 0, len(words))
	for _, w := range words {
		if w = strings.TrimSpace(w); w != "" {
			parts = append(parts, regexp.QuoteMeta(w))
		}
	}
	return regexp.Compile(`(?i)\b(?:` + strings.Join(parts, "|") + `)\b`)
}

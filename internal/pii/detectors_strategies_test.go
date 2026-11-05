package pii

import (
	"encoding/json"
	"strings"
	"testing"

	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD 5 (RFC-006 §5, §17): validators, FIELD_NAME and DICTIONARY detectors, detector_version, load-time validation.

func defaultPolicyForTest(t *testing.T) models.PIIPolicy {
	t.Helper()
	p, err := LoadPolicy("../../policies/default.json")
	if err != nil {
		t.Fatalf("the shipped default policy must load: %v", err)
	}
	return p
}

func typesFound(t *testing.T, p models.PIIPolicy, payload string) map[string]int {
	t.Helper()
	ev, failed, ok := DetectJSON(payload, p.Spec.Detectors, p, "JOB_PAYLOAD", "T", "q")
	if !ok || len(failed) > 0 {
		t.Fatalf("payload did not scan cleanly: ok=%v failed=%v", ok, failed)
	}
	// two detectors can match the same text (the original phone pattern and the Thai one); overlap resolution is part of the real flow
	ev = DropIgnored(ResolveOverlaps(ev))
	got := map[string]int{}
	for _, e := range ev {
		got[string(e.Finding.Type)]++
	}
	return got
}

func TestThaiNationalID_ChecksumDecidesWhatIsPII(t *testing.T) {
	p := defaultPolicyForTest(t)
	tests := []struct {
		name, value string
		want        int
	}{
		{"valid, plain", "1101700230708", 1},
		{"valid, dashed", "1-1017-00230-70-8", 1},
		{"13 digits with a wrong check digit are just a number", "1101700230705", 0},
		{"a valid checksum but a first digit of 0 is not an id", "0101700230700", 0},
		{"a valid checksum but a first digit of 9 is not an id", "9101700230703", 0},
		{"a 14-digit run is not an id", "11017002307081", 0},
		{"a 12-digit run is not an id", "110170023070", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := typesFound(t, p, `{"note":"`+tt.value+`"}`)["NationalId"]
			if got != tt.want {
				t.Fatalf("%q: %d NationalId findings, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestIsValidThaiNationalID_Directly(t *testing.T) {
	for v, want := range map[string]bool{
		"1101700230708": true, "1-1017-00230-70-8": true, "1101700230709": false,
		"": false, "abc": false, "110170023070x": false, "9101700230703": false, "0101700230700": false,
	} {
		if got := isValidThaiNationalID(v); got != want {
			t.Errorf("isValidThaiNationalID(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestIPAddress_OnlyRealAddressesCount(t *testing.T) {
	p := defaultPolicyForTest(t)
	for v, want := range map[string]int{
		"192.168.1.20": 1, "8.8.8.8": 1, "999.1.1.1": 0, "256.256.256.256": 0, "1.2.3": 0,
		"2001:db8:85a3:0:0:8a2e:370:7334": 1,
	} {
		if got := typesFound(t, p, `{"x":"`+v+`"}`)["IPAddress"]; got != want {
			t.Errorf("%q: %d IPAddress findings, want %d", v, got, want)
		}
	}
}

func TestThaiPhone_Forms(t *testing.T) {
	p := defaultPolicyForTest(t)
	for v, want := range map[string]int{
		"081-234-5678": 1, "0812345678": 1, "02-123-4567": 1, "+66 81 234 5678": 1, "+66812345678": 1,
		"0712345678": 0, "81234567": 0,
	} {
		if got := typesFound(t, p, `{"x":"call `+v+` now"}`)["Phone"]; got != want {
			t.Errorf("%q: %d Phone findings, want %d", v, got, want)
		}
	}
}

func TestPassportAndBankAccount(t *testing.T) {
	p := defaultPolicyForTest(t)

	if got := typesFound(t, p, `{"doc":"AA1234567"}`)["Passport"]; got != 1 {
		t.Errorf("a passport-shaped value: %d findings, want 1", got)
	}
	if got := typesFound(t, p, `{"doc":"ORD1234567"}`)["Passport"]; got != 0 {
		t.Errorf("an order id is not a passport: %d findings", got)
	}
	if got := typesFound(t, p, `{"passportNo":"x 99"}`)["Passport"]; got != 1 {
		t.Errorf("a passport FIELD: %d findings, want 1", got)
	}
	if got := typesFound(t, p, `{"note":"123-4-56789-0"}`)["BankAccount"]; got != 1 {
		t.Errorf("a dashed bank account: %d findings, want 1", got)
	}
	// a bare digit run is not a bank account; only the field name says so
	if got := typesFound(t, p, `{"note":"4567891230"}`)["BankAccount"]; got != 0 {
		t.Errorf("a bare number must not be a bank account: %d findings", got)
	}
	if got := typesFound(t, p, `{"accountNumber":"4567891230"}`)["BankAccount"]; got != 1 {
		t.Errorf("an accountNumber field: %d findings, want 1", got)
	}
}

func TestFieldNameDetector_UsesTheLastSegmentAndNormalisesTheName(t *testing.T) {
	p := defaultPolicyForTest(t)
	for _, tt := range []struct {
		name, payload string
		want          int
	}{
		{"top level", `{"fullName":"Somchai Jaidee"}`, 1},
		{"nested", `{"customer":{"lastName":"Jaidee"}}`, 1},
		{"a list under the field: each string is a name", `{"firstName":["A","B"]}`, 2},
		{"inside an array", `{"people":[{"firstName":"A"},{"firstName":"B"},{"nickname":"C"}]}`, 2},
		{"snake case and any case", `{"FIRST_NAME":"A","last-name":"B"}`, 2},
		{"a field that is not listed", `{"name":"nightly report","title":"Dr"}`, 0},
		{"the parent being listed does not matter", `{"fullName":{"unrelated":"x"}}`, 0},
		{"an empty value has nothing to protect", `{"fullName":"   "}`, 0},
		{"a dotted key is one whole name, not two segments", `{"a.fullName":"x"}`, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := typesFound(t, p, tt.payload)["PersonName"]; got != tt.want {
				t.Fatalf("%d PersonName findings, want %d", got, tt.want)
			}
		})
	}
}

func TestFieldNameDetector_NeedsAFieldPath(t *testing.T) {
	p := defaultPolicyForTest(t)
	found, _ := Detect("Somchai Jaidee", p.Spec.Detectors)
	for _, f := range found {
		if f.Type == "PersonName" {
			t.Fatal("plain text has no field name, so a FIELD_NAME detector must find nothing in it")
		}
	}
	found, _ = DetectAt("customer.fullName", "Somchai Jaidee", p.Spec.Detectors)
	n := 0
	for _, f := range found {
		if f.Type == "PersonName" {
			n++
			if f.Match != "Somchai Jaidee" || f.Start != 0 || f.End != len("Somchai Jaidee") || f.FieldPath != "customer.fullName" {
				t.Fatalf("a FIELD_NAME finding covers the whole value: %+v", f)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d PersonName findings, want 1", n)
	}
}

func TestDictionaryDetector_WholeWordsAnyCase(t *testing.T) {
	det := []models.DetectorDefinition{{ID: "d", PIIType: "AddressHint", Type: "DICTIONARY", Enabled: true, Words: []string{"soi", "Moo"}}}
	for text, want := range map[string]int{
		"12 Soi 5": 1, "soi": 1, "MOO 3, soi 9": 2, "soiled": 0, "dismoo": 0, "asoi b": 0, "nothing here": 0,
	} {
		f, failed := Detect(text, det)
		if len(failed) > 0 || len(f) != want {
			t.Errorf("%q: %d findings (failed %v), want %d", text, len(f), failed, want)
		}
	}
	f, _ := Detect("go to Soi 5", det)
	if len(f) != 1 || f[0].Match != "Soi" || f[0].Start != 6 || f[0].End != 9 {
		t.Fatalf("the finding must be the word itself with its position: %+v", f)
	}
}

func TestDictionaryDetector_WordsAreLiteralNotRegex(t *testing.T) {
	det := []models.DetectorDefinition{{ID: "d", PIIType: "X", Type: "DICTIONARY", Enabled: true, Words: []string{"a.c"}}}
	if f, _ := Detect("abc", det); len(f) != 0 {
		t.Fatal("a dot in a word must not behave as a regex wildcard")
	}
	if f, _ := Detect("a.c", det); len(f) != 1 {
		t.Fatal("the literal word must match")
	}
}

func TestDetectorVersion_TravelsOnTheFinding(t *testing.T) {
	det := []models.DetectorDefinition{
		{ID: "v", PIIType: "Phone", Type: "REGEX", Enabled: true, Pattern: `\d{3}-\d{3}-\d{4}`, Version: "7"},
		{ID: "u", PIIType: "SSN", Type: "REGEX", Enabled: true, Pattern: `\d{3}-\d{2}-\d{4}`},
	}
	f, _ := Detect("555-123-4567 and 123-45-6789", det)
	got := map[string]string{}
	for _, x := range f {
		got[x.DetectorID] = x.DetectorVersion
	}
	if got["v"] != "7" || got["u"] != "" {
		t.Fatalf("versions = %v, want v=7 and u empty", got)
	}
}

func TestOldPolicies_KeepTheirChecksum(t *testing.T) {
	// the new fields are omitempty and last: a detector that does not use them marshals exactly as before PRD 5
	b, _ := json.Marshal(models.DetectorDefinition{ID: "a", PIIType: "Phone", Type: "REGEX", Enabled: true, Pattern: "x", MinimumConfidence: 1})
	want := `{"ID":"a","PIIType":"Phone","Type":"REGEX","Enabled":true,"Pattern":"x","MinimumConfidence":1}`
	if string(b) != want {
		t.Fatalf("marshal changed, every existing policy checksum would break:\n got %s\nwant %s", b, want)
	}
}

func TestCreditCardKeepsItsLuhnCheckWithoutNamingAValidator(t *testing.T) {
	det := []models.DetectorDefinition{{ID: "c", PIIType: "CreditCard", Type: "REGEX", Enabled: true, Pattern: `\d{4}-\d{4}-\d{4}-\d{4}`}}
	if f, _ := Detect("4111-1111-1111-1111", det); len(f) != 1 {
		t.Fatal("a valid card number must be found")
	}
	if f, _ := Detect("4111-1111-1111-1112", det); len(f) != 0 {
		t.Fatal("a number that fails Luhn is not a card")
	}
}

func TestValidatePolicy_RefusesBadDetectorsBeforeActivation(t *testing.T) {
	good := models.DetectorDefinition{ID: "g", PIIType: "X", Type: "REGEX", Enabled: true, Pattern: "a"}
	for _, tt := range []struct {
		name string
		det  models.DetectorDefinition
		want string
	}{
		{"unknown type", models.DetectorDefinition{ID: "d", Type: "ML", Enabled: true}, `unknown type "ML"`},
		{"unknown validator", models.DetectorDefinition{ID: "d", Type: "REGEX", Enabled: true, Pattern: "a", Validator: "ROT13"}, `unknown validator "ROT13"`},
		{"regex without a pattern", models.DetectorDefinition{ID: "d", Type: "REGEX", Enabled: true}, "no pattern"},
		{"bad regex", models.DetectorDefinition{ID: "d", Type: "REGEX", Enabled: true, Pattern: "("}, "invalid regex"},
		{"field name without names", models.DetectorDefinition{ID: "d", Type: "FIELD_NAME", Enabled: true}, "no fieldNames"},
		{"field name that is blank", models.DetectorDefinition{ID: "d", Type: "FIELD_NAME", Enabled: true, FieldNames: []string{"a", " _ "}}, "blank field name"},
		{"dictionary without words", models.DetectorDefinition{ID: "d", Type: "DICTIONARY", Enabled: true}, "no words"},
		{"dictionary with a blank word", models.DetectorDefinition{ID: "d", Type: "DICTIONARY", Enabled: true, Words: []string{"ok", "  "}}, "blank word"},
		{"validator on a field name", models.DetectorDefinition{ID: "d", Type: "FIELD_NAME", Enabled: true, FieldNames: []string{"a"}, Validator: "LUHN"}, "cannot have a validator"},
		{"validator on a dictionary", models.DetectorDefinition{ID: "d", Type: "DICTIONARY", Enabled: true, Words: []string{"a"}, Validator: "LUHN"}, "cannot have a validator"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var p models.PIIPolicy
			p.Spec.Detectors = []models.DetectorDefinition{good, tt.det}
			problems := strings.Join(ValidatePolicy(p), "\n")
			if !strings.Contains(problems, tt.want) {
				t.Fatalf("problems %q do not mention %q", problems, tt.want)
			}
		})
	}

	var ok models.PIIPolicy
	ok.Spec.Detectors = []models.DetectorDefinition{
		good,
		{ID: "f", Type: "FIELD_NAME", Enabled: true, FieldNames: []string{"fullName"}},
		{ID: "w", Type: "DICTIONARY", Enabled: true, Words: []string{"soi"}},
		{ID: "n", Type: "", Enabled: true, Pattern: "b", Validator: "THAI_NATIONAL_ID"},
		{ID: "off", Type: "ML", Enabled: false}, // a disabled detector is not run, so it is not judged
	}
	if p := ValidatePolicy(ok); len(p) != 0 {
		t.Fatalf("a valid policy was refused: %v", p)
	}
}

func TestADetectorWithAnUnknownTypeCannotMatchEverything(t *testing.T) {
	// before PRD 5 an unknown type fell into the regex path with an empty pattern, which matches at every position
	f, failed := Detect("hello", []models.DetectorDefinition{{ID: "x", PIIType: "X", Type: "BUILTIN", Enabled: true}})
	if len(f) != 0 || len(failed) != 1 {
		t.Fatalf("findings=%d failed=%v: an unknown type must produce no findings and be reported as failed", len(f), failed)
	}
}

func TestDefaultPolicy_EveryNewTypeHasARuleThatActsOnIt(t *testing.T) {
	p := defaultPolicyForTest(t)
	payload := `{"id":"1101700230708","passport":"AA1234567","accountNumber":"4567891230","ip":"10.1.2.3","dob":"1990-01-02","fullName":"Somchai Jaidee","address":"1 Main Road","contact":"081-234-5678"}`
	ev, _, _ := DetectJSON(payload, p.Spec.Detectors, p, "JOB_PAYLOAD", "T", "q")
	ev = DropIgnored(ResolveOverlaps(ev))
	action := map[string]string{}
	for _, e := range ev {
		action[string(e.Finding.Type)] = e.Rule.Action.Type
	}
	for _, typ := range []string{"NationalId", "Passport", "BankAccount", "IPAddress", "DateOfBirth", "PersonName", "Address", "Phone"} {
		if action[typ] != "REDACT" {
			t.Errorf("%s: action %q, want REDACT (found %v)", typ, action[typ], action)
		}
	}
	// address words alone are only observed; they are a hint, not an address
	if f, _ := Detect("moo 3", p.Spec.Detectors); len(f) != 1 || f[0].Type != "AddressHint" {
		t.Fatalf("address words must be found as AddressHint: %+v", f)
	}
	hint, _, _ := DetectJSON(`{"note":"moo 3"}`, p.Spec.Detectors, p, "JOB_PAYLOAD", "T", "q")
	if len(hint) != 1 || hint[0].Rule.Action.Type != "OBSERVE" {
		t.Fatalf("address words must be observed, not redacted: %+v", hint)
	}
}

func TestDefaultPolicy_EveryDetectorHasAVersion(t *testing.T) {
	// the dashboard used to say "(unversioned)" for all of them
	for _, d := range defaultPolicyForTest(t).Spec.Detectors {
		if d.Version == "" {
			t.Errorf("detector %s has no version", d.ID)
		}
	}
}

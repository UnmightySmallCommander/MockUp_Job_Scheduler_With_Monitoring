package pii

import "testing"

func TestParseStoreRaw(t *testing.T) {
	for raw, want := range map[string]bool{"": true, "true": true, " TRUE ": true, "false": false, "False": false} {
		if got, err := ParseStoreRaw(raw); err != nil || got != want {
			t.Errorf("%q gave %v %v, want %v", raw, got, err, want)
		}
	}
	for _, bad := range []string{"flase", "0", "yes", "no"} {
		if _, err := ParseStoreRaw(bad); err == nil {
			t.Errorf("%q must be refused: a typo must not silently keep storing raw values", bad)
		}
	}
}

func TestParseKeyVersion(t *testing.T) {
	if v, err := ParseKeyVersion(""); err != nil || v != "1" {
		t.Fatalf("blank is 1, got %q %v", v, err)
	}
	if v, err := ParseKeyVersion(" v2.rot-1 "); err != nil || v != "v2.rot-1" {
		t.Fatalf("got %q %v", v, err)
	}
	for _, bad := range []string{"-x", "a b", "a/b", "x234567890123456789012345678901234"} {
		if _, err := ParseKeyVersion(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestConfigureRawSettings_ABadValueChangesNothing(t *testing.T) {
	t.Cleanup(func() { _ = ConfigureRawSettings(func(string) string { return "" }) })
	_ = ConfigureRawSettings(func(k string) string {
		if k == "PII_FINGERPRINT_KEY_VERSION" {
			return "keep"
		}
		return ""
	})
	err := ConfigureRawSettings(func(k string) string {
		switch k {
		case "PII_STORE_RAW_VALUES":
			return "false"
		case "PII_FINGERPRINT_KEY_VERSION":
			return "bad value!"
		}
		return ""
	})
	if err == nil || !StoreRawValues() || FingerprintKeyVersion() != "keep" {
		t.Fatalf("a failed configure must change neither setting: err=%v store=%v version=%q", err, StoreRawValues(), FingerprintKeyVersion())
	}
}

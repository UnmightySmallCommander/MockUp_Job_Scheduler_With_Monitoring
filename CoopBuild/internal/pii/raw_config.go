package pii

import (
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
)

// RFC-006 s18 (PRD 9): two settings about what a finding keeps.
//
//   PII_STORE_RAW_VALUES        true (default) or false. false: no encrypted raw value is written to the vault at all, so the platform
//                               keeps only keyed fingerprints (RFC-006 s18's own default). The default stays true because the admin
//                               vault-read route and the PRD's access-controlled raw-value requirement depend on it; the vault is
//                               encrypted, access-scoped, audited and expires (PII_VAULT_RETENTION_HOURS, default 12).
//   PII_FINGERPRINT_KEY_VERSION a label stored on every finding next to its fingerprint, so a rotated key can be told apart from the old
//                               one (default "1"). Change it when you change PII_FINGERPRINT_KEY.

var (
	storeRaw        atomic.Bool
	fingerprintVers atomic.Value // string
	versionRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
)

func init() {
	storeRaw.Store(true)
	fingerprintVers.Store("1")
}

// ParseStoreRaw validates PII_STORE_RAW_VALUES: blank is true, otherwise exactly true or false.
func ParseStoreRaw(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "true":
		return true, nil
	case "false":
		return false, nil
	}
	return true, fmt.Errorf("PII_STORE_RAW_VALUES %q must be true or false", raw)
}

// ParseKeyVersion validates PII_FINGERPRINT_KEY_VERSION: blank is "1", otherwise 1 to 32 characters of letters, digits . _ -.
func ParseKeyVersion(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "1", nil
	}
	if !versionRe.MatchString(raw) {
		return "", fmt.Errorf("PII_FINGERPRINT_KEY_VERSION %q must be 1 to 32 characters of letters, digits, . _ -", raw)
	}
	return raw, nil
}

// ConfigureRawSettings reads both settings once at start. A bad value is an error and changes nothing.
func ConfigureRawSettings(getenv func(string) string) error {
	store, err := ParseStoreRaw(getenv("PII_STORE_RAW_VALUES"))
	if err != nil {
		return err
	}
	version, err := ParseKeyVersion(getenv("PII_FINGERPRINT_KEY_VERSION"))
	if err != nil {
		return err
	}
	storeRaw.Store(store)
	fingerprintVers.Store(version)
	return nil
}

// StoreRawValues reports whether encrypted raw values are written to the vault.
func StoreRawValues() bool { return storeRaw.Load() }

// FingerprintKeyVersion is the label stored with each fingerprint.
func FingerprintKeyVersion() string { return fingerprintVers.Load().(string) }

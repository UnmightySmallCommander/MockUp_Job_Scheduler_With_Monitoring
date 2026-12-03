package models

import (
	"time"

	"gorm.io/gorm"
)

// PolicyRevision is the exact text of a policy that was activated, kept so it can be put back (PRD 5, RFC-006 §16 rollback). A
// PolicyActivation only records THAT a policy was activated; it holds no body, so on its own it cannot be rolled back to.
//
// A revision is immutable: it is written once, keyed by the policy's checksum, and never updated. Activating the same spec twice
// stores one revision.
type PolicyRevision struct {
	gorm.Model

	PolicyName    string
	PolicyVersion int
	// Checksum is the policy's spec checksum, the same value PolicyActivation.Checksum records.
	Checksum string `gorm:"uniqueIndex"`
	// Body is the policy file exactly as it was activated.
	Body     string `json:"-"`
	StoredAt time.Time
}

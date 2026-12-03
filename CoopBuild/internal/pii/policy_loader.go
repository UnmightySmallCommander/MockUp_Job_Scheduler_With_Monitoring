package pii

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm/clause"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

type EvaluatedFinding struct {
	Finding Finding
	Rule    models.PolicyRule // the resolved rule for this finding
}

var LoadedPolicy atomic.Pointer[models.PIIPolicy]

func GetLoadedPolicy() models.PIIPolicy {
	return *LoadedPolicy.Load()
}

func LoadPolicy(path string) (models.PIIPolicy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return models.PIIPolicy{}, err
	}
	return ParsePolicy(data)
}

// ParsePolicy takes the text of a policy and returns it only if its checksum matches its spec and it passes ValidatePolicy. Both
// LoadPolicy (a file) and rollback (a stored revision) go through it, so a stored revision is held to today's rules, not the rules
// of the day it was saved.
func ParsePolicy(data []byte) (models.PIIPolicy, error) {
	var policy models.PIIPolicy
	if err := json.Unmarshal(data, &policy); err != nil {
		return models.PIIPolicy{}, err
	}

	policySpec, err := json.Marshal(policy.Spec)
	if err != nil {
		return models.PIIPolicy{}, err
	}

	hash := sha256.Sum256(policySpec)

	result := hex.EncodeToString(hash[:])

	if result != policy.Metadata.Checksum {
		return models.PIIPolicy{}, fmt.Errorf("policy checksum mismatch: expected %s, computed %s", policy.Metadata.Checksum, result)
	}

	problems := ValidatePolicy(policy)

	if len(problems) > 0 {
		return models.PIIPolicy{}, fmt.Errorf("policy validation failed:\n%s", strings.Join(problems, "\n"))
	}

	return policy, nil
}

func EvaluatePolicy(findings []Finding, policy models.PIIPolicy, source string, jobType string, queue string) []EvaluatedFinding {
	evaluated := []EvaluatedFinding{}

	for _, finding := range findings {
		ctx := MatchContext{
			Source:     source,
			JobType:    jobType,
			Queue:      queue,
			PIIType:    string(finding.Type),
			DetectorID: finding.DetectorID,
			Confidence: 1.0, // TODO: does Finding carry a real confidence value anywhere yet, or is this still always 1.0?
		}
		rule := ResolveRule(ctx, policy)
		evaluated = append(evaluated, EvaluatedFinding{Finding: finding, Rule: rule})
	}

	return evaluated
}

// ActivatePolicy is ActivatePolicyAs with the actor defaulted to the source, so
// startup (source "system") and every existing caller keep working unchanged.
func ActivatePolicy(ctx context.Context, path string, trigger string, source string) (models.PIIPolicy, error) {
	return ActivatePolicyAs(ctx, path, trigger, source, source)
}

// ActivatePolicyAs loads and activates a policy file, recording who asked.
//
// RFC-006 §33 wants every policy mutation audited with actor, revision, checksum
// and result. A failed activation now records the trigger and actor as well, which
// it did not before, so "who tried to reload a broken policy" is answerable.
func ActivatePolicyAs(ctx context.Context, path string, trigger string, source string, actor string) (models.PIIPolicy, error) {
	if actor == "" {
		actor = source
	}

	data, err := os.ReadFile(path)
	var policy models.PIIPolicy
	if err == nil {
		policy, err = ParsePolicy(data)
	}

	activation := models.PolicyActivation{
		ActivatedAt: time.Now().UTC(),
		Trigger:     trigger,
		Actor:       actor,
	}

	if err != nil {
		activation.Result = "FAILED"
		activation.FailureReason = err.Error()
		database.DB.WithContext(ctx).Create(&activation)
		events.LogEvent(ctx, "system", "pii.policy_reload_failed", source)
		return models.PIIPolicy{}, err
	}

	activation.PolicyName = policy.Metadata.Name
	activation.PolicyVersion = policy.Metadata.Version
	activation.Checksum = policy.Metadata.Checksum
	activation.Result = "SUCCESS"
	database.DB.WithContext(ctx).Create(&activation)

	// PRD 5: keep the exact text that was activated, so it can be rolled back to. Failing to store it does not undo the activation
	// (the policy is valid and in force); it only means this revision cannot be rolled back to, which is logged.
	if err := storeRevision(ctx, policy, data); err != nil {
		slog.Error("could not store the policy revision, it cannot be rolled back to", "checksum", policy.Metadata.Checksum, "error", err)
	}

	LoadedPolicy.Store(&policy)
	events.LogEvent(ctx, "system", "pii.policy_activated", source)

	return policy, nil
}

// storeRevision saves a policy's text under its checksum. Revisions are immutable, so an existing one is left as it is.
func storeRevision(ctx context.Context, policy models.PIIPolicy, body []byte) error {
	return database.DB.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "checksum"}}, DoNothing: true}).Create(&models.PolicyRevision{
		PolicyName:    policy.Metadata.Name,
		PolicyVersion: policy.Metadata.Version,
		Checksum:      policy.Metadata.Checksum,
		Body:          string(body),
		StoredAt:      time.Now().UTC(),
	}).Error
}

// Rollback errors, so the handler can answer with the right status.
var (
	ErrRevisionNotFound = errors.New("no stored policy revision has that checksum")
	ErrAlreadyActive    = errors.New("that revision is already the active policy")
)

// policyWriteMu serialises the operations that rewrite the policy file, so two rollbacks cannot interleave their writes.
var policyWriteMu sync.Mutex

// RollbackPolicy puts a stored revision back in force as a NEW activation (trigger ROLLBACK), so history shows it as an event rather
// than rewriting the past. Steps, in this order so a failure leaves the system as it was:
//
//  1. find the revision and parse it with today's validation (ParsePolicy); nothing is changed if either fails
//  2. write its text over the policy file atomically (temp file, then rename), so a restart loads the rolled-back policy and the
//     file never drifts from the active policy
//  3. activate from the file; if that fails, the previous file text is written back
func RollbackPolicy(ctx context.Context, path, checksum, source, actor string) (models.PIIPolicy, error) {
	policyWriteMu.Lock()
	defer policyWriteMu.Unlock()

	var rev models.PolicyRevision
	if err := database.DB.WithContext(ctx).Where("checksum = ?", checksum).First(&rev).Error; err != nil {
		return models.PIIPolicy{}, ErrRevisionNotFound
	}
	target, err := ParsePolicy([]byte(rev.Body))
	if err != nil {
		return models.PIIPolicy{}, fmt.Errorf("stored revision no longer passes validation: %w", err)
	}
	if target.Metadata.Checksum != rev.Checksum {
		return models.PIIPolicy{}, errors.New("stored revision does not match the checksum it was stored under")
	}
	if target.Metadata.Checksum == GetLoadedPolicy().Metadata.Checksum {
		return models.PIIPolicy{}, ErrAlreadyActive
	}

	previous, readErr := os.ReadFile(path)
	if err := writeFileAtomic(path, []byte(rev.Body)); err != nil {
		return models.PIIPolicy{}, fmt.Errorf("could not write the policy file: %w", err)
	}

	policy, err := ActivatePolicyAs(ctx, path, "ROLLBACK", source, actor)
	if err != nil {
		if readErr == nil {
			if werr := writeFileAtomic(path, previous); werr != nil {
				slog.Error("rollback failed and the previous policy file could not be restored", "error", werr)
			}
		}
		return models.PIIPolicy{}, err
	}
	return policy, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".policy-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	mode := os.FileMode(0o644) // CreateTemp makes 0600; keep the policy file readable as it was
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.Chmod(name, mode); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

package handlers

import (
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
)

type ActivePolicyResponse struct {
	Name           string                  `json:"name"`
	Version        int                     `json:"version"`
	Checksum       string                  `json:"checksum"`
	DetectorCount  int                     `json:"detector_count"`
	RuleCount      int                     `json:"rule_count"`
	LastActivation models.PolicyActivation `json:"last_activation"`

	// RFC-006 §32: whether the file on disk still matches the active policy. Additive.
	Drift pii.DriftStatus `json:"drift"`
}

func GetActivePolicy(c *gin.Context) {

	fmt.Println("[Database] Fetching Active Policy")
	var activePolicyReponse ActivePolicyResponse
	var activePolicy models.PolicyActivation
	// .Error: without it ap_err is the *gorm.DB itself, which is never nil, so last_activation was never filled in
	ap_err := database.DB.WithContext(c.Request.Context()).Where("result = ?", "SUCCESS").Order("activated_at DESC").First(&activePolicy).Error
	if ap_err == nil {
		activePolicyReponse.LastActivation = activePolicy
	} else {
		fmt.Println("no policy activation record found:", ap_err)
	}

	policy := pii.GetLoadedPolicy()
	metadata := policy.Metadata

	activePolicyReponse.Name = metadata.Name
	activePolicyReponse.Version = metadata.Version
	activePolicyReponse.Checksum = metadata.Checksum
	activePolicyReponse.DetectorCount = len(policy.Spec.Detectors)
	activePolicyReponse.RuleCount = len(policy.Spec.Rules)
	activePolicyReponse.Drift = pii.CheckPolicyDrift(pii.DefaultPolicyPath)

	c.JSON(http.StatusOK, activePolicyReponse)
}

func PostReloadPolicy(c *gin.Context) {
	ctx := c.Request.Context()

	// RFC-006 §33: the activation is audited with the authenticated principal, which
	// the auth middleware stores under "actor". It used to record the literal "api".
	policy, err := pii.ActivatePolicyAs(ctx, pii.DefaultPolicyPath, "MANUAL_RELOAD", "api", c.GetString("actor"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"name":     policy.Metadata.Name,
		"version":  policy.Metadata.Version,
		"checksum": policy.Metadata.Checksum,
	})
}

// validChecksum is what a checksum looks like: 64 lowercase hex characters. Anything else is refused before it reaches a query.
func validChecksum(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// PostRollbackPolicy (PRD 5, RFC-006 §16) activates a stored revision as a new activation with trigger ROLLBACK.
func PostRollbackPolicy(c *gin.Context) {
	var body struct {
		Checksum string `json:"checksum"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !validChecksum(body.Checksum) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "body must be {\"checksum\": <64 hex characters of a stored revision>}"})
		return
	}

	policy, err := pii.RollbackPolicy(c.Request.Context(), pii.DefaultPolicyPath, body.Checksum, "api", c.GetString("actor"))
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{
			"name":     policy.Metadata.Name,
			"version":  policy.Metadata.Version,
			"checksum": policy.Metadata.Checksum,
			"trigger":  "ROLLBACK",
		})
	case errors.Is(err, pii.ErrRevisionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, pii.ErrAlreadyActive):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
	}
}

// GetPolicyRevisions lists the stored revisions a rollback can go to, newest first, marking the one in force. The body is never sent.
func GetPolicyRevisions(c *gin.Context) {
	var revs []models.PolicyRevision
	if err := database.DB.WithContext(c.Request.Context()).Order("stored_at DESC, id DESC").Limit(50).Find(&revs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	active := pii.GetLoadedPolicy().Metadata.Checksum
	out := make([]gin.H, 0, len(revs))
	for _, r := range revs {
		out = append(out, gin.H{"name": r.PolicyName, "version": r.PolicyVersion, "checksum": r.Checksum, "stored_at": r.StoredAt, "active": r.Checksum == active})
	}
	c.JSON(http.StatusOK, gin.H{"revisions": out})
}

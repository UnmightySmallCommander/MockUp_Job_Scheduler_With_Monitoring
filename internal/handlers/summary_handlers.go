package handlers

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/freshness"
	"MTL_Scheduler_PII_Test/internal/models"
)

// RFC-009 §25 / RFC-008: the dashboard's alert and PII tiles used to count the newest 50 / 200 rows it had fetched, so the numbers were
// wrong as soon as there were more. These two endpoints count in the database and the dashboard only displays them.

// AlertsNewWindow is how recent an alert must be to count as "new".
const AlertsNewWindow = 15 * time.Minute

type AlertSubjectCount struct {
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
	Active      int    `json:"active"`
}

type AlertSummary struct {
	Active           int            `json:"active"`             // every alert that is not RESOLVED
	ActiveBySeverity map[string]int `json:"active_by_severity"` // INFO | WARNING | CRITICAL
	Acknowledged     int            `json:"acknowledged"`
	New              int            `json:"new"` // opened within AlertsNewWindow, any status
	NewWindowMinutes int            `json:"new_window_minutes"`

	// The three subjects with the most active alerts (RUN / QUEUE / WORKER / ...), most first; ties break by name so the order is stable.
	TopSubjects []AlertSubjectCount `json:"top_subjects"`

	Freshness freshness.FreshnessInfo `json:"freshness"`
	Live      freshness.LiveInfo      `json:"live"`
}

// GET /alerts/summary
func GetAlertSummary(c *gin.Context) {
	ctx := c.Request.Context()

	var groups []struct {
		Severity string
		Status   string
		N        int
	}
	if err := database.DB.WithContext(ctx).Model(&models.Alert{}).Select("severity, status, count(*) AS n").Group("severity, status").Scan(&groups).Error; err != nil {
		fmt.Println("[Alerts] failed to summarise alerts:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to summarise alerts"})
		return
	}

	out := AlertSummary{ActiveBySeverity: map[string]int{}, NewWindowMinutes: int(AlertsNewWindow / time.Minute)}
	for _, g := range groups {
		if g.Status != "RESOLVED" {
			out.Active += g.N
			out.ActiveBySeverity[g.Severity] += g.N
		}
		if g.Status == "ACKNOWLEDGED" {
			out.Acknowledged += g.N
		}
	}

	var newCount int64
	if err := database.DB.WithContext(ctx).Model(&models.Alert{}).Where("opened_at >= ?", time.Now().UTC().Add(-AlertsNewWindow)).Count(&newCount).Error; err != nil {
		fmt.Println("[Alerts] failed to count new alerts:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to summarise alerts"})
		return
	}
	out.New = int(newCount)

	out.TopSubjects = []AlertSubjectCount{}
	if err := database.DB.WithContext(ctx).Model(&models.Alert{}).Select("subject_type, subject_id, count(*) AS active").
		Where("status <> ?", "RESOLVED").Group("subject_type, subject_id").Order("active DESC, subject_type, subject_id").Limit(3).Scan(&out.TopSubjects).Error; err != nil {
		fmt.Println("[Alerts] failed to rank alert subjects:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to summarise alerts"})
		return
	}

	var newest time.Time
	database.DB.WithContext(ctx).Model(&models.Alert{}).Select("max(opened_at)").Scan(&newest)
	out.Freshness = freshness.FreshnessFrom(newest)
	watermark, _ := freshness.CurrentWatermark(ctx)
	out.Live = freshness.LiveInfo{Watermark: watermark}

	c.JSON(http.StatusOK, out)
}

type PIISummary struct {
	Total            int            `json:"total"`
	ByType           map[string]int `json:"by_type"`
	ByAction         map[string]int `json:"by_action"`
	ByRule           map[string]int `json:"by_rule"`
	RunsWithFindings int            `json:"runs_with_findings"`

	Freshness freshness.FreshnessInfo `json:"freshness"`
	Live      freshness.LiveInfo      `json:"live"`
}

// GET /pii/findings/summary. Counts and categories only; never a value (RFC-006, RFC-007 §13).
func GetPIISummary(c *gin.Context) {
	ctx := c.Request.Context()
	out := PIISummary{ByType: map[string]int{}, ByAction: map[string]int{}, ByRule: map[string]int{}}

	count := func(column string, into map[string]int) bool {
		var rows []struct {
			K string
			N int
		}
		if err := database.DB.WithContext(ctx).Model(&models.PIIRecord{}).Select(column + " AS k, count(*) AS n").Group(column).Scan(&rows).Error; err != nil {
			fmt.Println("[PII] failed to summarise findings:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to summarise findings"})
			return false
		}
		for _, r := range rows {
			into[r.K] += r.N
		}
		return true
	}
	if !count("type", out.ByType) || !count("policy_action", out.ByAction) || !count("rule_id", out.ByRule) {
		return
	}
	for _, n := range out.ByType {
		out.Total += n
	}

	var runs int64
	if err := database.DB.WithContext(ctx).Model(&models.PIIRecord{}).Distinct("job_id").Count(&runs).Error; err != nil {
		fmt.Println("[PII] failed to count runs with findings:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to summarise findings"})
		return
	}
	out.RunsWithFindings = int(runs)

	var newest time.Time
	database.DB.WithContext(ctx).Model(&models.PIIRecord{}).Select("max(created_at)").Scan(&newest)
	out.Freshness = freshness.FreshnessFrom(newest)
	watermark, _ := freshness.CurrentWatermark(ctx)
	out.Live = freshness.LiveInfo{Watermark: watermark}

	c.JSON(http.StatusOK, out)
}

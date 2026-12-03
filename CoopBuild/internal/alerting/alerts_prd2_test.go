package alerts

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD s24: a run past its timeout (SLA_VIOLATED annotation) opens a RUN_TIMEOUT alert through the SHIPPED rule file; the warning
// annotation alone (APPROACHING_TIMEOUT) opens none.
func TestSLAViolatedAnnotationOpensARunTimeoutAlert(t *testing.T) {
	if os.Getenv("DB_HOST") == "" {
		t.Skip("no database configured")
	}
	if database.DB == nil {
		database.ConnectDatabase()
	}
	database.DB.AutoMigrate(&models.MonitoringAnnotation{}, &models.Alert{}, &models.Notification{}, &models.EventEnvelope{})
	rules, err := LoadRules("rules.json")
	if err != nil {
		t.Fatalf("the shipped rules must load: %v", err)
	}
	prev := LoadedAlertRules.Load()
	LoadedAlertRules.Store(&rules)
	t.Cleanup(func() {
		if prev != nil {
			LoadedAlertRules.Store(prev)
		}
	})

	job := "prd2-" + ulid.Make().String()
	warn := models.MonitoringAnnotation{AnnotationID: ulid.Make().String(), Type: "APPROACHING_TIMEOUT", SubjectType: "TASK", SubjectID: job, DerivedAt: time.Now().UTC(), Evidence: "{}"}
	sla := models.MonitoringAnnotation{AnnotationID: ulid.Make().String(), Type: "SLA_VIOLATED", SubjectType: "TASK", SubjectID: job, DerivedAt: time.Now().UTC(), Evidence: "{}"}
	database.DB.Create(&warn)
	database.DB.Create(&sla)
	t.Cleanup(func() {
		database.DB.Unscoped().Where("subject_id = ?", job).Delete(&models.MonitoringAnnotation{})
		database.DB.Unscoped().Where("subject_id = ?", job).Delete(&models.Alert{})
		database.DB.Unscoped().Where("job_id = ?", job).Delete(&models.EventEnvelope{})
	})

	RunOpenPass(context.Background())

	var alerts []models.Alert
	database.DB.Where("subject_id = ?", job).Find(&alerts)
	if len(alerts) != 1 || alerts[0].AlertType != "RUN_TIMEOUT" || alerts[0].SourceAnnotationID != sla.AnnotationID {
		t.Fatalf("exactly one RUN_TIMEOUT alert, from the SLA_VIOLATED annotation, expected; got %+v", alerts)
	}
}

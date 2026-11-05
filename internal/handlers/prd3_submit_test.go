package handlers

// PRD Batch 3: POST /tasks (s10.1) and the identity fields (s9).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func postTask(t *testing.T, body string) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/tasks", CreateTask)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/tasks", bytes.NewBufferString(body)))
	var out map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &out)
	if id, ok := out["JobId"].(string); ok && id != "" {
		t.Cleanup(func() {
			database.DB.Unscoped().Where("job_id = ?", id).Delete(&models.Task{})
			database.DB.Unscoped().Where("job_id = ?", id).Delete(&models.EventEnvelope{})
			database.DB.Unscoped().Where("job_id = ?", id).Delete(&models.PIIRecord{})
			database.DB.Unscoped().Where("job_id = ?", id).Delete(&models.PIIVault{})
			database.DB.Unscoped().Where("execution_chain_id = ?", id).Delete(&models.ExecutionChain{})
		})
	}
	return w, out
}

func TestPostTasks_AnUnknownQueueIsA400NotSilentlyRewritten(t *testing.T) {
	w, out := postTask(t, `{"TaskName":"prd3-unknown-queue","TaskType":"Dummy","Payload":"{}","Queue":"billing"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `queue \"billing\" does not exist`) || !strings.Contains(w.Body.String(), "tasks:stream") {
		t.Errorf("the 400 must name the bad queue and the ones that exist: %s", w.Body.String())
	}
	if out["JobId"] != nil {
		t.Error("nothing must be created for a rejected submission")
	}
	var n int64
	database.DB.Model(&models.Task{}).Where("task_name = ?", "prd3-unknown-queue").Count(&n)
	if n != 0 {
		t.Error("nothing stored")
	}
}

func TestPostTasks_TheRealQueueAndNoQueueBothWork(t *testing.T) {
	for _, body := range []string{
		`{"TaskName":"n","TaskType":"Dummy","Payload":"{}"}`,
		`{"TaskName":"n","TaskType":"Dummy","Payload":"{}","Queue":"tasks:stream"}`,
	} {
		w, out := postTask(t, body)
		if w.Code != http.StatusCreated {
			t.Fatalf("%s -> %d %s", body, w.Code, w.Body.String())
		}
		if out["Queue"] != "tasks:stream" {
			t.Errorf("the run's queue is the stream, got %v", out["Queue"])
		}
	}
}

func TestPostTasks_IdentityIsServerOwned(t *testing.T) {
	w, out := postTask(t, `{"TaskName":"n","TaskType":"Dummy","Payload":"{}","trigger_type":"SCHEDULE","job_definition_id":"sched-evil","ScheduleId":"sched-evil"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if out["trigger_type"] != "API" || out["job_definition_id"] != "adhoc:Dummy" {
		t.Fatalf("a caller cannot claim to be a schedule or pick a definition: got %v / %v", out["trigger_type"], out["job_definition_id"])
	}
}

func TestPostTasks_BadMetadataAndInconsistentLimitsAreA400WithEveryProblem(t *testing.T) {
	w, _ := postTask(t, `{"TaskName":"n","TaskType":"Dummy","Payload":"{}","metadata":{"a b":"v"},"execution_config":{"warning_after_seconds":60,"timeout_seconds":30}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Problems []string `json:"problems"`
	}
	json.Unmarshal(w.Body.Bytes(), &body)
	if len(body.Problems) != 2 {
		t.Fatalf("both problems must be reported, got %v", body.Problems)
	}
}

func TestPostTasks_MetadataAndExecutionConfigAreStoredAndReturned(t *testing.T) {
	w, out := postTask(t, `{"TaskName":"n","TaskType":"Dummy","Payload":"{}","metadata":{"customer":"c-9"},"execution_config":{"timeout_seconds":45}}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	md, _ := out["metadata"].(map[string]interface{})
	ec, _ := out["execution_config"].(map[string]interface{})
	if md["customer"] != "c-9" || ec["timeout_seconds"] != float64(45) {
		t.Fatalf("returned metadata/execution_config wrong: %v / %v", md, ec)
	}
	var stored models.Task
	database.DB.Where("job_id = ?", out["JobId"]).First(&stored)
	if stored.Metadata["customer"] != "c-9" || stored.ExecutionConfig == nil || *stored.ExecutionConfig.TimeoutSeconds != 45 {
		t.Fatalf("stored wrong: %+v / %+v", stored.Metadata, stored.ExecutionConfig)
	}
}

func TestRunsList_CarryTriggerTypeAndDefinition(t *testing.T) {
	_, out := postTask(t, `{"TaskName":"n","TaskType":"Dummy","Payload":"{}"}`)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/runs", GetTask)
	var list struct {
		Runs []struct {
			TriggerType     string `json:"trigger_type"`
			JobDefinitionId string `json:"job_definition_id"`
		} `json:"runs"`
	}
	getJSON(t, r, "/runs?run_id="+out["JobId"].(string), &list)
	if len(list.Runs) != 1 || list.Runs[0].TriggerType != "API" || list.Runs[0].JobDefinitionId != "adhoc:Dummy" {
		t.Fatalf("the run list must carry both: %+v", list)
	}
}

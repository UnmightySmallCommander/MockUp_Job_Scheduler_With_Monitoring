package handlers

import (
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/monitorrules"
)

// a var, not a const, so a test can point the reload route at a temporary file
var monitoringRulesPath = "internal/monitorrules/rules.json"

// monitoringRulesView is what both monitoring-rules routes return.
func monitoringRulesView() gin.H {
	f := monitorrules.Current()
	names := make([]string, 0, len(f.Spec.JobTypes))
	for name := range f.Spec.JobTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	effective := make([]monitorrules.Effective, 0, len(names)+1)
	effective = append(effective, monitorrules.Resolve(f, ""))
	for _, name := range names {
		effective = append(effective, monitorrules.Resolve(f, name))
	}
	return gin.H{
		"name":        f.Metadata.Name,
		"version":     f.Metadata.Version,
		"description": f.Metadata.Description,
		"enforced":    false, // monitoring only: nothing stops a running handler
		"defaults":    f.Spec.Defaults,
		"job_types":   f.Spec.JobTypes,
		// the limits that actually apply, after the job type's value has been laid over the default; the first row ("") is the default itself
		"effective": effective,
	}
}

// GetMonitoringRules (PRD s47) returns the active per-job-type monitoring settings and what applies to each job type.
func GetMonitoringRules(c *gin.Context) {
	c.JSON(http.StatusOK, monitoringRulesView())
}

// PostReloadMonitoringRules (PRD s47) re-reads the file. A file that fails validation changes nothing and the answer is a 400 listing every problem.
func PostReloadMonitoringRules(c *gin.Context) {
	if _, err := monitorrules.Activate(monitoringRulesPath); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, monitoringRulesView())
}

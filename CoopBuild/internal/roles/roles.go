// Package roles decides which parts of the system one process runs (PRD s4 principle 4.2: "workers must be independent processes").
//
// The ROLE environment setting is a comma-separated list of roles. Unset or "all" means every role in one process, which is how the
// system has always run, so nothing changes until ROLE is set. A deployment can instead run, say, one process with ROLE=api and
// another with ROLE=worker,scheduler,reclaimer,monitor.
package roles

import (
	"fmt"
	"regexp"
	"strings"
)

// Role is one independently runnable part of the system.
type Role string

const (
	API       Role = "api"       // the HTTP server and the live stream
	Worker    Role = "worker"    // consumes the task stream and executes runs
	Scheduler Role = "scheduler" // publishes due tasks and fires recurring schedules
	Reclaimer Role = "reclaimer" // takes back deliveries a dead worker was holding
	Monitor   Role = "monitor"   // the sweeps: stuck/lost runs, alerts, queue samples, retention. Run it in ONE process.
)

// All lists every role, in a fixed order.
var All = []Role{API, Worker, Scheduler, Reclaimer, Monitor}

// Set is the roles one process runs.
type Set map[Role]bool

// Parse takes the raw ROLE setting and returns the set of roles. An empty value or "all" is every role. Anything else is a
// comma-separated list of role names (case and spaces do not matter); an unknown name, a repeated name, "all" mixed with other
// names, or a list with nothing in it is an error that names the valid roles.
func Parse(raw string) (Set, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "all") {
		return Set{API: true, Worker: true, Scheduler: true, Reclaimer: true, Monitor: true}, nil
	}
	valid := map[string]Role{}
	for _, r := range All {
		valid[string(r)] = r
	}
	set := Set{}
	for _, part := range strings.Split(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		r, ok := valid[name]
		if !ok {
			return nil, fmt.Errorf("ROLE: %q is not a role (use all, or a comma-separated list of %s)", strings.TrimSpace(part), names(All))
		}
		if set[r] {
			return nil, fmt.Errorf("ROLE: %q is listed twice", name)
		}
		set[r] = true
	}
	return set, nil
}

// Has reports whether this process runs role r.
func (s Set) Has(r Role) bool { return s[r] }

// Everything reports whether this process runs every role, so no other process produces events or serves work.
func (s Set) Everything() bool {
	for _, r := range All {
		if !s[r] {
			return false
		}
	}
	return true
}

// String lists the roles in the fixed order, for the start-up line.
func (s Set) String() string {
	var out []Role
	for _, r := range All {
		if s[r] {
			out = append(out, r)
		}
	}
	return names(out)
}

func names(rs []Role) string {
	ss := make([]string, 0, len(rs))
	for _, r := range rs {
		ss = append(ss, string(r))
	}
	return strings.Join(ss, ",")
}

// Environment names for the identity each component registers under. Two processes running the same role must be given different ids:
// RFC-004 §4 says a worker id "must be unique for concurrently active processes".
const (
	EnvWorkerID    = "WORKER_ID"
	EnvSchedulerID = "SCHEDULER_ID"
	EnvReclaimerID = "RECLAIMER_ID"
	EnvHTTPAddr    = "HTTP_ADDR"

	DefaultWorkerID    = "Consumer-a"
	DefaultSchedulerID = "Schedule_Buddy"
	DefaultReclaimerID = "Consumer_Backup"
	DefaultHTTPAddr    = ":8080"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// IDFromEnv returns the id named by an environment setting, or def when it is unset. A value with other characters or more than 64
// of them is an error naming the setting: an id ends up in URLs (/workers/:id), in LIKE patterns and in the live stream's subjects.
func IDFromEnv(getenv func(string) string, name, def string) (string, error) {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return def, nil
	}
	if !idPattern.MatchString(v) {
		return "", fmt.Errorf("%s must be 1-64 characters from letters, digits, _ . : -", name)
	}
	return v, nil
}

package roles

import "testing"

func TestParse_UnsetAndAllMeanEveryRole(t *testing.T) {
	for _, raw := range []string{"", "  ", "all", "ALL", " All "} {
		s, err := Parse(raw)
		if err != nil || !s.Everything() {
			t.Fatalf("%q: got %v, %v; want every role", raw, s, err)
		}
	}
}

func TestParse_AListIsExactlyThoseRoles(t *testing.T) {
	s, err := Parse(" API , Worker ")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Has(API) || !s.Has(Worker) || s.Has(Scheduler) || s.Has(Reclaimer) || s.Has(Monitor) || s.Everything() {
		t.Fatalf("wrong set: %v", s)
	}
	if s.String() != "api,worker" {
		t.Fatalf("String() = %q", s.String())
	}
}

func TestParse_BadInputIsRefused(t *testing.T) {
	for _, raw := range []string{"web", "api,web", "api,api", "all,api", ",", "api,,worker", "worker;api"} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("%q was accepted", raw)
		}
	}
}

func TestParse_TheErrorNamesTheValidRoles(t *testing.T) {
	_, err := Parse("web")
	if err == nil {
		t.Fatal("accepted")
	}
	for _, r := range All {
		if !contains(err.Error(), string(r)) {
			t.Fatalf("error %q does not name %s", err, r)
		}
	}
}

func TestEverything_NeedsAllFive(t *testing.T) {
	s, _ := Parse("api,worker,scheduler,reclaimer")
	if s.Everything() {
		t.Fatal("four of five roles counted as everything")
	}
	s, _ = Parse("api,worker,scheduler,reclaimer,monitor")
	if !s.Everything() {
		t.Fatal("all five listed by hand did not count as everything")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestIDFromEnv(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if id, err := IDFromEnv(get(nil), EnvWorkerID, DefaultWorkerID); err != nil || id != "Consumer-a" {
		t.Fatalf("unset: %q %v", id, err)
	}
	if id, err := IDFromEnv(get(map[string]string{EnvWorkerID: " worker-2.eu:1 "}), EnvWorkerID, DefaultWorkerID); err != nil || id != "worker-2.eu:1" {
		t.Fatalf("set: %q %v", id, err)
	}
	long := ""
	for i := 0; i < 65; i++ {
		long += "a"
	}
	for _, bad := range []string{"has space", "semi;colon", "a/b", "100%", long, "naïve"} {
		if _, err := IDFromEnv(get(map[string]string{EnvWorkerID: bad}), EnvWorkerID, DefaultWorkerID); err == nil || !contains(err.Error(), EnvWorkerID) {
			t.Errorf("%q: got %v, want an error naming %s", bad, err, EnvWorkerID)
		}
	}
}

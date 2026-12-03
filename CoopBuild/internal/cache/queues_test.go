package cache

import "testing"

func TestValidQueue(t *testing.T) {
	if !ValidQueue(TaskStream) {
		t.Error("the real queue is valid")
	}
	for _, bad := range []string{"", "billing", "TASKS:STREAM", "tasks:stream "} {
		if ValidQueue(bad) {
			t.Errorf("%q must not be a valid queue (the caller leaving it empty is handled before this check)", bad)
		}
	}
}

func TestAllowedQueues_IsACopy(t *testing.T) {
	q := AllowedQueues()
	q[0] = "tampered"
	if AllowedQueues()[0] != TaskStream {
		t.Fatal("changing the returned list must not change the allowed queues")
	}
}

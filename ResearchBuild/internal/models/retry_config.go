package models

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// RetryDelay is how long a failed run waits before its retry run may start (the PRD's example uses five minutes). It is the retry run's
// run_at minus the failure time. Set once at start-up from RETRY_DELAY_SECONDS; the default is the value the code always used.
var RetryDelay = 10 * time.Second

// MaxRetryDelay bounds the setting: a typo such as 86400000 would otherwise park every retry for years without any sign why.
const MaxRetryDelay = 24 * time.Hour

// EnvRetryDelaySeconds is the setting's name.
const EnvRetryDelaySeconds = "RETRY_DELAY_SECONDS"

// ParseRetryDelay reads the setting. Unset or blank is the default. A problem names the setting and the bad text.
func ParseRetryDelay(getenv func(string) string) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(EnvRetryDelaySeconds))
	if raw == "" {
		return RetryDelay, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a whole number of seconds, 0 or more, got %q", EnvRetryDelaySeconds, raw)
	}
	d := time.Duration(n) * time.Second
	if d > MaxRetryDelay {
		return 0, fmt.Errorf("%s must be at most %d seconds (24 hours), got %d", EnvRetryDelaySeconds, int(MaxRetryDelay.Seconds()), n)
	}
	return d, nil
}

// ConfigureRetryDelay reads the setting and, if it is valid, makes it the delay. On a problem it changes nothing and returns the error.
func ConfigureRetryDelay(getenv func(string) string) error {
	d, err := ParseRetryDelay(getenv)
	if err != nil {
		return err
	}
	RetryDelay = d
	return nil
}

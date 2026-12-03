package cache

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/joho/godotenv"
	"github.com/redis/go-redis/v9"
)

var Ctx = context.Background()

var Client *redis.Client

// RFC-003 §5 Delivery Envelope: stream name is part of the delivery envelope/coordination substrate
const (
	TaskStream = "tasks:stream"
)

// Queues (PRD s10.1 / s10.5). QUEUES is a comma list of stream names; the first is the default queue.
// Unset means the single historic stream, so nothing changes for an existing deployment.
const maxQueues = 16

var queueNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.-]{0,63}$`)

var (
	queueMu sync.RWMutex
	queues  = []string{TaskStream}
)

// ParseQueues validates a QUEUES value: names match queueNameRe, are unique, at most maxQueues. Blank means the default.
func ParseQueues(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return []string{TaskStream}, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		n := strings.TrimSpace(part)
		if !queueNameRe.MatchString(n) {
			return nil, fmt.Errorf("QUEUES: invalid queue name %q", n)
		}
		if seen[n] {
			return nil, fmt.Errorf("QUEUES: duplicate queue %q", n)
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) > maxQueues {
		return nil, fmt.Errorf("QUEUES: %d queues, max %d", len(out), maxQueues)
	}
	return out, nil
}

// ConfigureQueues reads QUEUES once at start. A bad value keeps the default and returns the error so main can log it.
func ConfigureQueues(getenv func(string) string) error {
	q, err := ParseQueues(getenv("QUEUES"))
	if err != nil {
		q = []string{TaskStream}
	}
	queueMu.Lock()
	queues = q
	queueMu.Unlock()
	return err
}

// AllowedQueues is the one list of queues a job may be submitted to. It returns a copy.
func AllowedQueues() []string {
	queueMu.RLock()
	defer queueMu.RUnlock()
	return append([]string(nil), queues...)
}

// DefaultQueue is the first configured queue.
func DefaultQueue() string { return AllowedQueues()[0] }

// QueueOrDefault keeps a configured queue name and replaces anything else with the default.
func QueueOrDefault(name string) string {
	if ValidQueue(name) {
		return name
	}
	return DefaultQueue()
}

// ValidQueue reports whether name is a queue jobs can be submitted to.
func ValidQueue(name string) bool {
	for _, q := range AllowedQueues() {
		if name == q {
			return true
		}
	}
	return false
}

// isLoopbackAddr takes a host:port and returns true if it points at this machine. An empty
// address counts, because go-redis then defaults to localhost.
func isLoopbackAddr(addr string) bool {
	if strings.TrimSpace(addr) == "" {
		return true
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// redisOptionsFromEnv takes a lookup function (so it can be tested) and returns the
// connection options plus any warnings, by reading REDIS_ADDR, REDIS_USERNAME,
// REDIS_PASSWORD and REDIS_TLS.
//
// RFC-003 §14: "Redis access must be restricted." Turning AUTH on is something only the
// Redis operator can do, but the app has to be able to log in once it is on. Before this
// the client was built from the address alone, so enabling AUTH would have broken it.
func redisOptionsFromEnv(getenv func(string) string) (*redis.Options, []string) {
	opts := &redis.Options{
		Addr:     getenv("REDIS_ADDR"),
		Username: getenv("REDIS_USERNAME"),
		Password: getenv("REDIS_PASSWORD"),
	}

	if strings.EqualFold(strings.TrimSpace(getenv("REDIS_TLS")), "true") {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	var warnings []string
	if opts.Password == "" && !isLoopbackAddr(opts.Addr) {
		warnings = append(warnings, "REDIS_ADDR points at a non-loopback host but REDIS_PASSWORD is not set: anyone who can reach that address can read and write the task stream")
	}

	return opts, warnings
}

// RFC-003 §1 Summary: "Redis is a runtime delivery substrate. It is not the durable source of historical monitoring truth."
func ConnectRedis() {

	godotenv.Load()

	opts, warnings := redisOptionsFromEnv(os.Getenv)
	for _, w := range warnings {
		slog.Warn(w) // never logs the password itself
	}

	Client = redis.NewClient(opts)

	_, err := Client.Ping(Ctx).Result()

	if err != nil {
		panic(err)
	}

	fmt.Println("Connected to Redis")
}

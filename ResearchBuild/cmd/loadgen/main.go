// Command loadgen submits research tasks against a running scheduler.
//
// Everything it does is reproducible from the seed it prints and records. Rerun
// with the same -seed and the same flags and you get the same plans, in the same
// order, at the same offsets.
//
// It writes a manifest line per submitted task to -manifest, so analysis can
// align what was asked for against what the signal samples recorded. Without
// that, a run is only as good as whatever you remember typing.
//
//	go run ./cmd/loadgen -rate 12 -duration 20m -seed 1
//	go run ./cmd/loadgen -rate 30 -duration 10m -hang-rate 0.05
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// taskType must match worker.AdaptiveTimeoutsTaskType. Submitting anything else
// falls through to defaultHandler, which is a fixed six chunks of five seconds
// and will quietly flatten every duration in the run.
const taskType = "adaptive_timeouts_test"

type instruction struct {
	Name         string `json:"name"`
	ProcessTimeS int    `json:"process_time_s"`
	Hang         bool   `json:"hang,omitempty"`
}

type plan struct {
	Instructions []instruction `json:"instructions"`
}

// submission is the body POST /tasks expects. The field names are the Go field
// names of models.Task, which carries no JSON tags — "task_type" binds to
// nothing and you get defaultHandler without an error.
type submission struct {
	TaskName string `json:"TaskName"`
	TaskType string `json:"TaskType"`
	Payload  string `json:"Payload"`
}

type manifestLine struct {
	Seq           int           `json:"seq"`
	SubmittedAt   time.Time     `json:"submitted_at"`
	JobId         string        `json:"job_id"`
	HTTPStatus    int           `json:"http_status"`
	TaskName      string        `json:"task_name"`
	Instructions  []instruction `json:"instructions"`
	TotalSeconds  int           `json:"total_seconds"`
	ContainsHang  bool          `json:"contains_hang"`
	ResponseError string        `json:"response_error,omitempty"`
}

func main() {
	var (
		api      = flag.String("api", "http://localhost:8080", "scheduler base URL")
		key      = flag.String("key", "dev-local-key-changeme", "X-API-Key")
		rate     = flag.Float64("rate", 12, "submissions per minute, on average")
		dur      = flag.Duration("duration", 10*time.Minute, "how long to keep submitting")
		seed     = flag.Int64("seed", 0, "RNG seed; 0 means pick one and print it")
		hangRate = flag.Float64("hang-rate", 0, "fraction of tasks containing a step that never completes, 0..1")
		manifest = flag.String("manifest", "loadgen-manifest.jsonl", "where to record what was submitted")
		dryRun   = flag.Bool("dry-run", false, "generate and record plans without submitting them")
	)
	flag.Parse()

	if *seed == 0 {
		*seed = time.Now().UnixNano()
	}
	rng := rand.New(rand.NewSource(*seed))

	mf, err := os.Create(*manifest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot write manifest:", err)
		os.Exit(1)
	}
	defer mf.Close()
	enc := json.NewEncoder(mf)

	fmt.Printf("seed=%d rate=%.1f/min duration=%s hang-rate=%.3f manifest=%s\n",
		*seed, *rate, *dur, *hangRate, *manifest)
	fmt.Println("RECORD THE SEED. It is the only thing that makes this run repeatable.")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	client := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(*dur)
	seq := 0

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			fmt.Println("stopped early; manifest holds everything submitted so far")
			return
		default:
		}

		seq++
		p := generatePlan(rng, *hangRate)
		name := fmt.Sprintf("loadgen-%d-%d", *seed, seq)

		line := manifestLine{
			Seq:          seq,
			SubmittedAt:  time.Now().UTC(),
			TaskName:     name,
			Instructions: p.Instructions,
			TotalSeconds: totalSeconds(p),
			ContainsHang: containsHang(p),
		}

		if !*dryRun {
			jobID, status, errMsg := submit(client, *api, *key, name, p)
			line.JobId, line.HTTPStatus, line.ResponseError = jobID, status, errMsg
		}

		if err := enc.Encode(line); err != nil {
			fmt.Fprintln(os.Stderr, "manifest write failed:", err)
		}

		if seq%25 == 0 {
			fmt.Printf("submitted %d (latest %s, %ds across %d steps)\n",
				seq, line.JobId, line.TotalSeconds, len(p.Instructions))
		}

		// Exponential gaps, so arrivals are Poisson rather than a metronome. A
		// fixed interval would make queue depth a sawtooth and every worker's
		// claim timing identical, which is not what a real submission stream
		// looks like and would make the signals cleaner than they deserve.
		gap := rng.ExpFloat64() / (*rate / 60.0)
		if !sleepCtx(ctx, time.Duration(gap*float64(time.Second))) {
			return
		}
	}

	fmt.Printf("done: %d tasks submitted, seed %d, manifest %s\n", seq, *seed, *manifest)
}

// generatePlan builds one task's work.
//
// Durations are skewed deliberately: most jobs short, a few much longer. A
// uniform distribution would give every worker the same completion cadence and
// make "time since last completion" look far more informative than it is.
func generatePlan(rng *rand.Rand, hangRate float64) plan {
	total := skewedSeconds(rng)
	steps := 2 + rng.Intn(4) // 2..5

	// Split the total across the steps with uneven weights, so progress is
	// irregular. Evenly-spaced progress is a second heartbeat by another name.
	weights := make([]float64, steps)
	sum := 0.0
	for i := range weights {
		weights[i] = 0.5 + rng.Float64()
		sum += weights[i]
	}

	ins := make([]instruction, 0, steps+1)
	assigned := 0
	for i := 0; i < steps; i++ {
		s := int(math.Round(float64(total) * weights[i] / sum))
		if i == steps-1 {
			s = total - assigned // absorb rounding so the total is exact
		}
		if s < 0 {
			s = 0
		}
		assigned += s
		ins = append(ins, instruction{
			Name:         fmt.Sprintf("step %d", i+1),
			ProcessTimeS: s,
		})
	}

	// A hanging step goes LAST, so the task emits real progress first and then
	// stops. A hang in first position is indistinguishable from a worker that
	// never started.
	if hangRate > 0 && rng.Float64() < hangRate {
		ins = append(ins, instruction{Name: "stall", ProcessTimeS: 0, Hang: true})
	}

	return plan{Instructions: ins}
}

// skewedSeconds draws a job duration: mostly short, occasionally very long.
func skewedSeconds(rng *rand.Rand) int {
	switch r := rng.Float64(); {
	case r < 0.80:
		return 5 + rng.Intn(16) // 5..20s
	case r < 0.95:
		return 20 + rng.Intn(41) // 20..60s
	default:
		return 60 + rng.Intn(121) // 60..180s
	}
}

func totalSeconds(p plan) int {
	t := 0
	for _, i := range p.Instructions {
		if !i.Hang {
			t += i.ProcessTimeS
		}
	}
	return t
}

func containsHang(p plan) bool {
	for _, i := range p.Instructions {
		if i.Hang {
			return true
		}
	}
	return false
}

// submit posts one task and returns the job id the scheduler assigned.
func submit(client *http.Client, api, key, name string, p plan) (string, int, string) {
	payload, err := json.Marshal(p)
	if err != nil {
		return "", 0, "marshal plan: " + err.Error()
	}

	body, err := json.Marshal(submission{
		TaskName: name,
		TaskType: taskType,
		Payload:  string(payload), // Payload is a STRING field: escaped JSON, not a nested object
	})
	if err != nil {
		return "", 0, "marshal submission: " + err.Error()
	}

	req, err := http.NewRequest("POST", api+"/tasks", bytes.NewReader(body))
	if err != nil {
		return "", 0, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", key)

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err.Error()
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	// models.Task carries no JSON tags, so the id comes back as "JobId".
	var reply struct {
		JobId string `json:"JobId"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &reply)

	msg := reply.Error
	if resp.StatusCode >= 300 && msg == "" {
		msg = string(raw)
	}
	return reply.JobId, resp.StatusCode, msg
}

// sleepCtx waits, or returns false if the context was cancelled first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

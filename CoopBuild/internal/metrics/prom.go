// Package metrics renders the Prometheus text exposition format (PRD s48). It only formats; deciding WHAT to measure is the gatherer's job
// (internal/handlers/prometheus_handler.go). Keeping the two apart means the formatting rules (escaping, ordering) are tested without a database.
package metrics

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// Sample is one value with its labels. Labels must be bounded sets (a queue, a worker id, a status), never a run id: every distinct label
// combination becomes a time series in whatever scrapes this.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// Family is one metric name with its samples. Type is "counter" or "gauge".
type Family struct {
	Name    string
	Help    string
	Type    string
	Samples []Sample
}

// EscapeLabelValue escapes a label value as the exposition format requires: backslash, double quote and newline.
func EscapeLabelValue(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return strings.ReplaceAll(v, "\n", `\n`)
}

func formatValue(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func labelString(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+`="`+EscapeLabelValue(labels[k])+`"`)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// Render writes the families as exposition text. Families with no samples are left out (a gauge with nothing to say is omitted rather than
// reported as 0, which would be a lie). Families are in the order given; samples are sorted by their label text so the output is stable.
func Render(families []Family) string {
	var b strings.Builder
	for _, f := range families {
		if len(f.Samples) == 0 {
			continue
		}
		type line struct{ labels, text string }
		lines := make([]line, 0, len(f.Samples))
		for _, s := range f.Samples {
			l := labelString(s.Labels)
			lines = append(lines, line{l, f.Name + l + " " + formatValue(s.Value)})
		}
		sort.SliceStable(lines, func(i, j int) bool { return lines[i].labels < lines[j].labels })
		b.WriteString("# HELP " + f.Name + " " + strings.ReplaceAll(strings.ReplaceAll(f.Help, `\`, `\\`), "\n", `\n`) + "\n")
		b.WriteString("# TYPE " + f.Name + " " + f.Type + "\n")
		for _, l := range lines {
			b.WriteString(l.text + "\n")
		}
	}
	return b.String()
}

// Quantile is the nearest-rank quantile (q in 0..1) of vals; ok is false for no samples.
func Quantile(vals []float64, q float64) (float64, bool) {
	if len(vals) == 0 {
		return 0, false
	}
	s := append([]float64(nil), vals...)
	sort.Float64s(s)
	rank := int(math.Ceil(q*float64(len(s)))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(s) {
		rank = len(s) - 1
	}
	return s[rank], true
}

package metrics

import (
	"strings"
	"testing"
)

func TestRender_EscapesSortsAndOmitsEmptyFamilies(t *testing.T) {
	out := Render([]Family{
		{Name: "empty_total", Help: "x", Type: "counter"},
		{Name: "g", Help: "line1\nline2", Type: "gauge", Samples: []Sample{
			{Labels: map[string]string{"b": "2", "a": `q"u\o` + "\n"}, Value: 1.5},
			{Labels: map[string]string{"a": "0"}, Value: 3},
			{Value: 7},
		}},
	})
	want := "# HELP g line1\\nline2\n# TYPE g gauge\n" +
		"g 7\n" +
		"g{a=\"0\"} 3\n" +
		"g{a=\"q\\\"u\\\\o\\n\",b=\"2\"} 1.5\n"
	if out != want {
		t.Fatalf("got:\n%q\nwant:\n%q", out, want)
	}
	if strings.Contains(out, "empty_total") {
		t.Fatal("a family without samples must not be rendered")
	}
}

func TestQuantile_NearestRank(t *testing.T) {
	if _, ok := Quantile(nil, 0.5); ok {
		t.Fatal("no samples must report ok=false")
	}
	v := []float64{10, 1, 5, 3, 2, 4, 6, 7, 8, 9}
	for q, want := range map[float64]float64{0.5: 5, 0.95: 10, 0.99: 10, 0: 1, 0.1: 1} {
		if got, _ := Quantile(v, q); got != want {
			t.Fatalf("q=%v got %v want %v", q, got, want)
		}
	}
	if v[0] != 10 {
		t.Fatal("Quantile must not reorder its input")
	}
}

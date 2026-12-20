package bench

import (
	"strings"
	"testing"
	"time"
)

func TestUIBenchmarkEvaluationFaults(t *testing.T) {
	env := EnvironmentInfo{Architecture: "amd64", LogicalCPUs: 4}
	includes := []string{"real yeutad", "real ui.Shell"}
	excludes := []string{"display vsync"}

	makeSamples := func(n int, d time.Duration) []time.Duration {
		out := make([]time.Duration, n)
		for i := range out {
			out[i] = d
		}
		return out
	}

	t.Run("passes when target, count, and state hold", func(t *testing.T) {
		report, err := EvaluateUIBenchmark("SC-015", env, 200*time.Millisecond, includes, excludes, map[string]SeriesSpec{
			"select_all": {Samples: makeSamples(20, 45*time.Millisecond), MinSamples: 20, StateOK: true},
		})
		if err != nil || !report.Pass {
			t.Fatalf("expected pass, got err=%v report=%+v", err, report)
		}
		path, body, writeErr := WriteUIBenchmarkReport(t.TempDir(), report)
		if writeErr != nil || path == "" || !strings.Contains(body, `"includes"`) || !strings.Contains(body, `"excludes"`) {
			t.Fatalf("unexpected report write: path=%q err=%v body=%s", path, writeErr, body)
		}
	})

	t.Run("fails when target is missed", func(t *testing.T) {
		samples := makeSamples(18, 50*time.Millisecond)
		samples = append(samples, 250*time.Millisecond, 260*time.Millisecond)
		report, err := EvaluateUIBenchmark("SC-015", env, 200*time.Millisecond, includes, excludes, map[string]SeriesSpec{
			"select_all": {Samples: samples, MinSamples: 20, StateOK: true},
		})
		if err == nil || report.Pass || !strings.Contains(err.Error(), "exceeded target") {
			t.Fatalf("expected target failure, got err=%v report=%+v", err, report)
		}
	})

	t.Run("fails when samples are too few", func(t *testing.T) {
		report, err := EvaluateUIBenchmark("SC-005", env, time.Second, includes, excludes, map[string]SeriesSpec{
			"cross_client": {Samples: makeSamples(99, 10*time.Millisecond), MinSamples: 100, StateOK: true},
		})
		if err == nil || report.Pass || !strings.Contains(err.Error(), "too few samples") {
			t.Fatalf("expected sample-count failure, got err=%v report=%+v", err, report)
		}
	})

	t.Run("fails when shown state is wrong", func(t *testing.T) {
		report, err := EvaluateUIBenchmark("SC-013-UI", env, 2*time.Second, includes, excludes, map[string]SeriesSpec{
			"rating": {Samples: makeSamples(20, 100*time.Millisecond), MinSamples: 20, StateOK: false, StateError: "cell showed 2 ★ instead of 4 ★"},
		})
		if err == nil || report.Pass || !strings.Contains(err.Error(), "shown state mismatch") {
			t.Fatalf("expected shown-state failure, got err=%v report=%+v", err, report)
		}
	})
}

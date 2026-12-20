package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"
)

// SeriesSpec defines one measured series in a UI benchmark.
type SeriesSpec struct {
	Samples    []time.Duration
	MinSamples int
	StateOK    bool
	StateError string
}

// SeriesResult holds the computed percentiles and pass/fail verdict for a series.
type SeriesResult struct {
	Count         int     `json:"count"`
	MinSamples    int     `json:"min_samples"`
	P50MS         float64 `json:"p50_ms"`
	P95MS         float64 `json:"p95_ms"`
	P99MS         float64 `json:"p99_ms"`
	MaxMS         float64 `json:"max_ms"`
	StateOK       bool    `json:"state_ok"`
	Pass          bool    `json:"pass"`
	FailureReason string  `json:"failure_reason,omitempty"`
}

// UIBenchmarkReport is written as JSON for SC-005, SC-013 (UI), and SC-015.
type UIBenchmarkReport struct {
	Criterion        string                  `json:"criterion"`
	Environment      EnvironmentInfo         `json:"environment"`
	Load1MinuteAfter string                  `json:"load_1_minute_after"`
	TargetMS         float64                 `json:"target_ms"`
	Includes         []string                `json:"includes"`
	Excludes         []string                `json:"excludes"`
	Series           map[string]SeriesResult `json:"series"`
	Pass             bool                    `json:"pass"`
}

// EvaluateUIBenchmark validates sample counts, visible-state assertions, and
// p95 latency against target for every series.
func EvaluateUIBenchmark(criterion string, env EnvironmentInfo, target time.Duration, includes, excludes []string, series map[string]SeriesSpec) (UIBenchmarkReport, error) {
	report := UIBenchmarkReport{
		Criterion:        criterion,
		Environment:      env,
		Load1MinuteAfter: load(),
		TargetMS:         float64(target) / float64(time.Millisecond),
		Includes:         includes,
		Excludes:         excludes,
		Series:           make(map[string]SeriesResult, len(series)),
		Pass:             len(series) > 0,
	}
	if len(series) == 0 {
		return report, fmt.Errorf("%s: no benchmark series recorded", criterion)
	}
	var firstErr error
	for name, spec := range series {
		res := SeriesResult{
			Count:      len(spec.Samples),
			MinSamples: spec.MinSamples,
			StateOK:    spec.StateOK,
		}
		if len(spec.Samples) > 0 {
			ordered := slices.Clone(spec.Samples)
			slices.Sort(ordered)
			at := func(p int) float64 {
				idx := (p*len(ordered)+99)/100 - 1
				return float64(ordered[idx]) / float64(time.Millisecond)
			}
			res.P50MS = at(50)
			res.P95MS = at(95)
			res.P99MS = at(99)
			res.MaxMS = float64(ordered[len(ordered)-1]) / float64(time.Millisecond)
		}
		switch {
		case !spec.StateOK:
			res.FailureReason = fmt.Sprintf("shown state mismatch: %s", spec.StateError)
		case len(spec.Samples) < spec.MinSamples:
			res.FailureReason = fmt.Sprintf("too few samples: got %d, need at least %d", len(spec.Samples), spec.MinSamples)
		case time.Duration(res.P95MS*float64(time.Millisecond)) > target:
			res.FailureReason = fmt.Sprintf("p95 %.2f ms exceeded target %.2f ms", res.P95MS, report.TargetMS)
		default:
			res.Pass = true
		}
		report.Series[name] = res
		if !res.Pass {
			report.Pass = false
			if firstErr == nil {
				firstErr = fmt.Errorf("%s [%s]: %s", criterion, name, res.FailureReason)
			}
		}
	}
	return report, firstErr
}

// WriteUIBenchmarkReport writes the JSON report into dir and returns its path and JSON text.
func WriteUIBenchmarkReport(dir string, report UIBenchmarkReport) (string, string, error) {
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	file, err := os.CreateTemp(dir, report.Criterion+"-*.json")
	if err != nil {
		return "", "", err
	}
	_, writeErr := file.Write(append(raw, '\n'))
	closeErr := file.Close()
	if writeErr != nil {
		return "", "", writeErr
	}
	if closeErr != nil {
		return "", "", closeErr
	}
	return file.Name(), string(raw), nil
}

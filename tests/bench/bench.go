// Package bench records development benchmark measurements outside the checkout.
package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

type EnvironmentInfo struct {
	Architecture      string `json:"architecture"`
	LogicalCPUs       int    `json:"logical_cpus"`
	MemoryGiB         uint64 `json:"memory_gib_rounded"`
	Storage           string `json:"storage"`
	Filesystem        string `json:"filesystem"`
	Go                string `json:"go"`
	PostgreSQL        string `json:"postgresql"`
	Kernel            string `json:"kernel"`
	Revision          string `json:"revision"`
	Load1MinuteBefore string `json:"load_1_minute_before"`
}

func Environment(scratch string) EnvironmentInfo {
	command := func(name string, args ...string) string {
		data, err := exec.Command(name, args...).Output()
		if err != nil {
			return "unknown"
		}
		return strings.TrimSpace(string(data))
	}
	var info syscall.Sysinfo_t
	var memBytes uint64
	if syscall.Sysinfo(&info) == nil {
		memBytes = info.Totalram * uint64(info.Unit)
	}
	storage := "unknown"
	device := command("findmnt", "-n", "-o", "SOURCE", "--target", scratch)
	if strings.HasPrefix(device, "/dev/") {
		device, _, _ = strings.Cut(device, "[")
		switch command("lsblk", "-nd", "-o", "ROTA", device) {
		case "0":
			storage = "solid state"
		case "1":
			storage = "rotational"
		}
	}
	return EnvironmentInfo{Architecture: runtime.GOARCH, LogicalCPUs: runtime.NumCPU(), MemoryGiB: (memBytes + 1<<29) >> 30, Storage: storage,
		Filesystem: command("stat", "-f", "-c", "%T", scratch), Go: runtime.Version(), PostgreSQL: command("postgres", "--version"),
		Kernel: command("uname", "-r"), Revision: command("git", "rev-parse", "HEAD"), Load1MinuteBefore: load()}
}

func load() string {
	var info syscall.Sysinfo_t
	if syscall.Sysinfo(&info) != nil {
		return "unknown"
	}
	return fmt.Sprintf("%.2f", float64(info.Loads[0])/(1<<16))
}

type measurement struct {
	Criterion        string          `json:"criterion"`
	Environment      EnvironmentInfo `json:"environment"`
	Load1MinuteAfter string          `json:"load_1_minute_after"`
	Expected         int             `json:"expected_photos"`
	Visible          int             `json:"visible_photos"`
	TargetMS         int64           `json:"target_ms"`
	CopyMS           int64           `json:"copy_ms"`
	P50MS            *int64          `json:"p50_ms"`
	P95MS            *int64          `json:"p95_ms"`
	P99MS            *int64          `json:"p99_ms"`
	P100MS           *int64          `json:"p100_ms"`
	Pass             bool            `json:"pass"`
}

// Record reports first-observed browse times from the start of the batch. A
// percentile is unknown if that fraction of the batch was never observed.
func Record(dir, criterion string, env EnvironmentInfo, visible []time.Duration, expected int, target, copyTime time.Duration) (string, error) {
	percentile := func(p int) *int64 {
		rank := (p*expected + 99) / 100
		if rank < 1 || len(visible) < rank {
			return nil
		}
		ms := visible[rank-1].Milliseconds()
		return &ms
	}
	result := measurement{Criterion: criterion, Environment: env, Load1MinuteAfter: load(), Expected: expected, Visible: len(visible), TargetMS: target.Milliseconds(), CopyMS: copyTime.Milliseconds(),
		P50MS: percentile(50), P95MS: percentile(95), P99MS: percentile(99), P100MS: percentile(100), Pass: expected > 0 && len(visible) == expected && visible[expected-1] <= target}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, "sc001-*.json")
	if err != nil {
		return "", err
	}
	_, err = file.Write(append(raw, '\n'))
	closeErr := file.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	return fmt.Sprintf("%s\n%s", file.Name(), raw), nil
}

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type resourceSnapshot struct {
	TreeRSSBytes    int64
	TreeProcCount   int
	RunDiskBytes    int64
	RunLogicalBytes int64
}

type resourceMonitor struct {
	rootPID int
	mu      sync.Mutex
	dirs    []string

	peakRSSBytes     int64
	peakProcCount    int
	peakDiskBytes    int64
	peakLogicalBytes int64
	samples          int

	stopCh chan struct{}
	doneCh chan struct{}
}

func startResourceMonitor(runDir string) *resourceMonitor {
	m := &resourceMonitor{
		rootPID: os.Getpid(),
		dirs:    []string{runDir},
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	m.sampleOnce()
	go m.loop()
	return m
}

func (m *resourceMonitor) addDir(dir string) {
	if dir == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.dirs {
		if existing == dir {
			return
		}
	}
	m.dirs = append(m.dirs, dir)
}

func (m *resourceMonitor) loop() {
	defer close(m.doneCh)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.sampleOnce()
		}
	}
}

func (m *resourceMonitor) sampleOnce() {
	m.mu.Lock()
	dirs := make([]string, len(m.dirs))
	copy(dirs, m.dirs)
	m.mu.Unlock()

	rss, procs := sampleProcessTreeRSS(m.rootPID)
	disk, logical := sampleDirDiskUsage(dirs...)

	m.mu.Lock()
	m.samples++
	if rss > m.peakRSSBytes {
		m.peakRSSBytes = rss
	}
	if procs > m.peakProcCount {
		m.peakProcCount = procs
	}
	if disk > m.peakDiskBytes {
		m.peakDiskBytes = disk
	}
	if logical > m.peakLogicalBytes {
		m.peakLogicalBytes = logical
	}
	m.mu.Unlock()
}

func (m *resourceMonitor) stopAndReport(t *testing.T) resourceSnapshot {
	if m == nil {
		return resourceSnapshot{}
	}
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	<-m.doneCh
	m.sampleOnce()

	m.mu.Lock()
	snap := resourceSnapshot{
		TreeRSSBytes:    m.peakRSSBytes,
		TreeProcCount:   m.peakProcCount,
		RunDiskBytes:    m.peakDiskBytes,
		RunLogicalBytes: m.peakLogicalBytes,
	}
	samples := m.samples
	m.mu.Unlock()

	t.Logf("[E2E RESOURCES] peak_tree_rss_mib=%.1f peak_tree_procs=%d peak_run_disk_mib=%.1f peak_run_logical_mib=%.1f samples=%d",
		float64(snap.TreeRSSBytes)/(1024*1024),
		snap.TreeProcCount,
		float64(snap.RunDiskBytes)/(1024*1024),
		float64(snap.RunLogicalBytes)/(1024*1024),
		samples,
	)
	return snap
}

func sampleProcessTreeRSS(rootPID int) (totalRSSBytes int64, procCount int) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,rss=").Output()
	if err != nil {
		return 0, 0
	}
	children := make(map[int][]int)
	rssByPID := make(map[int]int64)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		rssKB, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || pid <= 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
		rssByPID[pid] = rssKB * 1024
	}

	seen := map[int]bool{rootPID: true}
	queue := []int{rootPID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if rss, ok := rssByPID[cur]; ok {
			totalRSSBytes += rss
			procCount++
		}
		for _, child := range children[cur] {
			if !seen[child] {
				seen[child] = true
				queue = append(queue, child)
			}
		}
	}
	return totalRSSBytes, procCount
}

func sampleDirDiskUsage(dirs ...string) (allocatedBytes, logicalBytes int64) {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if !info.IsDir() {
				logicalBytes += info.Size()
			}
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Blocks > 0 {
				allocatedBytes += st.Blocks * 512
			}
			return nil
		})
	}
	return allocatedBytes, logicalBytes
}

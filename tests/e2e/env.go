//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/tests/testdb"
)

type e2eConfig struct {
	smallScale     bool
	onlyStep       string
	continueOnFail bool
	ingestCount    int
	batchCount     int
	dropFileCount  int
	dropFileBytes  int64
	wasmLimitMiB   int64
	heapLimitMiB   int64
	growthCapMiB   int64
}

func loadE2EConfig(t *testing.T) e2eConfig {
	t.Helper()
	small := os.Getenv("YEUTA_E2E_SMALL_SCALE") == "1"
	onlyStep := strings.TrimSpace(os.Getenv("YEUTA_E2E_STEP"))
	continueOnFail := os.Getenv("YEUTA_E2E_CONTINUE_ON_FAIL") == "1"
	cfg := e2eConfig{
		smallScale:     small,
		onlyStep:       onlyStep,
		continueOnFail: continueOnFail,
		ingestCount:    1000,
		batchCount:     500,
		dropFileCount:  5,
		// 5 * 1.05 GiB = 5.25 GiB (>= 5 GB) in realistic large RAW-sized files.
		dropFileBytes: 1_050_000_000,
		// Justified tight bounds: streaming File upload never buffers the file in
		// JS or wasm memory; baseline wasm is ~18-32 MiB and JS heap ~4-20 MiB,
		// so peak <= 128 MiB (>40x smaller than 5.25 GB) and late-vs-early growth
		// <= 64 MiB proves memory does not scale with bytes transferred.
		wasmLimitMiB: 128,
		heapLimitMiB: 128,
		growthCapMiB: 64,
	}
	if small {
		cfg.ingestCount = 20
		cfg.batchCount = 12
		cfg.dropFileCount = 4
		// 4 * 50 MiB = 200 MiB small-scale streaming proof.
		cfg.dropFileBytes = 50 << 20
	}
	if cfg.isDiagnostic() {
		t.Logf("[E2E DIAGNOSTIC MODE] small_scale=%v only_step=%q continue_on_fail=%v — THIS RUN CANNOT COUNT AS THE FULL JOURNEY",
			cfg.smallScale, cfg.onlyStep, cfg.continueOnFail)
	}
	return cfg
}

func (c e2eConfig) isDiagnostic() bool {
	return c.smallScale || c.onlyStep != "" || c.continueOnFail
}

func (c e2eConfig) runStep(name string) bool {
	return c.onlyStep == "" || c.onlyStep == name
}

type e2eStack struct {
	rootT       *testing.T
	t           *testing.T
	ctx         context.Context
	cancel      context.CancelFunc
	cfg         e2eConfig
	run         string
	root        *os.Root
	artifactDir string
	resources   *resourceMonitor

	serverBin  string
	desktopBin string

	dsn           string
	address       string
	origin        string
	photosDir     string
	equipmentDir  string
	cacheDir      string
	dataDir       string
	desktopConfig string
	configPath    string
	serverLogPath string

	serverMu  sync.Mutex
	serverCmd *exec.Cmd
	serverLog *os.File

	xvfb    *xvfbDisplay
	desktop *desktopClient
	chrome  *webDriver
	firefox *webDriver

	apiClient *client.Client
}

func startE2EStack(t *testing.T, cfg e2eConfig) *e2eStack {
	t.Helper()
	scratch := os.Getenv("YEUTA_SCRATCH")
	serverBin := os.Getenv("YEUTA_E2E_SERVER")
	desktopBin := os.Getenv("YEUTA_E2E_DESKTOP")
	artifactDir := os.Getenv("YEUTA_E2E_ARTIFACT_DIR")
	if !filepath.IsAbs(scratch) || !filepath.IsAbs(serverBin) || !filepath.IsAbs(desktopBin) {
		t.Fatal("run via `nix develop -c just e2e` (YEUTA_SCRATCH, YEUTA_E2E_SERVER, YEUTA_E2E_DESKTOP must be absolute paths)")
	}
	if artifactDir == "" {
		artifactDir = filepath.Join(scratch, "e2e-artifacts")
	}

	ctx, cancel := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	t.Cleanup(cancel)

	run := t.TempDir()
	root, err := os.OpenRoot(run)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	mkdir := func(rel string) string {
		p := filepath.Join(run, rel)
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}

	dsn := testdb.Open(t)
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := probe.Addr().String()
	_ = probe.Close()

	s := &e2eStack{
		rootT:         t,
		t:             t,
		ctx:           ctx,
		cancel:        cancel,
		cfg:           cfg,
		run:           run,
		root:          root,
		artifactDir:   artifactDir,
		resources:     startResourceMonitor(run),
		serverBin:     serverBin,
		desktopBin:    desktopBin,
		dsn:           dsn,
		address:       address,
		origin:        "http://" + address,
		photosDir:     mkdir("photos"),
		equipmentDir:  mkdir("equipment"),
		cacheDir:      mkdir("cache"),
		dataDir:       mkdir("data"),
		desktopConfig: mkdir("desktop-config"),
		configPath:    filepath.Join(run, "server.toml"),
		serverLogPath: filepath.Join(run, "yeutad.log"),
	}
	t.Cleanup(func() {
		s.resources.stopAndReport(t)
		if cfg.isDiagnostic() {
			t.Logf("[E2E DIAGNOSTIC MODE] small_scale=%v only_step=%q continue_on_fail=%v — THIS RUN CANNOT COUNT AS THE FULL JOURNEY",
				cfg.smallScale, cfg.onlyStep, cfg.continueOnFail)
		}
	})
	_ = mkdir(filepath.Join("equipment", "cameras"))
	_ = mkdir(filepath.Join("equipment", "lenses"))
	_ = mkdir("drop-staging")
	_ = mkdir("xdg-runtime")

	dsnFile := filepath.Join(run, "db.url")
	if err := os.WriteFile(dsnFile, []byte(dsn), 0600); err != nil {
		t.Fatal(err)
	}
	conf := fmt.Sprintf(`listen = %q
allowed_hosts = [%q]
allowed_origins = [%q]
database_url_file = %q
equipment_dir = %q
cache_dir = %q
data_dir = %q

[[roots]]
name = "library"
path = %q
upload_target = true
`, s.address, s.address, s.origin, dsnFile, s.equipmentDir, s.cacheDir, s.dataDir, s.photosDir)
	if err := os.WriteFile(s.configPath, []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}

	s.startServer()
	t.Cleanup(s.stopServer)

	apiClient, err := client.New(s.origin, "E2E Verifier API", "desktop", nil)
	if err != nil {
		t.Fatal(err)
	}
	s.apiClient = apiClient

	s.xvfb = startXvfb(t, s.root)
	return s
}

func (s *e2eStack) startServer() {
	s.t.Helper()
	s.serverMu.Lock()
	defer s.serverMu.Unlock()

	logFile, err := s.root.OpenFile("yeutad.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(s.serverBin, "-config", s.configPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		s.t.Fatalf("start yeutad: %v", err)
	}
	s.serverCmd = cmd
	s.serverLog = logFile

	hc := &http.Client{Timeout: 2 * time.Second}
	defer hc.CloseIdleConnections()
	s.waitUntil("yeutad ready", 20*time.Second, func() (bool, error) {
		resp, err := hc.Get(s.origin + "/api/v1/tags")
		if err != nil {
			return false, nil
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK, nil
	})
}

func (s *e2eStack) stopServer() {
	s.serverMu.Lock()
	cmd := s.serverCmd
	logFile := s.serverLog
	s.serverCmd = nil
	s.serverLog = nil
	s.serverMu.Unlock()

	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
	}
	if logFile != nil {
		_ = logFile.Close()
	}
}

func (s *e2eStack) logStep(step, expected, actual string) {
	s.t.Helper()
	s.t.Logf("[E2E %s] expected=%s | actual=%s", step, expected, actual)
}

func (s *e2eStack) failStep(step, expected, actual string) {
	s.t.Helper()
	s.saveFailureArtifacts(step, fmt.Sprintf("expected: %s\nactual: %s\n", expected, actual))
	s.t.Fatalf("[E2E %s FAILED] expected=%s | actual=%s", step, expected, actual)
}

func (s *e2eStack) saveFailureArtifacts(step, detail string) {
	dir := filepath.Join(s.artifactDir, fmt.Sprintf("fail-%s-%d", sanitizeName(step), time.Now().Unix()))
	if err := os.MkdirAll(dir, 0700); err != nil {
		s.t.Logf("artifact mkdir failed: %v", err)
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "step.txt"), []byte(fmt.Sprintf("step: %s\n%s", step, detail)), 0600)
	if data, err := s.root.ReadFile("yeutad.log"); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "yeutad.log"), data, 0600)
	}
	if s.xvfb != nil {
		s.xvfb.screenshot(filepath.Join(dir, "desktop.png"))
	}
	if s.chrome != nil {
		_ = s.chrome.saveScreenshot(filepath.Join(dir, "chromium.png"))
	}
	if s.firefox != nil {
		_ = s.firefox.saveScreenshot(filepath.Join(dir, "firefox.png"))
	}
	s.t.Logf("failure artifacts saved to %s", dir)
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func (s *e2eStack) waitUntil(desc string, timeout time.Duration, fn func() (bool, error)) {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		if s.ctx.Err() != nil {
			s.failStep(desc, "completed before cancellation", s.ctx.Err().Error())
		}
		ok, err := fn()
		if ok {
			return
		}
		if err != nil {
			lastErr = err
		}
		if time.Now().After(deadline) {
			actual := fmt.Sprintf("timed out after %s", timeout)
			if lastErr != nil {
				actual += fmt.Sprintf(" (last error: %v)", lastErr)
			}
			s.failStep(desc, "condition satisfied before deadline", actual)
		}
		select {
		case <-s.ctx.Done():
			s.failStep(desc, "completed before cancellation", s.ctx.Err().Error())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *e2eStack) searchPhotoIDs(filter api.Filter) ([]int64, error) {
	var ids []int64
	err := s.apiClient.SearchPhotos(s.ctx, api.SearchPhotosRequest{Filter: filter}, func(part api.PhotoSearchPart) error {
		ids = append(ids, part.PhotoIDs...)
		return nil
	})
	return ids, err
}

func (s *e2eStack) sha256Rel(relPath string) (string, error) {
	f, err := s.root.Open(relPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *e2eStack) checksumTree(relDir string) (map[string]string, error) {
	out := make(map[string]string)
	base := filepath.Join(s.run, relDir)
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(s.run, path)
		if err != nil {
			return err
		}
		sum, err := s.sha256Rel(rel)
		if err != nil {
			return err
		}
		out[rel] = sum
		return nil
	})
	return out, err
}

func (s *e2eStack) rawHTTP(method, path string, headers map[string]string, body []byte) (int, []byte, error) {
	hc := &http.Client{Timeout: 5 * time.Second}
	defer hc.CloseIdleConnections()
	var r io.Reader
	if len(body) > 0 {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(s.ctx, method, s.origin+path, r)
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		if strings.EqualFold(k, "Host") {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

func (s *e2eStack) runScenario(name string, fn func()) {
	if !s.cfg.runStep(name) {
		return
	}
	ok := s.rootT.Run(name, func(subT *testing.T) {
		prev := s.t
		s.t = subT
		defer func() { s.t = prev }()
		fn()
	})
	if !ok && !s.cfg.continueOnFail {
		s.rootT.FailNow()
	}
}

func (s *e2eStack) assertExactIDSet(step string, wantIDs, gotIDs []int64) {
	s.t.Helper()
	want := slices.Clone(wantIDs)
	got := slices.Clone(gotIDs)
	slices.Sort(want)
	slices.Sort(got)
	if slices.Equal(want, got) {
		return
	}
	wantSet := make(map[int64]bool, len(want))
	for _, id := range want {
		wantSet[id] = true
	}
	gotSet := make(map[int64]bool, len(got))
	for _, id := range got {
		gotSet[id] = true
	}
	var missing, extra []int64
	for _, id := range want {
		if !gotSet[id] {
			missing = append(missing, id)
		}
	}
	for _, id := range got {
		if !wantSet[id] {
			extra = append(extra, id)
		}
	}
	s.failStep(step,
		fmt.Sprintf("exact photo ID set (count=%d)", len(want)),
		fmt.Sprintf("got count=%d missing=%v extra=%v", len(got), missing[:min(10, len(missing))], extra[:min(10, len(extra))]))
}

func (s *e2eStack) fetchAllSummaries(step string, ids []int64) map[int64]api.PhotoSummary {
	s.t.Helper()
	out := make(map[int64]api.PhotoSummary, len(ids))
	for chunk := range slices.Chunk(ids, api.MaxPhotoSummaries) {
		res, err := s.apiClient.GetPhotoSummaries(s.ctx, api.GetPhotoSummariesRequest{PhotoIDs: chunk})
		if err != nil {
			s.failStep(step, "fetch photo summaries", err.Error())
		}
		for _, p := range res.Photos {
			out[p.PhotoID] = p
		}
	}
	gotIDs := make([]int64, 0, len(out))
	for id := range out {
		gotIDs = append(gotIDs, id)
	}
	s.assertExactIDSet(step+"_summary_ids", ids, gotIDs)
	return out
}

// assertLibraryPaths verifies that the set of files on disk under photos/
// matches expectedChecksums' keys exactly (no missing files, no unexpected
// files, not even a visible extra .arw).
func (s *e2eStack) assertLibraryPaths(step string, expectedChecksums map[string]string) {
	s.t.Helper()
	actual := make(map[string]bool)
	err := filepath.WalkDir(s.photosDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(s.run, path)
		if err != nil {
			return err
		}
		actual[rel] = true
		return nil
	})
	if err != nil {
		s.failStep(step, "walk photos/ directory", err.Error())
	}
	var missing, unexpected []string
	for _, rel := range sortedKeys(expectedChecksums) {
		if !actual[rel] {
			missing = append(missing, rel)
		}
	}
	for _, rel := range sortedKeys(actual) {
		if _, ok := expectedChecksums[rel]; !ok {
			unexpected = append(unexpected, rel)
		}
	}
	if len(missing) > 0 || len(unexpected) > 0 {
		s.failStep(step, "exact file inventory under photos/", fmt.Sprintf("missing=%v unexpected=%v", missing, unexpected))
	}
}

// assertLibraryInventory reconciles every file under photos/ against
// expectedChecksums: every expected file must exist with matching SHA-256, and
// zero unexpected files (not even a visible extra .arw) may exist.
func (s *e2eStack) assertLibraryInventory(step string, expectedChecksums map[string]string) {
	s.t.Helper()
	actual, err := s.checksumTree("photos")
	if err != nil {
		s.failStep(step, "walk photos/ directory", err.Error())
	}
	for _, rel := range sortedKeys(expectedChecksums) {
		want := expectedChecksums[rel]
		got, ok := actual[rel]
		if !ok {
			s.failStep(step, fmt.Sprintf("%s present with sha256=%s", rel, want), "file missing under photos/")
		}
		if got != want {
			s.failStep(step, fmt.Sprintf("%s sha256=%s", rel, want), fmt.Sprintf("got %s", got))
		}
	}
	var unexpected []string
	for _, rel := range sortedKeys(actual) {
		if _, ok := expectedChecksums[rel]; !ok {
			unexpected = append(unexpected, rel)
		}
	}
	if len(unexpected) > 0 {
		s.failStep(step, "zero unexpected files under photos/", fmt.Sprintf("unexpected files: %v", unexpected))
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

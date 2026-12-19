//go:build e2e

package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type webDriver struct {
	t          *testing.T
	browser    string
	baseURL    string
	sessionID  string
	cmd        *exec.Cmd
	logFile    *os.File
	http       *http.Client
	profileDir string
}

func (s *e2eStack) startBrowser(browser string) *webDriver {
	s.t.Helper()
	binPath, err := exec.LookPath(browser)
	if err != nil {
		s.t.Fatalf("browser %q not found in PATH: %v", browser, err)
	}
	driverBin := "chromedriver"
	if browser == "firefox" {
		driverBin = "geckodriver"
	}
	if _, err := exec.LookPath(driverBin); err != nil {
		s.t.Fatalf("driver %q not found in PATH: %v", driverBin, err)
	}

	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		s.t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()

	workDir := filepath.Join(s.run, browser+"-work")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		s.t.Fatal(err)
	}
	logFile, err := s.root.OpenFile(filepath.Join(browser+"-work", "driver.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		s.t.Fatal(err)
	}

	var profileDir string
	if browser == "chromium" {
		// Chromium and chromedriver create AF_UNIX sockets under TMPDIR and
		// --user-data-dir, which fail if the scratch path exceeds ~90 bytes.
		var err error
		profileDir, err = os.MkdirTemp("/tmp", "ytchr-*")
		if err != nil {
			s.t.Fatalf("create chromium profile dir: %v", err)
		}
	}

	cmd := exec.Command(driverBin, fmt.Sprintf("--port=%d", port))
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if browser == "chromium" {
		cmd.Env = append(s.xvfb.env(), "TMPDIR="+profileDir)
	} else {
		geckoTmp := filepath.Join(workDir, "tmp")
		_ = os.MkdirAll(geckoTmp, 0700)
		cmd.Env = append(s.xvfb.env(), "TMPDIR="+geckoTmp)
	}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		if profileDir != "" {
			_ = os.RemoveAll(profileDir)
		}
		s.t.Fatalf("start %s: %v", driverBin, err)
	}

	w := &webDriver{
		t:          s.rootT,
		browser:    browser,
		baseURL:    fmt.Sprintf("http://127.0.0.1:%d", port),
		cmd:        cmd,
		logFile:    logFile,
		http:       &http.Client{Timeout: 120 * time.Second},
		profileDir: profileDir,
	}
	s.resources.addDir(profileDir)
	s.rootT.Cleanup(w.close)

	s.waitUntil(driverBin+" ready", 20*time.Second, func() (bool, error) {
		var status struct {
			Value struct {
				Ready bool `json:"ready"`
			} `json:"value"`
		}
		if err := w.rawRequest(http.MethodGet, "/status", nil, &status); err != nil {
			return false, nil
		}
		return status.Value.Ready, nil
	})

	caps := map[string]any{}
	if browser == "chromium" {
		caps["browserName"] = "chrome"
		caps["goog:chromeOptions"] = map[string]any{
			"binary": binPath,
			"args": []string{
				"--headless=new",
				"--no-first-run",
				"--disable-gpu",
				"--disable-dev-shm-usage",
				"--disable-background-networking",
				"--window-size=1120,720",
				"--user-data-dir=" + filepath.Join(profileDir, "p"),
			},
		}
	} else {
		caps["browserName"] = "firefox"
		caps["moz:firefoxOptions"] = map[string]any{
			"binary": binPath,
			"args":   []string{"-headless", "--width=1120", "--height=720"},
			"prefs": map[string]any{
				"browser.aboutwelcome.enabled":                                false,
				"datareporting.policy.dataSubmissionPolicyBypassNotification": true,
			},
		}
	}

	var sess struct {
		Value struct {
			SessionID string `json:"sessionId"`
		} `json:"value"`
	}
	if err := w.rawRequest(http.MethodPost, "/session", map[string]any{
		"capabilities": map[string]any{"alwaysMatch": caps},
	}, &sess); err != nil {
		s.t.Fatalf("create %s session: %v", browser, err)
	}
	w.sessionID = sess.Value.SessionID

	if browser == "chromium" {
		// Hook WebAssembly.instantiateStreaming before page load so we can sample
		// wasm linear memory during streaming uploads.
		_ = w.request(http.MethodPost, "/goog/cdp/execute", map[string]any{
			"cmd": "Page.addScriptToEvaluateOnNewDocument",
			"params": map[string]any{
				"source": `(() => {
					const orig = WebAssembly.instantiateStreaming;
					window.__e2eMem = null;
					window.__e2eWasmSamples = [];
					window.__e2eHeapSamples = [];
					WebAssembly.instantiateStreaming = async (...args) => {
						const res = await orig(...args);
						if (res && res.instance && res.instance.exports && res.instance.exports.mem) {
							window.__e2eMem = res.instance.exports.mem;
						}
						return res;
					};
					setInterval(() => {
						if (window.__e2eMem && window.__e2eMem.buffer) {
							window.__e2eWasmSamples.push(window.__e2eMem.buffer.byteLength);
						}
						if (performance && performance.memory && performance.memory.usedJSHeapSize) {
							window.__e2eHeapSamples.push(performance.memory.usedJSHeapSize);
						}
					}, 50);
				})();`,
			},
		}, nil)
	}

	if browser == "chromium" {
		s.chrome = w
	} else {
		s.firefox = w
	}
	return w
}

func (w *webDriver) close() {
	if w.sessionID != "" {
		_ = w.rawRequest(http.MethodDelete, "/session/"+w.sessionID, nil, nil)
		w.sessionID = ""
	}
	if w.http != nil {
		w.http.CloseIdleConnections()
	}
	if w.cmd != nil && w.cmd.Process != nil {
		_ = syscall.Kill(-w.cmd.Process.Pid, syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = w.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = syscall.Kill(-w.cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
		w.cmd = nil
	}
	if w.logFile != nil {
		_ = w.logFile.Close()
		w.logFile = nil
	}
	if w.profileDir != "" {
		_ = os.RemoveAll(w.profileDir)
		w.profileDir = ""
	}
}

func (w *webDriver) rawRequest(method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, w.baseURL+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := w.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webdriver %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (w *webDriver) request(method, subPath string, body any, out any) error {
	return w.rawRequest(method, "/session/"+w.sessionID+subPath, body, out)
}

func (w *webDriver) navigate(url string) error {
	return w.request(http.MethodPost, "/url", map[string]any{"url": url}, nil)
}

func (w *webDriver) js(script string, args ...any) (any, error) {
	if args == nil {
		args = []any{}
	}
	var resp struct {
		Value any `json:"value"`
	}
	err := w.request(http.MethodPost, "/execute/sync", map[string]any{
		"script": script,
		"args":   args,
	}, &resp)
	return resp.Value, err
}

func (w *webDriver) waitCanvasReady(s *e2eStack) {
	s.t.Helper()
	s.waitUntil(w.browser+" canvas ready", 30*time.Second, func() (bool, error) {
		val, err := w.js(`const c = document.querySelector("canvas"); return !!(c && c.getBoundingClientRect().width > 100 && c.getBoundingClientRect().height > 100);`)
		if err != nil {
			return false, err
		}
		ok, _ := val.(bool)
		return ok, nil
	})
}

func (w *webDriver) clickAt(x, y int) error {
	return w.request(http.MethodPost, "/actions", map[string]any{
		"actions": []map[string]any{
			{
				"type":       "pointer",
				"id":         "mouse",
				"parameters": map[string]any{"pointerType": "mouse"},
				"actions": []map[string]any{
					{"type": "pointerMove", "duration": 10, "x": x, "y": y, "origin": "viewport"},
					{"type": "pointerDown", "button": 0},
					{"type": "pause", "duration": 20},
					{"type": "pointerUp", "button": 0},
				},
			},
		},
	}, nil)
}

func (w *webDriver) clientName() string { return w.browser }

func (w *webDriver) capturePNG() (image.Image, error) {
	var resp struct {
		Value string `json:"value"`
	}
	if err := w.request(http.MethodGet, "/screenshot", nil, &resp); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(resp.Value)
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(raw))
}

func webdriverKeyValue(key string) string {
	switch key {
	case "Tab":
		return "\uE004"
	case "Return", "Enter":
		return "\uE007"
	case "Escape":
		return "\uE00C"
	case "space":
		return " "
	case "Down":
		return "\uE015"
	case "Up":
		return "\uE013"
	case "Right":
		return "\uE014"
	case "Left":
		return "\uE012"
	case "BackSpace":
		return "\uE003"
	default:
		return key
	}
}

func (w *webDriver) pressKey(key string) error {
	val := webdriverKeyValue(key)
	return w.request(http.MethodPost, "/actions", map[string]any{
		"actions": []map[string]any{
			{
				"type": "key",
				"id":   "keyboard",
				"actions": []map[string]any{
					{"type": "keyDown", "value": val},
					{"type": "pause", "duration": 20},
					{"type": "keyUp", "value": val},
				},
			},
		},
	}, nil)
}

func (w *webDriver) typeText(text string) error {
	actions := make([]map[string]any, 0, len(text)*2)
	for _, r := range text {
		ch := string(r)
		actions = append(actions,
			map[string]any{"type": "keyDown", "value": ch},
			map[string]any{"type": "keyUp", "value": ch},
		)
	}
	return w.request(http.MethodPost, "/actions", map[string]any{
		"actions": []map[string]any{
			{
				"type":    "key",
				"id":      "keyboard",
				"actions": actions,
			},
		},
	}, nil)
}

func (w *webDriver) saveScreenshot(path string) error {
	var resp struct {
		Value string `json:"value"`
	}
	if err := w.request(http.MethodGet, "/screenshot", nil, &resp); err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(resp.Value)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0600)
}

type browserUploadReport struct {
	Replies           []int
	ArrayBufferCalls  int
	WasmSamples       []int64
	JSHeapSamples     []int64
	PeakWasmBytes     int64
	PeakJSHeapBytes   int64
	WasmSampleCount   int
	JSHeapSampleCount int
}

// dropFiles attaches real File objects via a hidden <input type="file" multiple>
// and dispatches real dragenter/dragover/drop events onto the canvas at (x, y).
func (w *webDriver) dropFiles(s *e2eStack, x, y int, paths []string, timeout time.Duration) browserUploadReport {
	s.t.Helper()
	_, err := w.js(`(() => {
		let el = document.getElementById("e2e-files");
		if (el) el.remove();
		el = document.createElement("input");
		el.type = "file";
		el.multiple = true;
		el.id = "e2e-files";
		el.style = "position:fixed;left:0;top:0;width:1px;height:1px;opacity:0.01;";
		document.body.appendChild(el);
		window.__e2eReplies = [];
		window.__e2eArrayBufferCalls = 0;
		if (window.__e2eWasmSamples) window.__e2eWasmSamples.length = 0;
		if (window.__e2eHeapSamples) window.__e2eHeapSamples.length = 0;
		if (!window.__e2ePatched) {
			window.__e2ePatched = true;
			const origAB = Blob.prototype.arrayBuffer;
			Blob.prototype.arrayBuffer = function() {
				window.__e2eArrayBufferCalls++;
				return origAB.call(this);
			};
			const origFetch = window.fetch;
			window.fetch = async (...args) => {
				const body = args[1] && args[1].body;
				const isFile = body instanceof File;
				const resp = await origFetch(...args);
				if (isFile) {
					window.__e2eReplies.push(resp.status);
				}
				return resp;
			};
		}
	})();`)
	if err != nil {
		s.failStep("web-drop-setup", "upload instrumentation installed", err.Error())
	}

	var elemResp struct {
		Value map[string]string `json:"value"`
	}
	if err := w.request(http.MethodPost, "/element", map[string]any{
		"using": "css selector",
		"value": "#e2e-files",
	}, &elemResp); err != nil {
		s.failStep("web-drop-input", "file input element located", err.Error())
	}
	var elemID string
	for _, v := range elemResp.Value {
		elemID = v
		break
	}
	if elemID == "" {
		s.failStep("web-drop-input", "non-empty element ID", "empty element ID")
	}
	if err := w.request(http.MethodPost, "/element/"+elemID+"/value", map[string]any{
		"text": strings.Join(paths, "\n"),
	}, nil); err != nil {
		s.failStep("web-drop-attach", "real browser File objects attached", err.Error())
	}

	_, err = w.js(`((x, y) => {
		const el = document.getElementById("e2e-files");
		const canvas = document.querySelector("canvas");
		const dt = new DataTransfer();
		for (const f of el.files) dt.items.add(f);
		for (const type of ["dragenter", "dragover", "drop"]) {
			canvas.dispatchEvent(new DragEvent(type, {
				bubbles: true,
				cancelable: true,
				clientX: x,
				clientY: y,
				dataTransfer: dt
			}));
		}
	})(arguments[0], arguments[1]);`, x, y)
	if err != nil {
		s.failStep("web-drop-dispatch", "dragenter/dragover/drop dispatched", err.Error())
	}

	s.waitUntil("web drop uploads complete", timeout, func() (bool, error) {
		val, err := w.js(`return (window.__e2eReplies || []).length;`)
		if err != nil {
			return false, err
		}
		n, _ := val.(float64)
		return int(n) >= len(paths), nil
	})

	val, err := w.js(`return {
		replies: window.__e2eReplies || [],
		arrayBufferCalls: window.__e2eArrayBufferCalls || 0,
		wasmSamples: window.__e2eWasmSamples || [],
		heapSamples: window.__e2eHeapSamples || []
	};`)
	if err != nil {
		s.failStep("web-drop-metrics", "read upload and memory metrics", err.Error())
	}
	m, _ := val.(map[string]any)
	var out browserUploadReport
	if rawReplies, ok := m["replies"].([]any); ok {
		for _, r := range rawReplies {
			if f, ok := r.(float64); ok {
				out.Replies = append(out.Replies, int(f))
			}
		}
	}
	if f, ok := m["arrayBufferCalls"].(float64); ok {
		out.ArrayBufferCalls = int(f)
	}
	if rawWasm, ok := m["wasmSamples"].([]any); ok {
		out.WasmSampleCount = len(rawWasm)
		out.WasmSamples = make([]int64, 0, len(rawWasm))
		for _, sample := range rawWasm {
			if f, ok := sample.(float64); ok {
				v := int64(f)
				out.WasmSamples = append(out.WasmSamples, v)
				if v > out.PeakWasmBytes {
					out.PeakWasmBytes = v
				}
			}
		}
	}
	if rawHeap, ok := m["heapSamples"].([]any); ok {
		out.JSHeapSampleCount = len(rawHeap)
		out.JSHeapSamples = make([]int64, 0, len(rawHeap))
		for _, sample := range rawHeap {
			if f, ok := sample.(float64); ok {
				v := int64(f)
				out.JSHeapSamples = append(out.JSHeapSamples, v)
				if v > out.PeakJSHeapBytes {
					out.PeakJSHeapBytes = v
				}
			}
		}
	}
	return out
}

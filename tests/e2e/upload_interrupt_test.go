//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/tests/fixtures"
)

// uploadInterruptProxy sits between Chromium and yeutad so the test can
// deterministically keep PUT bytes in flight after yeutad has created and
// written to its .yeuta-*.tmp file, and can forcibly sever both sides of the
// TCP connection mid-upload.
type uploadInterruptProxy struct {
	server *httptest.Server

	mu            sync.Mutex
	severCh       chan struct{}
	activePutConn []net.Conn
}

func newUploadInterruptProxy(t *testing.T, targetAddr, targetOrigin string) *uploadInterruptProxy {
	t.Helper()
	targetURL, err := url.Parse(targetOrigin)
	if err != nil {
		t.Fatal(err)
	}
	p := &uploadInterruptProxy{
		severCh: make(chan struct{}),
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if isPut, _ := ctx.Value(putConnKey{}).(bool); isPut {
				p.mu.Lock()
				p.activePutConn = append(p.activePutConn, conn)
				p.mu.Unlock()
			}
			return conn, nil
		},
	}
	rp := &httputil.ReverseProxy{
		FlushInterval: -1,
		Transport:     transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.Out.Host = targetAddr
			if pr.In.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", targetOrigin)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// When severed mid-PUT, abort the browser-facing TCP connection too.
			panic(http.ErrAbortHandler)
		},
	}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v1/uploads/") {
			p.mu.Lock()
			severCh := p.severCh
			p.mu.Unlock()
			r = r.WithContext(context.WithValue(r.Context(), putConnKey{}, true))
			r.Body = &throttledUploadBody{
				rc:      r.Body,
				ctx:     r.Context(),
				severCh: severCh,
				fast:    512 << 10, // Let 512 KiB reach yeutad immediately so .yeuta-*.tmp has bytes on disk.
			}
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		p.Sever()
		transport.CloseIdleConnections()
		p.server.Close()
	})
	return p
}

type putConnKey struct{}

func (p *uploadInterruptProxy) Reset() {
	p.mu.Lock()
	p.severCh = make(chan struct{})
	p.activePutConn = nil
	p.mu.Unlock()
}

func (p *uploadInterruptProxy) Sever() {
	p.mu.Lock()
	select {
	case <-p.severCh:
	default:
		close(p.severCh)
	}
	conns := p.activePutConn
	p.activePutConn = nil
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

type throttledUploadBody struct {
	rc      io.ReadCloser
	ctx     context.Context
	severCh <-chan struct{}
	fast    int64
	read    int64
}

func (b *throttledUploadBody) Read(p []byte) (int, error) {
	select {
	case <-b.severCh:
		return 0, errors.New("connection severed by test")
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	default:
	}
	if b.read >= b.fast {
		if len(p) > 32<<10 {
			p = p[:32<<10]
		}
		timer := time.NewTimer(60 * time.Millisecond)
		select {
		case <-timer.C:
		case <-b.severCh:
			timer.Stop()
			return 0, errors.New("connection severed by test")
		case <-b.ctx.Done():
			timer.Stop()
			return 0, b.ctx.Err()
		}
	}
	n, err := b.rc.Read(p)
	b.read += int64(n)
	return n, err
}

func (b *throttledUploadBody) Close() error { return b.rc.Close() }

// TestUploadBrowserInterruptions verifies in a real Chromium browser against a
// real yeutad that streaming uploads never call File.arrayBuffer, keep memory
// bounded, and leave no catalog photo, library file, or temp file when
// canceled, severed mid-flight, or interrupted by closing the page.
func TestUploadBrowserInterruptions(t *testing.T) {
	cfg := loadE2EConfig(t)
	s := startE2EStack(t, cfg)
	proxy := newUploadInterruptProxy(t, s.address, s.origin)

	// Stage a 32 MiB valid ARW file under t.TempDir() so uploads stay in flight
	// while we verify temp bytes on disk, bounded memory, and clean interruption teardown.
	const fileSize = 32 << 20
	dropDir := t.TempDir()
	filePath := filepath.Join(dropDir, "interrupt-upload.arw")
	header, err := fixtures.SyntheticARW(501, fixtures.ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(header); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	buf := make([]byte, 1<<20)
	for i := range buf {
		buf[i] = byte((i*31 + 7) & 0xff)
	}
	for rem := int64(fileSize) - int64(len(header)); rem > 0; {
		chunk := buf
		if int64(len(chunk)) > rem {
			chunk = buf[:rem]
		}
		if _, err := f.Write(chunk); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		rem -= int64(len(chunk))
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	chrome := s.startBrowser("chromium")

	openFreshPage := func(step string) {
		t.Helper()
		proxy.Reset()
		if err := chrome.navigate(proxy.server.URL); err != nil {
			t.Fatalf("%s navigate: %v", step, err)
		}
		chrome.waitCanvasReady(s)
		waitForClientText(s, chrome, regionStatus, step+"_connected", 30*time.Second, "Connected")
	}

	dispatchDrop := func(step string) {
		t.Helper()
		_, err := chrome.js(`(() => {
			let el = document.getElementById("e2e-interrupt-file");
			if (el) el.remove();
			el = document.createElement("input");
			el.type = "file";
			el.id = "e2e-interrupt-file";
			el.style = "position:fixed;left:0;top:0;width:1px;height:1px;opacity:0.01;";
			document.body.appendChild(el);
			window.__e2eArrayBufferCalls = 0;
			if (window.__e2eWasmSamples) window.__e2eWasmSamples.length = 0;
			if (window.__e2eHeapSamples) window.__e2eHeapSamples.length = 0;
			if (!window.__e2eInterruptPatched) {
				window.__e2eInterruptPatched = true;
				const origAB = Blob.prototype.arrayBuffer;
				Blob.prototype.arrayBuffer = function() {
					window.__e2eArrayBufferCalls++;
					return origAB.call(this);
				};
			}
		})();`)
		if err != nil {
			t.Fatalf("%s setup drop spy: %v", step, err)
		}
		var elemResp struct {
			Value map[string]string `json:"value"`
		}
		if err := chrome.request(http.MethodPost, "/element", map[string]any{
			"using": "css selector",
			"value": "#e2e-interrupt-file",
		}, &elemResp); err != nil {
			t.Fatalf("%s locate input: %v", step, err)
		}
		var elemID string
		for _, v := range elemResp.Value {
			elemID = v
			break
		}
		if err := chrome.request(http.MethodPost, "/element/"+elemID+"/value", map[string]any{
			"text": filePath,
		}, nil); err != nil {
			t.Fatalf("%s attach file: %v", step, err)
		}
		// Drop onto the center of the grid area in the 1120x720 window.
		_, err = chrome.js(`((x, y) => {
			const el = document.getElementById("e2e-interrupt-file");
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
		})(560, 360);`)
		if err != nil {
			t.Fatalf("%s dispatch drop: %v", step, err)
		}
	}

	waitBytesInFlight := func(step string) {
		t.Helper()
		s.waitUntil(step+" bytes in flight", 15*time.Second, func() (bool, error) {
			found := false
			err := filepath.WalkDir(s.photosDir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if strings.HasPrefix(d.Name(), ".yeuta-") && strings.HasSuffix(d.Name(), ".tmp") {
					if info, statErr := d.Info(); statErr == nil && info.Size() > 0 {
						found = true
					}
				}
				return nil
			})
			return found, err
		})
	}

	assertMemoryAndNoArrayBuffer := func(step string) {
		t.Helper()
		val, err := chrome.js(`return {
			arrayBufferCalls: window.__e2eArrayBufferCalls || 0,
			wasmSamples: window.__e2eWasmSamples || [],
			heapSamples: window.__e2eHeapSamples || []
		};`)
		if err != nil {
			t.Fatalf("%s read metrics: %v", step, err)
		}
		m, _ := val.(map[string]any)
		if calls, _ := m["arrayBufferCalls"].(float64); int(calls) != 0 {
			t.Fatalf("%s: Blob/File.arrayBuffer was called %d times, want 0", step, int(calls))
		}
		var peakWasm, peakHeap int64
		if raw, ok := m["wasmSamples"].([]any); ok {
			if len(raw) == 0 {
				t.Fatalf("%s: no wasm memory samples captured", step)
			}
			for _, v := range raw {
				if f, ok := v.(float64); ok && int64(f) > peakWasm {
					peakWasm = int64(f)
				}
			}
		}
		if raw, ok := m["heapSamples"].([]any); ok {
			for _, v := range raw {
				if f, ok := v.(float64); ok && int64(f) > peakHeap {
					peakHeap = int64(f)
				}
			}
		}
		if peakWasm > cfg.wasmLimitMiB<<20 {
			t.Fatalf("%s: peak wasm memory %d MiB exceeds %d MiB", step, peakWasm>>20, cfg.wasmLimitMiB)
		}
		if peakHeap > cfg.heapLimitMiB<<20 {
			t.Fatalf("%s: peak JS heap %d MiB exceeds %d MiB", step, peakHeap>>20, cfg.heapLimitMiB)
		}
		t.Logf("[%s] arrayBufferCalls=0 peakWasm=%dMiB peakHeap=%dMiB", step, peakWasm>>20, peakHeap>>20)
	}

	assertCleanState := func(step string) {
		t.Helper()
		s.waitUntil(step+" clean library and temp files", 15*time.Second, func() (bool, error) {
			var leftover []string
			_ = filepath.WalkDir(s.photosDir, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					leftover = append(leftover, path)
				}
				return nil
			})
			_ = filepath.WalkDir(s.dataDir, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					base := strings.ToLower(d.Name())
					if strings.Contains(base, "upload") || strings.Contains(base, "tmp") || strings.Contains(base, "part") {
						leftover = append(leftover, path)
					}
				}
				return nil
			})
			if len(leftover) > 0 {
				return false, nil
			}
			ids, err := s.searchPhotoIDs(api.Filter{Version: 1})
			if err != nil {
				return false, err
			}
			return len(ids) == 0, nil
		})
		ids, err := s.searchPhotoIDs(api.Filter{Version: 1})
		if err != nil {
			t.Fatalf("%s search photos: %v", step, err)
		}
		if len(ids) != 0 {
			t.Fatalf("%s: expected 0 photos, got ids=%v", step, ids)
		}
		var leftover []string
		_ = filepath.WalkDir(s.photosDir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				leftover = append(leftover, fmt.Sprintf("photos/%s", d.Name()))
			}
			return nil
		})
		if len(leftover) > 0 {
			t.Fatalf("%s: leftover files after interruption: %v", step, leftover)
		}
	}

	// 1. Cancel upload via UI button while bytes are in flight.
	openFreshPage("cancel")
	dispatchDrop("cancel")
	waitBytesInFlight("cancel")
	clickClientLabel(s, chrome, regionUploadPanel, "cancel_button", "Cancel uploads")
	waitForClientText(s, chrome, regionUploadPanel, "cancel_feedback", 15*time.Second, "canceled")
	assertMemoryAndNoArrayBuffer("cancel")
	assertCleanState("cancel")

	// 2. Sever connection while bytes are in flight.
	openFreshPage("severed")
	dispatchDrop("severed")
	waitBytesInFlight("severed")
	proxy.Sever()
	waitForClientText(s, chrome, regionUploadPanel, "severed_feedback", 15*time.Second, "transfer failed")
	assertMemoryAndNoArrayBuffer("severed")
	assertCleanState("severed")

	// 3. Close the page while bytes are in flight.
	openFreshPage("close_page")
	dispatchDrop("close_page")
	waitBytesInFlight("close_page")
	assertMemoryAndNoArrayBuffer("close_page")
	chrome.close()
	assertCleanState("close_page")
}

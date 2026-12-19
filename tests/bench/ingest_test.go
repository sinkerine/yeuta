//go:build ingestbench

package bench

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

const (
	photoCount = 1000
	rawWidth   = 4096
	rawHeight  = 3072
	rawBytes   = 2 * rawWidth * rawHeight
)

func TestIngestSC001(t *testing.T) {
	session, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	scratch := os.Getenv("YEUTA_SCRATCH")
	binary := os.Getenv("YEUTA_BENCH_SERVER")
	if !filepath.IsAbs(scratch) || !filepath.IsAbs(binary) {
		t.Fatal("run nix develop -c just bench")
	}
	run := t.TempDir()
	if filepath.Dir(filepath.Dir(run)) != scratch {
		t.Fatal("benchmark temporary directory must be in YEUTA_SCRATCH")
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var space syscall.Statfs_t
	must(syscall.Statfs(run, &space))
	needed := uint64(2)*photoCount*(rawBytes+(1<<16)) + (2 << 30)
	if space.Bavail*uint64(space.Bsize) < needed {
		t.Fatalf("SC-001 needs at least %d GiB free in scratch", needed>>30)
	}
	dir := func(name string) string { path := filepath.Join(run, name); must(os.Mkdir(path, 0700)); return path }
	source, watched, profiles, cache, data := dir("source"), dir("watched"), dir("equipment"), dir("cache"), dir("data")
	names := prepareImport(session, t, source)
	must(session.Err())
	root, err := os.OpenRoot(run)
	must(err)
	t.Cleanup(func() { _ = root.Close() })
	sourceFS, err := fs.Sub(root.FS(), "source")
	must(err)
	watchFS, err := fs.Sub(root.FS(), "watched")
	must(err)
	originals.Guard(t, sourceFS)
	destinationGuard := originals.Guard(t, watchFS, names...)
	must(session.Err())
	dsn := testdb.Open(t)
	must(session.Err())
	dsnFile := filepath.Join(run, "database-url")
	must(os.WriteFile(dsnFile, []byte(dsn), 0600))
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	must(err)
	address := probe.Addr().String()
	must(probe.Close())
	conf := fmt.Sprintf(`listen = %q
allowed_hosts = [%q]
database_url_file = %q
equipment_dir = %q
cache_dir = %q
data_dir = %q
[[roots]]
name = "import"
path = %q
upload_target = true
`, address, address, dsnFile, profiles, cache, data, watched)
	cfgFile := filepath.Join(run, "config.toml")
	must(os.WriteFile(cfgFile, []byte(conf), 0600))
	reportDir := os.Getenv("YEUTA_BENCH_REPORT_DIR")
	if !filepath.IsAbs(reportDir) {
		t.Fatal("YEUTA_BENCH_REPORT_DIR must be absolute")
	}
	must(os.MkdirAll(reportDir, 0700))
	serverLog, err := os.CreateTemp(reportDir, "server-*.log")
	must(err)
	defer func() { _ = serverLog.Close() }()
	server := exec.Command(binary, "-config", cfgFile)
	server.Stdout = serverLog
	server.Stderr = serverLog
	must(server.Start())
	t.Cleanup(func() {
		_ = server.Process.Signal(os.Interrupt)
		done := make(chan error, 1)
		go func() { done <- server.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("server exit: %v (%s)", err, serverLog.Name())
			}
		case <-time.After(10 * time.Second):
			_ = server.Process.Kill()
			<-done
			t.Error("server shutdown timed out")
		}
	})
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	browse := func() (api.LibraryFolder, error) {
		req, err := http.NewRequestWithContext(session, http.MethodGet, "http://"+address+"/api/v1/folders?root=import", nil)
		if err != nil {
			return api.LibraryFolder{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return api.LibraryFolder{}, err
		}
		defer func() { _ = resp.Body.Close() }()
		var data api.ListLibraryFoldersResult
		if resp.StatusCode != http.StatusOK {
			return api.LibraryFolder{}, fmt.Errorf("browse returned %s", resp.Status)
		}
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			return api.LibraryFolder{}, err
		}
		if len(data.Folders) != 1 {
			return api.LibraryFolder{}, fmt.Errorf("expected one import folder, got %d", len(data.Folders))
		}
		return data.Folders[0], nil
	}
	ready := time.Now().Add(15 * time.Second)
	for {
		must(session.Err())
		f, err := browse()
		if err == nil && f.Watched && f.LastScanAt != nil {
			break
		}
		if time.Now().After(ready) {
			t.Fatalf("watch did not start: %v (%s)", err, serverLog.Name())
		}
		time.Sleep(50 * time.Millisecond)
	}
	metadata := Environment(run)
	start := time.Now()
	ctx, cancel := context.WithTimeout(session, 3*time.Minute)
	defer cancel()
	type copyResult struct {
		elapsed time.Duration
		err     error
	}
	copied := make(chan copyResult, 1)
	go func() { err := copyImport(ctx, sourceFS, watched, names); copied <- copyResult{time.Since(start), err} }()
	var visible []time.Duration
	var copyTime time.Duration
	for ctx.Err() == nil && (len(visible) < photoCount || copyTime == 0) {
		select {
		case result := <-copied:
			must(result.err)
			copyTime = result.elapsed
		case <-time.After(100 * time.Millisecond):
		}
		f, err := browse()
		if err != nil {
			continue
		}
		for len(visible) < min(photoCount, f.PhotoCount) {
			visible = append(visible, time.Since(start))
		}
	}
	// Wait for the copy goroutine before cleanup, even on timeout.
	if copyTime == 0 {
		result := <-copied
		must(result.err)
		copyTime = result.elapsed
	}
	must(session.Err())
	report, err := Record(reportDir, "SC-001", metadata, visible, photoCount, 60*time.Second, copyTime)
	must(err)
	t.Logf("%s", report)
	// Fingerprint the completed copy outside the measured interval, then
	// verify it again after daemon shutdown via the guard cleanup.
	must(destinationGuard.RecordAdditions(names...))
	if len(visible) != photoCount || visible[len(visible)-1] > 60*time.Second {
		t.Fail()
	}
}

func prepareImport(ctx context.Context, t *testing.T, source string) []string {
	t.Helper()
	// Enlarge the synthetic file's uncompressed CFA strip, rather than merely
	// padding the file. Use reproducible generated data, not private photographs.
	block := make([]byte, 1<<20)
	_, _ = rand.NewChaCha8([32]byte{28}).Read(block)
	names := make([]string, 0, photoCount)
	for i := range photoCount {
		if err := ctx.Err(); err != nil {
			t.Fatal(err)
		}
		data, err := fixtures.SyntheticARW(uint64(i), fixtures.ValidARW)
		if err != nil {
			t.Fatal(err)
		}
		le := binary.LittleEndian
		root := le.Uint32(data[4:8])
		var raw, strip uint32
		set := func(offset uint32, visit func(uint16, []byte)) {
			for j := range int(le.Uint16(data[offset : offset+2])) {
				field := data[int(offset)+2+12*j:]
				visit(le.Uint16(field), field[8:12])
			}
		}
		set(root, func(tag uint16, field []byte) {
			switch tag {
			case 256:
				le.PutUint32(field, rawWidth)
			case 257:
				le.PutUint32(field, rawHeight)
			case 330:
				raw = le.Uint32(field)
			}
		})
		set(raw, func(tag uint16, field []byte) {
			switch tag {
			case 256:
				le.PutUint32(field, rawWidth)
			case 257, 278:
				le.PutUint32(field, rawHeight)
			case 273:
				strip = le.Uint32(field)
			case 279:
				le.PutUint32(field, rawBytes)
			}
		})
		name := fmt.Sprintf("photo-%04d.arw", i)
		names = append(names, name)
		file, err := os.Create(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write(data); err == nil {
			remaining := rawBytes - (len(data) - int(strip))
			for remaining > 0 && err == nil {
				var n int
				n, err = file.Write(block[:min(remaining, len(block))])
				remaining -= n
			}
		}
		// Finish setup writeback before timing real copies into the watch.
		if err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("generate ARW: %v %v", err, closeErr)
		}
	}
	return names
}

func copyImport(ctx context.Context, source fs.FS, destination string, names []string) error {
	buffer := make([]byte, 1<<20)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := func() error {
			from, err := source.Open(name)
			if err != nil {
				return err
			}
			defer func() { _ = from.Close() }()
			to, err := os.Create(filepath.Join(destination, name))
			if err != nil {
				return err
			}
			// Hide File's copy optimizations to measure a real byte copy, not reflinks.
			_, err = io.CopyBuffer(struct{ io.Writer }{to}, struct{ io.Reader }{from}, buffer)
			closeErr := to.Close()
			if err != nil {
				return err
			}
			return closeErr
		}()
		if err != nil {
			return err
		}
	}
	return nil
}

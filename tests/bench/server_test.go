//go:build ingestbench

package bench

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func startBenchmarkServer(t *testing.T, run, binary, dsn, profiles, cache, data, rootName, watched string) (string, string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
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
name = %q
path = %q
upload_target = true
`, address, address, dsnFile, profiles, cache, data, rootName, watched)
	cfgFile := filepath.Join(run, "config.toml")
	must(os.WriteFile(cfgFile, []byte(conf), 0600))
	reportDir := os.Getenv("YEUTA_BENCH_REPORT_DIR")
	if !filepath.IsAbs(reportDir) {
		t.Fatal("YEUTA_BENCH_REPORT_DIR must be absolute")
	}
	must(os.MkdirAll(reportDir, 0700))
	serverLog, err := os.CreateTemp(reportDir, "server-*.log")
	must(err)
	t.Cleanup(func() { _ = serverLog.Close() })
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
	return address, serverLog.Name()
}

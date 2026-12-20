//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type xvfbDisplay struct {
	display string
	cmd     *exec.Cmd
}

func startXvfb(t *testing.T, root *os.Root) *xvfbDisplay {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	logFile, err := root.OpenFile("xvfb.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		_ = r.Close()
		_ = w.Close()
		t.Fatal(err)
	}
	cmd := exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", "1280x900x24", "-nolisten", "tcp")
	cmd.ExtraFiles = []*os.File{w}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = r.Close()
		_ = w.Close()
		_ = logFile.Close()
		t.Fatalf("start Xvfb: %v", err)
	}
	_ = w.Close()

	displayCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(r)
		if sc.Scan() {
			displayCh <- strings.TrimSpace(sc.Text())
		} else if err := sc.Err(); err != nil {
			errCh <- err
		} else {
			errCh <- fmt.Errorf("xvfb closed displayfd without display number")
		}
		_ = r.Close()
	}()

	var display string
	select {
	case num := <-displayCh:
		display = ":" + num
	case err := <-errCh:
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		_ = logFile.Close()
		t.Fatalf("Xvfb displayfd: %v", err)
	case <-time.After(15 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		_ = logFile.Close()
		t.Fatal("Xvfb did not report display within 15s")
	}

	x := &xvfbDisplay{display: display, cmd: cmd}
	t.Cleanup(func() {
		if x.cmd != nil && x.cmd.Process != nil {
			_ = syscall.Kill(-x.cmd.Process.Pid, syscall.SIGTERM)
			done := make(chan struct{})
			go func() { _ = x.cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = syscall.Kill(-x.cmd.Process.Pid, syscall.SIGKILL)
				<-done
			}
		}
		_ = logFile.Close()
	})
	return x
}

func (x *xvfbDisplay) env(extra ...string) []string {
	base := make([]string, 0, len(os.Environ())+len(extra)+3)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "DISPLAY=") || strings.HasPrefix(kv, "WAYLAND_DISPLAY=") || strings.HasPrefix(kv, "GDK_BACKEND=") {
			continue
		}
		base = append(base, kv)
	}
	base = append(base, "DISPLAY="+x.display, "GDK_BACKEND=x11", "MOZ_ENABLE_WAYLAND=0")
	return append(base, extra...)
}

func (x *xvfbDisplay) screenshot(path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "import", "-window", "root", path)
	cmd.Env = x.env()
	_ = cmd.Run()
}

type desktopClient struct {
	t       *testing.T
	xvfb    *xvfbDisplay
	cmd     *exec.Cmd
	logFile *os.File
	winID   string
}

func (s *e2eStack) startDesktop() *desktopClient {
	s.t.Helper()
	logFile, err := s.root.OpenFile("desktop.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(s.desktopBin, "-server", s.origin)
	cmd.Env = s.xvfb.env(
		"XDG_CONFIG_HOME="+s.desktopConfig,
		"XDG_RUNTIME_DIR="+filepath.Join(s.run, "xdg-runtime"),
	)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		s.t.Fatalf("start desktop client: %v", err)
	}

	d := &desktopClient{t: s.rootT, xvfb: s.xvfb, cmd: cmd, logFile: logFile}
	s.desktop = d
	s.rootT.Cleanup(d.stop)

	s.waitUntil("desktop window visible", 30*time.Second, func() (bool, error) {
		out, err := d.xdotool("search", "--onlyvisible", "--name", "^Yeuta$")
		if err != nil {
			return false, nil
		}
		lines := strings.Fields(out)
		if len(lines) == 0 {
			return false, nil
		}
		d.winID = lines[0]
		return true, nil
	})
	return d
}

func (d *desktopClient) stop() {
	if d.cmd != nil && d.cmd.Process != nil {
		_ = syscall.Kill(-d.cmd.Process.Pid, syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = d.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = syscall.Kill(-d.cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
		d.cmd = nil
	}
	if d.logFile != nil {
		_ = d.logFile.Close()
		d.logFile = nil
	}
}

func (d *desktopClient) xdotool(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "xdotool", args...)
	cmd.Env = d.xvfb.env()
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (d *desktopClient) geometry() (x, y, w, h int, err error) {
	out, err := d.xdotool("getwindowgeometry", "--shell", d.winID)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("getwindowgeometry: %w (%s)", err, out)
	}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		n, _ := strconv.Atoi(v)
		switch k {
		case "X":
			x = n
		case "Y":
			y = n
		case "WIDTH":
			w = n
		case "HEIGHT":
			h = n
		}
	}
	return x, y, w, h, nil
}

func (d *desktopClient) clickRel(rx, ry int) error {
	if _, err := d.xdotool("windowfocus", "--sync", d.winID); err != nil {
		return err
	}
	x, y, _, _, err := d.geometry()
	if err != nil {
		return err
	}
	if _, err := d.xdotool("mousemove", "--sync", strconv.Itoa(x+rx), strconv.Itoa(y+ry)); err != nil {
		return err
	}
	_, err = d.xdotool("click", "1")
	return err
}

func (d *desktopClient) clientName() string { return "desktop" }

func (d *desktopClient) capturePNG() (image.Image, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "import", "-window", d.winID, "png:-")
	cmd.Env = d.xvfb.env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("import desktop window: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return png.Decode(&stdout)
}

func (d *desktopClient) clickAt(rx, ry int) error {
	return d.clickRel(rx, ry)
}

func (d *desktopClient) typeText(text string) error {
	if _, err := d.xdotool("windowfocus", "--sync", d.winID); err != nil {
		return err
	}
	_, err := d.xdotool("type", "--window", d.winID, "--delay", "10", text)
	return err
}

func (d *desktopClient) pressKey(keysym string) error {
	if _, err := d.xdotool("windowfocus", "--sync", d.winID); err != nil {
		return err
	}
	_, err := d.xdotool("key", "--window", d.winID, keysym)
	return err
}

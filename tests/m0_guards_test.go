package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundaryViolations(t *testing.T) {
	for _, tc := range []struct{ name, file, source, diagnostic string }{
		{"mygo", "internal/app/broken.go", `import _ "github.com/egoist/mygo/ui"`, "mygo"},
		{"develop I/O", "develop/broken.go", `import "os"; var _ = os.ReadFile`, "develop"},
		{"develop builtin output", "develop/broken.go", `func bad() { println("not pure") }`, "develop"},
		{"worker", "cmd/yeutad/broken.go", `import _ "github.com/sinkerine/yeuta/internal/worker"`, "internal/worker"},
		{"worker local", "cmd/yeuta-local/broken.go", `import _ "github.com/sinkerine/yeuta/internal/worker"`, "internal/worker"},
		{"worker desktop", "cmd/yeuta/broken.go", `import _ "github.com/sinkerine/yeuta/internal/worker/subpkg"`, "internal/worker"},
		{"photo opening", "tests/broken_test.go", `import disk "os"; var _ = disk.Open; func bad() { _, _ = disk.Open("personal.arw") }`, "photo"},
		{"photo temp path reassigned", "tests/broken_test.go", `import ("os"; "testing"); func bad(t *testing.T) { dir := t.TempDir(); dir = "external.arw"; _, _ = os.Open(dir) }`, "photo"},
		{"photo non-testing TempDir", "tests/broken_test.go", `import "os"; func bad(source interface{ TempDir() string }) { _, _ = os.Open(source.TempDir()) }`, "photo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeGuardInput(t, root, tc.file, "package guard; "+tc.source)
			if issues := boundaryIssues(root, []string{tc.file}); !strings.Contains(strings.Join(issues, "\n"), tc.diagnostic) {
				t.Fatalf("expected %q diagnostic, got %v", tc.diagnostic, issues)
			}
		})
	}
}

func TestBoundaryPhotoReaderScope(t *testing.T) {
	for _, tc := range []struct {
		file   string
		reject bool
	}{
		{"tests/probe_helper.go", true},
		{"tests/render/repository_checks.go", true},
		{"internal/app/probe_test.go", true},
		{"internal/app/probe.go", false},
		{"tests/repository_checks.go", false},
	} {
		t.Run(tc.file, func(t *testing.T) {
			root := t.TempDir()
			writeGuardInput(t, root, tc.file, `package probe; import "os"; func read() ([]byte, error) { return os.ReadFile("outside.arw") }`)
			issues := boundaryIssues(root, []string{tc.file})
			if tc.reject && !strings.Contains(strings.Join(issues, "\n"), "test photo opens") {
				t.Fatalf("expected photo-open diagnostic, got %v", issues)
			}
			if !tc.reject && len(issues) != 0 {
				t.Fatalf("unexpected diagnostics: %v", issues)
			}
		})
	}
}

func TestGitOutputWithTrace(t *testing.T) {
	root := newGuardRepo(t)
	t.Setenv("GIT_TRACE", "1")
	output, err := gitOutput(root, "rev-parse", "--is-inside-work-tree")
	if err != nil || string(output) != "true\n" {
		t.Errorf("expected only Git stdout, got %q, %v", output, err)
	}
	_, err = gitOutput(root, "rev-parse", "--verify", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "fatal:") {
		t.Errorf("expected Git stderr in the error, got %v", err)
	}
}

func TestValidPhotoPaths(t *testing.T) {
	root := t.TempDir()
	file := "tests/good_test.go"
	writeGuardInput(t, root, file, `package good
import ("os"; "path/filepath"; "testing")
func TestGood(t *testing.T) {
	_, _ = os.Open("fixtures/files/public.arw")
	dir := t.TempDir()
	_, _ = os.ReadFile(filepath.Join(dir, "generated.arw"))
}`)
	if issues := boundaryIssues(root, []string{file}); len(issues) != 0 {
		t.Fatal(issues)
	}
}

func TestPrivateValueInTrackedFile(t *testing.T) {
	root := newGuardRepo(t)
	privateFile := filepath.Join(root, "private.toml")
	value := "guard-" + filepath.Base(t.TempDir())
	writeGuardInput(t, root, "private.toml", `hosts = ["`+value+`"]`)
	writeGuardInput(t, root, "tracked.txt", value)
	guardGit(t, root, "add", "tracked.txt")
	if _, err := checkPrivateValues(root, privateFile); err == nil || strings.Contains(err.Error(), value) {
		t.Fatal("expected a private-value diagnostic that does not disclose the value")
	}
	writeGuardInput(t, root, "tracked.txt", "public")
	guardGit(t, root, "add", "tracked.txt")
	if _, err := checkPrivateValues(root, privateFile); err != nil {
		t.Fatal(err)
	}
}

func TestFixtureViolations(t *testing.T) {
	const path = "tests/fixtures/files/generated.arw"
	const manifest = "tests/fixtures/manifest.json"
	const checksum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	const entry = `{"path":"files/generated.arw","source":"generated","license":"MIT","sha256":"` + checksum + `"}`
	const pointer = "version https://git-lfs.github.com/spec/v1\noid sha256:" + checksum + "\nsize 5\n"
	for _, tc := range []struct {
		name, entry, index, checkout, want string
		quick                              bool
	}{
		{"valid", entry, pointer, "hello", "", false},
		{"license missing", strings.Replace(entry, `"MIT"`, `""`, 1), pointer, "hello", "license", false},
		{"manifest entry missing", "", pointer, "hello", "manifest", false},
		{"not LFS", entry, "hello", "hello", "LFS pointer", false},
		{"wrong checksum", entry, pointer, "other", "checksum", false},
		{"pointer only full", entry, pointer, pointer, "just fixtures", false},
		{"pointer only quick", entry, pointer, pointer, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newGuardRepo(t)
			// Store the index bytes directly by adding the pointer before installing attributes.
			writeGuardInput(t, root, path, tc.index)
			guardGit(t, root, "add", path)
			writeGuardInput(t, root, ".gitattributes", "tests/fixtures/files/** filter=lfs diff=lfs merge=lfs -text\n")
			writeGuardInput(t, root, manifest, `{"files":[`+tc.entry+`]}`)
			writeGuardInput(t, root, path, tc.checkout)
			skipped, err := checkFixtures(root, tc.quick)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %q, got %v", tc.want, err)
				}
			} else if err != nil || skipped != tc.quick {
				t.Fatalf("expected skipped=%t, got skipped=%t, error=%v", tc.quick, skipped, err)
			}
		})
	}
}

func writeGuardInput(t *testing.T, root, file, data string) {
	t.Helper()
	path := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newGuardRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	guardGit(t, root, "init", "-q")
	return root
}

func guardGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundaries(t *testing.T) {
	root := repositoryRoot(t)
	output, err := gitOutput(root, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range boundaryIssues(root, strings.Split(string(output), "\x00")) {
		t.Error(issue)
	}
}

func TestPrivateValues(t *testing.T) {
	root := repositoryRoot(t)
	path := os.Getenv("YEUTA_PRIVATE")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(home, ".config", "yeuta", "private.toml")
	}
	missing, err := checkPrivateValues(root, path)
	if err != nil {
		t.Fatal(err)
	}
	if missing {
		t.Log("optional private values file not found; private-value scan not run")
	}
}

func TestFixtures(t *testing.T) {
	quick := os.Getenv("YEUTA_CHECK_QUICK") == "1"
	skipped, err := checkFixtures(repositoryRoot(t), quick)
	if err != nil {
		t.Fatal(err)
	}
	if skipped {
		t.Skip("only LFS pointers are present for some fixtures; tests requiring those photos were not run (run just fixtures)")
	}
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	output, err := gitOutput(".", "rev-parse", "--show-toplevel")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFindNoticeFilesIncludesSubpackageAndIgnoresGoSources(t *testing.T) {
	modDir := t.TempDir()
	subDir := filepath.Join(modDir, "harfbuzz")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, body := range map[string]string{
		"LICENSE":            "MIT",
		"NOTICE":             "Notice text",
		"PATENTS":            "Patents text",
		"harfbuzz/LICENSE":   "HarfBuzz MIT",
		"notice_response.go": "package p",
	} {
		if err := os.WriteFile(filepath.Join(modDir, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := findNoticeFiles(subDir, modDir)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(got, compareNoticeFile)
	want := []string{"LICENSE", "harfbuzz/LICENSE", "NOTICE", "PATENTS"}
	if !slices.Equal(got, want) {
		t.Fatalf("findNoticeFiles = %v, want %v", got, want)
	}
}

func TestVerifyNoticesContentCatchesMissingModuleVersionAndMachinePaths(t *testing.T) {
	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "LICENSE"), []byte("MIT License"), 0o600); err != nil {
		t.Fatal(err)
	}
	mods := []moduleEntry{{Path: "example.com/foo", Version: "v1.2.3", Dir: modDir, Files: []string{"LICENSE"}}}
	generated, err := formatNotices(mods, "Copyright 2009 The Go Authors.", "Additional IP Rights Grant (Patents)")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyNoticesContent(string(generated), mods); err != nil {
		t.Fatalf("valid notices failed verification: %v", err)
	}

	// Missing module must fail.
	extra := append(slices.Clone(mods), moduleEntry{Path: "example.com/wasm-only", Version: "v0.1.0"})
	if err := verifyNoticesContent(string(generated), extra); err == nil || !strings.Contains(err.Error(), "example.com/wasm-only@v0.1.0") {
		t.Fatalf("expected missing module error, got: %v", err)
	}

	// Wrong version must fail.
	bumped := []moduleEntry{{Path: "example.com/foo", Version: "v1.2.4", Dir: modDir, Files: []string{"LICENSE"}}}
	if err := verifyNoticesContent(string(generated), bumped); err == nil || !strings.Contains(err.Error(), "example.com/foo@v1.2.4") {
		t.Fatalf("expected version mismatch error, got: %v", err)
	}

	// Machine path must fail.
	withPath := string(generated) + "\n/home/someone/go/pkg/mod\n"
	if err := verifyNoticesContent(withPath, mods); err == nil || !strings.Contains(err.Error(), "/home/") {
		t.Fatalf("expected machine path error, got: %v", err)
	}
}

func TestFormatNoticesIsDeterministic(t *testing.T) {
	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "LICENSE"), []byte("line1\r\nline2\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mods := []moduleEntry{{Path: "example.com/a", Version: "v1.0.0", Dir: modDir, Files: []string{"LICENSE"}}}
	first, err := formatNotices(mods, "Copyright 2009 The Go Authors.", "Patents")
	if err != nil {
		t.Fatal(err)
	}
	second, err := formatNotices(mods, "Copyright 2009 The Go Authors.", "Patents")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("formatNotices output is not deterministic")
	}
	if bytes.Contains(first, []byte("\r")) {
		t.Fatal("formatNotices left CR line endings")
	}
}

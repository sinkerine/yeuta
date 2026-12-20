// Command notices generates and verifies THIRD_PARTY_NOTICES.txt from the Go
// module cache across all Yeuta build targets (including js/wasm).
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

type buildTarget struct {
	name string
	env  []string
	pkg  string
}

var defaultTargets = []buildTarget{
	{name: "yeutad", env: []string{"CGO_ENABLED=0"}, pkg: "./cmd/yeutad"},
	{name: "yeuta", env: []string{"CGO_ENABLED=0"}, pkg: "./cmd/yeuta"},
	{name: "yeuta-wasm", env: []string{"CGO_ENABLED=0", "GOOS=js", "GOARCH=wasm"}, pkg: "./cmd/yeuta"},
	{name: "yeuta-worker", env: []string{"CGO_ENABLED=1"}, pkg: "./cmd/yeuta-worker"},
}

type listPackage struct {
	Dir    string      `json:"Dir"`
	Module *listModule `json:"Module"`
}

type listModule struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
	Dir     string `json:"Dir"`
	Main    bool   `json:"Main"`
}

type moduleEntry struct {
	Path    string
	Version string
	Dir     string
	Files   []string // relative paths within Dir, using forward slashes
}

func main() {
	writePath := flag.String("write", "", "generate notices file at this path")
	checkPath := flag.String("check", "", "verify notices file at this path against all build targets")
	flag.Parse()

	if (*writePath == "") == (*checkPath == "") {
		log.Fatal("usage: notices -write PATH | -check PATH")
	}
	if *writePath != "" {
		content, err := generate(defaultTargets)
		if err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(*writePath, content, 0o644); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := check(*checkPath, defaultTargets); err != nil {
		log.Fatal(err)
	}
}

func generate(targets []buildTarget) ([]byte, error) {
	modules, err := collectModules(targets)
	if err != nil {
		return nil, err
	}
	goLicense, goPatents, err := readGoDistributionNotices(modules)
	if err != nil {
		return nil, err
	}
	return formatNotices(modules, goLicense, goPatents)
}

func check(path string, targets []buildTarget) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	modules, err := collectModules(targets)
	if err != nil {
		return err
	}
	if err := verifyNoticesContent(string(raw), modules); err != nil {
		return fmt.Errorf("%s: %w (regenerate with: go run ./packaging/notices -write %s)", path, err, path)
	}
	return nil
}

func verifyNoticesContent(content string, modules []moduleEntry) error {
	if !strings.Contains(content, "=== Go distribution (runtime, standard library, wasm_exec.js) ===") {
		return errors.New("missing Go distribution section")
	}
	if !strings.Contains(content, "The Go Authors") {
		return errors.New("missing Go distribution license text")
	}
	var missing []string
	for _, m := range modules {
		header := moduleHeader(m.Path, m.Version)
		if !strings.Contains(content, header) {
			missing = append(missing, m.Path+"@"+m.Version)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing third-party notice entries for linked modules: %s", strings.Join(missing, ", "))
	}
	for _, forbidden := range []string{"/home/", "/Users/", "/nix/store/"} {
		if strings.Contains(content, forbidden) {
			return fmt.Errorf("contains machine-specific path fragment %q", forbidden)
		}
	}
	return nil
}

func moduleHeader(path, version string) string {
	return fmt.Sprintf("=== %s %s ===", path, version)
}

func collectModules(targets []buildTarget) ([]moduleEntry, error) {
	type key struct{ path, version string }
	byKey := make(map[key]*moduleEntry)
	fileSets := make(map[key]map[string]bool)

	for _, target := range targets {
		pkgs, err := listDeps(target)
		if err != nil {
			return nil, fmt.Errorf("list deps for %s (%s): %w", target.name, target.pkg, err)
		}
		for _, pkg := range pkgs {
			if pkg.Module == nil || pkg.Module.Main || pkg.Module.Path == "" {
				continue
			}
			if pkg.Module.Dir == "" {
				return nil, fmt.Errorf("module %s@%s has no cache directory (run go mod download)", pkg.Module.Path, pkg.Module.Version)
			}
			k := key{pkg.Module.Path, pkg.Module.Version}
			if byKey[k] == nil {
				byKey[k] = &moduleEntry{
					Path:    pkg.Module.Path,
					Version: pkg.Module.Version,
					Dir:     pkg.Module.Dir,
				}
				fileSets[k] = make(map[string]bool)
			}
			files, err := findNoticeFiles(pkg.Dir, pkg.Module.Dir)
			if err != nil {
				return nil, fmt.Errorf("scan notices for %s@%s: %w", pkg.Module.Path, pkg.Module.Version, err)
			}
			for _, f := range files {
				fileSets[k][f] = true
			}
		}
	}

	entries := make([]moduleEntry, 0, len(byKey))
	for k, entry := range byKey {
		for f := range fileSets[k] {
			entry.Files = append(entry.Files, f)
		}
		slices.SortFunc(entry.Files, compareNoticeFile)
		if len(entry.Files) == 0 {
			return nil, fmt.Errorf("no license or notice files found for linked module %s@%s", entry.Path, entry.Version)
		}
		entries = append(entries, *entry)
	}
	slices.SortFunc(entries, func(a, b moduleEntry) int {
		if c := cmp.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return cmp.Compare(a.Version, b.Version)
	})
	return entries, nil
}

func listDeps(target buildTarget) ([]listPackage, error) {
	cmd := exec.Command("go", "list", "-deps", "-json", target.pkg)
	cmd.Env = append(os.Environ(), target.env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var pkgs []listPackage
	dec := json.NewDecoder(&stdout)
	for {
		var pkg listPackage
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs, nil
}

// findNoticeFiles walks from pkgDir up to modDir (inclusive) and collects
// license, notice, and patents files in those directories.
func findNoticeFiles(pkgDir, modDir string) ([]string, error) {
	modClean := filepath.Clean(modDir)
	dir := filepath.Clean(pkgDir)
	if dir == "" || dir == "." {
		dir = modClean
	}
	var found []string
	seen := make(map[string]bool)
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !isNoticeFileName(e.Name()) {
				continue
			}
			rel, err := filepath.Rel(modClean, filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, err
			}
			rel = filepath.ToSlash(rel)
			if !seen[rel] {
				seen[rel] = true
				found = append(found, rel)
			}
		}
		if dir == modClean {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir || !strings.HasPrefix(parent, modClean) {
			// Ensure modClean itself is always scanned.
			if dir != modClean {
				dir = modClean
				continue
			}
			break
		}
		dir = parent
	}
	return found, nil
}

func isNoticeFileName(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".go") {
		return false
	}
	for _, prefix := range []string{"license", "licence", "copying", "notice", "patents"} {
		if lower == prefix || strings.HasPrefix(lower, prefix+".") || strings.HasPrefix(lower, prefix+"-") || strings.HasPrefix(lower, prefix+"_") {
			return true
		}
	}
	return false
}

func noticeFileRank(rel string) int {
	base := strings.ToLower(filepath.Base(rel))
	switch {
	case strings.HasPrefix(base, "license") || strings.HasPrefix(base, "licence") || strings.HasPrefix(base, "copying"):
		return 0
	case strings.HasPrefix(base, "notice"):
		return 1
	case strings.HasPrefix(base, "patents"):
		return 2
	default:
		return 3
	}
}

func compareNoticeFile(a, b string) int {
	if c := cmp.Compare(noticeFileRank(a), noticeFileRank(b)); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}

func readGoDistributionNotices(modules []moduleEntry) (license, patents string, err error) {
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err == nil {
		goroot := strings.TrimSpace(string(out))
		licBytes, licErr := os.ReadFile(filepath.Join(goroot, "LICENSE"))
		patBytes, patErr := os.ReadFile(filepath.Join(goroot, "PATENTS"))
		if licErr == nil {
			if patErr == nil {
				patents = normalizeText(string(patBytes))
			}
			return normalizeText(string(licBytes)), patents, nil
		}
	}
	// Some Go toolchains (such as Nix's Go derivation) omit GOROOT/LICENSE.
	// Fall back to the identical Go Authors LICENSE and PATENTS carried by
	// golang.org/x/* modules in the local module cache.
	for _, m := range modules {
		if !strings.HasPrefix(m.Path, "golang.org/x/") {
			continue
		}
		licBytes, licErr := os.ReadFile(filepath.Join(m.Dir, "LICENSE"))
		patBytes, patErr := os.ReadFile(filepath.Join(m.Dir, "PATENTS"))
		if licErr == nil && patErr == nil {
			return normalizeText(string(licBytes)), normalizeText(string(patBytes)), nil
		}
	}
	return "", "", errors.New("could not locate Go distribution LICENSE and PATENTS texts")
}

func formatNotices(modules []moduleEntry, goLicense, goPatents string) ([]byte, error) {
	var b strings.Builder
	b.WriteString("THIRD-PARTY SOFTWARE NOTICES AND INFORMATION\n")
	b.WriteString("============================================\n\n")
	b.WriteString("This file lists the licenses, copyright notices, and patent grants for\n")
	b.WriteString("third-party software linked into Yeuta binaries (yeutad including its\n")
	b.WriteString("embedded web client, yeuta, and yeuta-worker) and the Go distribution\n")
	b.WriteString("(runtime, standard library, and wasm_exec.js).\n\n")
	b.WriteString("Host system libraries loaded dynamically at run time by the desktop client\n")
	b.WriteString("(yeuta) are provided by the host operating system and are not shipped with\n")
	b.WriteString("Yeuta.\n\n")
	b.WriteString("Generated deterministically by: go run ./packaging/notices -write THIRD_PARTY_NOTICES.txt\n\n")

	b.WriteString("=== Go distribution (runtime, standard library, wasm_exec.js) ===\n\n")
	b.WriteString("--- LICENSE ---\n")
	b.WriteString(goLicense)
	b.WriteString("\n")
	if goPatents != "" {
		b.WriteString("\n--- PATENTS ---\n")
		b.WriteString(goPatents)
		b.WriteString("\n")
	}

	for _, m := range modules {
		b.WriteString("\n")
		b.WriteString(moduleHeader(m.Path, m.Version))
		b.WriteString("\n")
		for _, rel := range m.Files {
			data, err := os.ReadFile(filepath.Join(m.Dir, filepath.FromSlash(rel)))
			if err != nil {
				return nil, fmt.Errorf("read %s for %s@%s: %w", rel, m.Path, m.Version, err)
			}
			b.WriteString("\n--- ")
			b.WriteString(rel)
			b.WriteString(" ---\n")
			b.WriteString(normalizeText(string(data)))
			b.WriteString("\n")
		}
	}
	return []byte(b.String()), nil
}

func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}

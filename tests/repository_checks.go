package tests

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

func gitOutput(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, stderr.String())
	}
	return output, nil
}

func checkPrivateValues(root, privateFile string) (missing bool, err error) {
	data, err := os.ReadFile(privateFile)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, errors.New("could not read the private values file")
	}
	var private struct {
		Hosts []string `toml:"hosts"`
		Paths []string `toml:"paths"`
	}
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&private); err != nil {
		return false, errors.New("invalid private values TOML; expected hosts and paths arrays")
	}
	values := append(private.Hosts, private.Paths...)
	if len(values) == 0 {
		return false, nil
	}
	for _, value := range values {
		if strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\n\r\x00") {
			return false, errors.New("private values must be nonempty single lines")
		}
	}
	for _, indexOnly := range []bool{false, true} {
		args := []string{"grep", "--text", "--fixed-strings", "--quiet"}
		if indexOnly {
			args = append(args, "--cached")
		}
		cmd := exec.Command("git", append(args, "-f", "-", "--")...)
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(strings.Join(values, "\n") + "\n")
		err := cmd.Run()
		var status *exec.ExitError
		switch {
		case err == nil:
			return false, errors.New("a tracked file contains a value from the private values file")
		case errors.As(err, &status) && status.ExitCode() == 1:
			// No matching tracked file.
		default:
			return false, errors.New("could not scan tracked files for private values")
		}
	}
	return false, nil
}

const fixtureDir = "tests/fixtures/files"

func checkFixtures(root string, quick bool) (skipped bool, err error) {
	data, err := os.ReadFile(filepath.Join(root, "tests/fixtures/manifest.json"))
	if err != nil {
		return false, err
	}
	var manifest struct {
		Files []struct {
			Path    string `json:"path"`
			Source  string `json:"source"`
			License string `json:"license"`
			SHA256  string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return false, fmt.Errorf("fixture manifest: %w", err)
	}
	entries := make(map[string]string)
	for _, entry := range manifest.Files {
		if !strings.HasPrefix(entry.Path, "files/") || !fs.ValidPath(entry.Path) {
			return false, fmt.Errorf("invalid fixture manifest path %q", entry.Path)
		}
		file := path.Join("tests/fixtures", entry.Path)
		if _, exists := entries[file]; exists {
			return false, fmt.Errorf("duplicate fixture manifest path %q", entry.Path)
		}
		if strings.TrimSpace(entry.Source) == "" || strings.TrimSpace(entry.License) == "" {
			return false, fmt.Errorf("%s: fixture manifest requires source and license", file)
		}
		digest, err := hex.DecodeString(entry.SHA256)
		if err != nil || len(digest) != sha256.Size || strings.ToLower(entry.SHA256) != entry.SHA256 {
			return false, fmt.Errorf("%s: fixture manifest requires a lowercase SHA-256 checksum", file)
		}
		entries[file] = entry.SHA256
	}

	seen := make(map[string]bool)
	err = filepath.WalkDir(filepath.Join(root, fixtureDir), func(fullPath string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		file, err := filepath.Rel(root, fullPath)
		if err != nil {
			return err
		}
		file = filepath.ToSlash(file)
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s: fixtures must be regular files", file)
		}
		digest, ok := entries[file]
		if !ok {
			return fmt.Errorf("%s: missing fixture manifest entry", file)
		}
		seen[file] = true
		pointerOnly, err := verifyFixtureFile(root, file, digest)
		skipped = skipped || pointerOnly
		return err
	})
	if err != nil {
		return false, err
	}
	for file := range entries {
		if !seen[file] {
			return false, fmt.Errorf("%s: fixture manifest entry has no checkout file", file)
		}
	}
	indexed, err := gitOutput(root, "ls-files", "-z", "--", fixtureDir)
	if err != nil {
		return false, err
	}
	for file := range strings.SplitSeq(string(indexed), "\x00") {
		if file != "" && !seen[file] {
			return false, fmt.Errorf("%s: indexed fixture missing from the checkout or manifest", file)
		}
	}
	if skipped && !quick {
		return false, errors.New("only LFS pointers are present for some fixtures; run just fixtures before the full check")
	}
	return skipped, nil
}

func verifyFixtureFile(root, file, digest string) (pointerOnly bool, err error) {
	attributes, err := gitOutput(root, "check-attr", "-z", "filter", "--", file)
	if err != nil {
		return false, err
	}
	if string(attributes) != file+"\x00filter\x00lfs\x00" {
		return false, fmt.Errorf("%s: fixture requires the Git LFS filter", file)
	}
	// Cap the index blob size before reading it; a non-LFS blob could be large.
	size, err := gitOutput(root, "cat-file", "-s", ":"+file)
	if err != nil {
		return false, fmt.Errorf("%s: fixture requires a staged LFS pointer", file)
	}
	length, err := strconv.Atoi(strings.TrimSpace(string(size)))
	if err != nil || length > 1024 {
		return false, fmt.Errorf("%s: fixture index entry is not an LFS pointer", file)
	}
	pointer, err := gitOutput(root, "cat-file", "blob", ":"+file)
	if err != nil {
		return false, err
	}
	cmd := exec.Command("git", "lfs", "pointer", "--check", "--strict", "--stdin")
	cmd.Dir = root
	cmd.Stdin = bytes.NewReader(pointer)
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("%s: fixture index entry must be a canonical Git LFS pointer (git-lfs required)", file)
	}
	var oid string
	var expectedSize int64
	for line := range strings.SplitSeq(string(pointer), "\n") {
		if value, ok := strings.CutPrefix(line, "oid sha256:"); ok {
			oid = value
		}
		if value, ok := strings.CutPrefix(line, "size "); ok {
			expectedSize, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				return false, fmt.Errorf("%s: invalid LFS pointer size", file)
			}
		}
	}
	if oid != digest {
		return false, fmt.Errorf("%s: LFS pointer checksum differs from manifest", file)
	}
	checkout, err := os.Open(filepath.Join(root, file))
	if err != nil {
		return false, err
	}
	defer func() { _ = checkout.Close() }()
	prefix, err := io.ReadAll(io.LimitReader(checkout, int64(len(pointer))+1))
	if err != nil {
		return false, err
	}
	if bytes.Equal(prefix, pointer) {
		return true, nil
	}
	hash := sha256.New()
	count, err := io.Copy(hash, io.MultiReader(bytes.NewReader(prefix), checkout))
	if err != nil {
		return false, err
	}
	if count != expectedSize || hex.EncodeToString(hash.Sum(nil)) != digest {
		return false, fmt.Errorf("%s: fixture checksum or size differs from manifest/LFS pointer", file)
	}
	return false, nil
}

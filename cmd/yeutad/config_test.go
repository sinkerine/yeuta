package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

func configText(paths [6]string) string {
	return fmt.Sprintf(`listen = "127.0.0.1:8484"
allowed_hosts = ["127.0.0.1:8484"]
allowed_origins = ["http://127.0.0.1:8484"]
database_url_file = "db-secret"
equipment_dir = "equipment"
cache_dir = %q
data_dir = %q
[[roots]]
name = "photos"
path = %q
read_only = true
[[roots]]
name = "uploads"
path = %q
upload_target = true
[[export_destinations]]
name = "first"
path = %q
[[export_destinations]]
name = "second"
path = %q
`, paths[0], paths[1], paths[2], paths[3], paths[4], paths[5])
}

func configPaths(t *testing.T) [6]string {
	dir := t.TempDir()
	return [6]string{filepath.Join(dir, "cache"), filepath.Join(dir, "data"), filepath.Join(dir, "photos"), filepath.Join(dir, "uploads"), filepath.Join(dir, "exports"), filepath.Join(dir, "exports-extra")}
}

func TestLoadConfig(t *testing.T) {
	paths := configPaths(t)
	file := filepath.Join(t.TempDir(), "yeutad.toml")
	if err := os.WriteFile(file, []byte(configText(paths)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8484" || len(cfg.AllowedHosts) != 1 || len(cfg.AllowedOrigins) != 1 || cfg.DatabaseURLFile != "db-secret" || cfg.EquipmentDir != "equipment" || cfg.CacheDir != paths[0] || cfg.DataDir != paths[1] || len(cfg.Roots) != 2 || !cfg.Roots[0].ReadOnly || !cfg.Roots[1].UploadTarget || len(cfg.ExportDestinations) != 2 {
		t.Fatalf("wrong config: %+v", cfg)
	}
	if cfg.Ingest.SettleSeconds != api.DefaultSettleSeconds || cfg.Ingest.RescanMinutes != api.DefaultRescanMinutes {
		t.Fatalf("wrong ingest defaults: %+v", cfg.Ingest)
	}
	if _, err := loadConfig(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Fatal("accepted a missing config file")
	}
}

func TestParseConfigUnknownKeys(t *testing.T) {
	base := configText(configPaths(t))
	for _, input := range []string{
		"unknown = true\n" + base,
		strings.Replace(base, "read_only = true", "readonly = true", 1),
		base + "unknown = true\n",
		base + "[ingest]\nunknown = true\n",
		base + "[unknown]\n",
	} {
		if _, err := parseConfig(strings.NewReader(input)); err == nil {
			t.Errorf("accepted an unknown TOML key in %q", input)
		}
	}
}

func TestParseConfigUploadTarget(t *testing.T) {
	base := configText(configPaths(t))
	for _, input := range []string{
		strings.Replace(base, "upload_target = true", "upload_target = false", 1),
		strings.Replace(base, "read_only = true", "upload_target = true", 1),
	} {
		if _, err := parseConfig(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "upload_target") {
			t.Errorf("invalid upload target: %v", err)
		}
	}
}

func TestParseConfigIngestRanges(t *testing.T) {
	base := configText(configPaths(t))
	for _, tc := range []struct {
		body           string
		settle, rescan int
		invalid        string
	}{
		{"settle_seconds = 1", 1, 15, ""},
		{"settle_seconds = 60\nrescan_minutes = 1", 60, 1, ""},
		{"rescan_minutes = 1440", 2, 1440, ""},
		{"settle_seconds = 0", 0, 0, "settle_seconds"},
		{"settle_seconds = 61", 0, 0, "settle_seconds"},
		{"rescan_minutes = 0", 0, 0, "rescan_minutes"},
		{"rescan_minutes = 1441", 0, 0, "rescan_minutes"},
	} {
		cfg, err := parseConfig(strings.NewReader(base + "[ingest]\n" + tc.body + "\n"))
		if tc.invalid != "" {
			if err == nil || !strings.Contains(err.Error(), tc.invalid) {
				t.Errorf("%q: expected %s error, got %v", tc.body, tc.invalid, err)
			}
		} else if err != nil || cfg.Ingest.SettleSeconds != tc.settle || cfg.Ingest.RescanMinutes != tc.rescan {
			t.Errorf("%q: got %+v, %v", tc.body, cfg.Ingest, err)
		}
	}
}

func TestParseConfigPathOverlaps(t *testing.T) {
	base := configPaths(t)
	for i := range base {
		for j := i + 1; j < len(base); j++ {
			for _, shape := range []string{"equal", "first-parent", "second-parent", "symlink"} {
				t.Run(fmt.Sprintf("%d-%d/%s", i, j, shape), func(t *testing.T) {
					paths := base
					switch shape {
					case "equal":
						paths[j] = paths[i]
					case "first-parent":
						paths[j] = filepath.Join(paths[i], "child")
					case "second-parent":
						paths[i] = filepath.Join(paths[j], "child")
					case "symlink":
						link := filepath.Join(t.TempDir(), "alias")
						if err := os.Symlink(paths[i], link); err != nil {
							t.Fatal(err)
						}
						paths[j] = filepath.Join(link, "missing", "child")
					}
					if _, err := parseConfig(strings.NewReader(configText(paths))); err == nil || !strings.Contains(err.Error(), "overlap") {
						t.Errorf("expected overlap error, got %v", err)
					}
				})
			}
		}
	}
}

func TestParseConfigSymlinkBeforeDotDot(t *testing.T) {
	paths := configPaths(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.MkdirAll(filepath.Join(paths[0], "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(filepath.Dir(alias), filepath.Join(paths[0], "child"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(relative, alias); err != nil {
		t.Fatal(err)
	}
	paths[1] = alias + "/../data"
	if _, err := parseConfig(strings.NewReader(configText(paths))); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("dot-dot after symlink did not detect overlap: %v", err)
	}

	if err := os.Symlink("loop", filepath.Join(filepath.Dir(alias), "loop")); err != nil {
		t.Fatal(err)
	}
	paths[1] = filepath.Join(filepath.Dir(alias), "loop")
	if _, err := parseConfig(strings.NewReader(configText(paths))); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink loop: %v", err)
	}
}

func TestParseConfigRelativePathsFromSymlinkCWD(t *testing.T) {
	paths := configPaths(t)
	target := filepath.Dir(paths[0])
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	t.Chdir(alias)
	t.Setenv("PWD", alias)
	paths[1] = "cache/data"
	if _, err := parseConfig(strings.NewReader(configText(paths))); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("logical working directory hid overlap: %v", err)
	}
}

func TestConfigRefusesReadOnlyUploadTarget(t *testing.T) {
	cfg := config{
		Listen:          "127.0.0.1:8484",
		AllowedHosts:    []string{"127.0.0.1:8484"},
		DatabaseURLFile: "db-secret",
		EquipmentDir:    "equipment",
		Ingest:          ingestConfig{SettleSeconds: 2, RescanMinutes: 15},
		Roots:           []rootConfig{{Name: "upload", Path: t.TempDir(), UploadTarget: true, ReadOnly: true}},
		CacheDir:        t.TempDir(),
		DataDir:         t.TempDir(),
	}
	if err := cfg.validate(); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("validate = %v; want read-only upload target error", err)
	}
}

func TestParseConfigRequiredKeysAndRootNames(t *testing.T) {
	base := configText(configPaths(t))

	// Empty allowed_origins is legitimate (desktop/MCP-only server, no browser origins allowed).
	noOrigins := strings.Replace(base, `allowed_origins = ["http://127.0.0.1:8484"]`, `allowed_origins = []`, 1)
	if _, err := parseConfig(strings.NewReader(noOrigins)); err != nil {
		t.Fatalf("empty allowed_origins should be accepted, got %v", err)
	}

	cases := []struct {
		name    string
		replace string
		with    string
		wantKey string
	}{
		{"blank_listen", `listen = "127.0.0.1:8484"`, `listen = "   "`, "listen"},
		{"empty_allowed_hosts", `allowed_hosts = ["127.0.0.1:8484"]`, `allowed_hosts = []`, "allowed_hosts"},
		{"blank_allowed_host_entry", `allowed_hosts = ["127.0.0.1:8484"]`, `allowed_hosts = [" "]`, "allowed_hosts"},
		{"blank_allowed_origin_entry", `allowed_origins = ["http://127.0.0.1:8484"]`, `allowed_origins = [""]`, "allowed_origins"},
		{"blank_database_url_file", `database_url_file = "db-secret"`, `database_url_file = ""`, "database_url_file"},
		{"blank_equipment_dir", `equipment_dir = "equipment"`, `equipment_dir = ""`, "equipment_dir"},
		{"blank_root_name", `name = "photos"`, `name = "  "`, "roots[0].name"},
		{"duplicate_root_name", `name = "uploads"`, `name = "photos"`, "duplicates"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.Replace(base, tc.replace, tc.with, 1)
			if input == base {
				t.Fatalf("test setup did not modify config for %s", tc.name)
			}
			_, err := parseConfig(strings.NewReader(input))
			if err == nil || !strings.Contains(err.Error(), tc.wantKey) {
				t.Fatalf("parseConfig error = %v, want error containing %q", err, tc.wantKey)
			}
		})
	}
}

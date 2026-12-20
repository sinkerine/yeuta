package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/sinkerine/yeuta/api"
)

type config struct {
	Listen             string              `toml:"listen"`
	AllowedHosts       []string            `toml:"allowed_hosts"`
	AllowedOrigins     []string            `toml:"allowed_origins"`
	DatabaseURLFile    string              `toml:"database_url_file"`
	CacheDir           string              `toml:"cache_dir"`
	DataDir            string              `toml:"data_dir"`
	EquipmentDir       string              `toml:"equipment_dir"`
	Roots              []rootConfig        `toml:"roots"`
	Ingest             ingestConfig        `toml:"ingest"`
	ExportDestinations []exportDestination `toml:"export_destinations"`
}

type rootConfig struct {
	Name         string `toml:"name"`
	Path         string `toml:"path"`
	ReadOnly     bool   `toml:"read_only"`
	UploadTarget bool   `toml:"upload_target"`
}

type exportDestination struct {
	Name string `toml:"name"`
	Path string `toml:"path"`
}

type ingestConfig struct {
	SettleSeconds int `toml:"settle_seconds"`
	RescanMinutes int `toml:"rescan_minutes"`
}

func loadConfig(path string) (config, error) {
	file, err := os.Open(path)
	if err != nil {
		return config{}, err
	}
	defer func() { _ = file.Close() }() // Closing a read-only file does not change the parse result.
	cfg, err := parseConfig(file)
	if err != nil {
		return config{}, fmt.Errorf("config %q: %w", path, err)
	}
	return cfg, nil
}

func parseConfig(reader io.Reader) (config, error) {
	cfg := config{Ingest: ingestConfig{
		SettleSeconds: api.DefaultSettleSeconds,
		RescanMinutes: api.DefaultRescanMinutes,
	}}
	if err := toml.NewDecoder(reader).DisallowUnknownFields().Decode(&cfg); err != nil {
		return config{}, err
	}
	if err := cfg.validate(); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func (cfg config) validate() error {
	if strings.TrimSpace(cfg.Listen) == "" {
		return errors.New("listen is required")
	}
	if len(cfg.AllowedHosts) == 0 {
		return errors.New("allowed_hosts must contain at least one host")
	}
	for _, host := range cfg.AllowedHosts {
		if strings.TrimSpace(host) == "" {
			return errors.New("allowed_hosts must not contain a blank host")
		}
	}
	for _, origin := range cfg.AllowedOrigins {
		if strings.TrimSpace(origin) == "" {
			return errors.New("allowed_origins must not contain a blank origin")
		}
	}
	if strings.TrimSpace(cfg.DatabaseURLFile) == "" {
		return errors.New("database_url_file is required")
	}
	if strings.TrimSpace(cfg.EquipmentDir) == "" {
		return errors.New("equipment_dir is required")
	}
	if value := cfg.Ingest.SettleSeconds; value < api.MinSettleSeconds || value > api.MaxSettleSeconds {
		return fmt.Errorf("ingest.settle_seconds must be in [%d, %d]", api.MinSettleSeconds, api.MaxSettleSeconds)
	}
	if value := cfg.Ingest.RescanMinutes; value < api.MinRescanMinutes || value > api.MaxRescanMinutes {
		return fmt.Errorf("ingest.rescan_minutes must be in [%d, %d]", api.MinRescanMinutes, api.MaxRescanMinutes)
	}
	type directory struct{ field, path string }
	dirs := []directory{{"cache_dir", cfg.CacheDir}, {"data_dir", cfg.DataDir}}
	uploadTargets := 0
	seenRoots := make(map[string]int, len(cfg.Roots))
	for i, root := range cfg.Roots {
		if strings.TrimSpace(root.Name) == "" {
			return fmt.Errorf("roots[%d].name is required", i)
		}
		if prev, dup := seenRoots[root.Name]; dup {
			return fmt.Errorf("roots[%d].name %q duplicates roots[%d].name", i, root.Name, prev)
		}
		seenRoots[root.Name] = i
		if root.UploadTarget {
			uploadTargets++
			if root.ReadOnly {
				return fmt.Errorf("roots[%d]: upload target must not be read-only", i)
			}
		}
		dirs = append(dirs, directory{fmt.Sprintf("roots[%d].path", i), root.Path})
	}
	if uploadTargets != 1 {
		return fmt.Errorf("exactly one root must set upload_target = true; got %d", uploadTargets)
	}
	for i, dest := range cfg.ExportDestinations {
		dirs = append(dirs, directory{fmt.Sprintf("export_destinations[%d].path", i), dest.Path})
	}
	for i, dir := range dirs {
		resolved, err := resolveConfigDir(dir.path)
		if err != nil {
			return fmt.Errorf("%s: %w", dir.field, err)
		}
		for _, other := range dirs[:i] {
			if containsDir(other.path, resolved) || containsDir(resolved, other.path) {
				return fmt.Errorf("%s and %s overlap", other.field, dir.field)
			}
		}
		dirs[i].path = resolved
	}
	return nil
}

func containsDir(parent, child string) bool {
	sep := string(filepath.Separator)
	return parent == child || strings.HasPrefix(child, strings.TrimSuffix(parent, sep)+sep)
}

// Resolve symlinks even when a configured directory has not been created yet.
// Process components in order: cleaning a path first would erase a symlink/..
// pair before following the symlink.
func resolveConfigDir(path string) (string, error) {
	if path == "" {
		return "", errors.New("directory path is empty")
	}
	sep := string(filepath.Separator)
	volume := filepath.VolumeName(path)
	resolved := volume + sep
	if !filepath.IsAbs(path) {
		var err error
		resolved, err = os.Getwd()
		if err != nil {
			return "", err
		}
		// Getwd may return the logical path from PWD.
		resolved, err = filepath.EvalSymlinks(resolved)
		if err != nil {
			return "", err
		}
	}
	pending := strings.Split(strings.TrimPrefix(path, volume), sep)
	links := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		candidate := filepath.Join(resolved, part)
		info, err := os.Lstat(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			resolved = candidate
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if !info.IsDir() {
				return "", fmt.Errorf("%q is not a directory", candidate)
			}
			resolved = candidate
			continue
		}
		links++
		if links > 255 {
			return "", fmt.Errorf("too many symlinks resolving %q", path)
		}
		target, err := os.Readlink(candidate)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			volume := filepath.VolumeName(target)
			resolved = volume + sep
			target = strings.TrimPrefix(target, volume)
		}
		pending = append(strings.Split(target, sep), pending...)
	}
	return resolved, nil
}

// Package equipment loads and matches owner-configured camera and lens profiles.
package equipment

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/storage"
)

// NoCameraProfileReason is the Develop reason shared by ingest and rematching.
const NoCameraProfileReason = "no matching camera profile"

type cameraKey struct{ makeName, model string }
type lensKey struct{ name, camera string }

type cameraConfig struct {
	ID            string
	Version       int
	Enabled       *bool
	RawExtensions []string `toml:"raw_extensions"`
	Match         struct{ Make, Model string }
	Assets        struct {
		ColorProfile string `toml:"color_profile"`
		NoiseProfile string `toml:"noise_profile"`
		Looks        []string
	}
}

type lensConfig struct {
	ID      string
	Version int
	Enabled *bool
	Match   struct {
		LensName string `toml:"lens_name"`
		Camera   string
	}
	Correction *struct{ Source string }
}

type profile struct {
	info       api.EquipmentProfile
	content    string
	camera     cameraKey
	extensions []string
	lens       lensKey
}

// Profiles is an immutable snapshot. Keep the current snapshot when Reload fails.
type Profiles struct {
	files     map[string]profile
	versions  map[profileID]profile
	cameras   map[cameraKey]profile
	cameraIDs map[string]profile
	lenses    map[lensKey]string
	issues    []api.EquipmentIssue
}

type profileID struct{ kind, id string }

func (p profile) identity() profileID { return profileID{p.info.Kind, p.info.ID} }

// Reload reads the directory without changing previous. Missing files remove
// profiles; invalid replacements keep the last valid file from previous.
func Reload(dir string, previous *Profiles) (*Profiles, error) {
	root, err := storage.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open equipment directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	next := &Profiles{
		files: make(map[string]profile), versions: make(map[profileID]profile), cameras: make(map[cameraKey]profile),
		cameraIDs: make(map[string]profile), lenses: make(map[lensKey]string),
	}
	if previous != nil {
		for key, value := range previous.versions {
			next.versions[key] = value
		}
	}
	candidates := make(map[string]profile)
	fallback := func(file, message string) {
		next.issues = append(next.issues, api.EquipmentIssue{File: file, Message: message})
		delete(candidates, file)
		if previous != nil {
			if old, ok := previous.files[file]; ok {
				next.files[file] = old
			}
		}
	}
	for _, kind := range []string{"camera", "lens"} {
		folder := map[string]string{"camera": "cameras", "lens": "lenses"}[kind]
		entries, err := fs.ReadDir(root.FS(), folder)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read equipment %s: %w", folder, err)
		}
		for _, entry := range entries {
			if filepath.Ext(entry.Name()) != ".toml" {
				continue
			}
			file := filepath.Join(folder, entry.Name())
			current, err := readProfile(root, kind, file)
			if err == nil {
				if old, ok := next.versions[current.identity()]; ok && (current.info.Version < old.info.Version ||
					(current.info.Version == old.info.Version && current.content != old.content)) {
					err = fmt.Errorf("profile version must increase from %d when content changes", old.info.Version)
				}
			}
			if err != nil {
				fallback(file, err.Error())
				continue
			}
			candidates[file] = current
		}
	}
	// A fallback may conflict with a different new candidate. Only candidates
	// can be rejected; all fallback entries came from one valid snapshot.
	for {
		combined := make(map[string]profile, len(candidates)+len(next.files))
		for file, p := range candidates {
			combined[file] = p
		}
		for file, p := range next.files {
			combined[file] = p
		}
		conflicts := profileConflicts(combined)
		if len(conflicts) == 0 {
			next.files = combined
			break
		}
		for file, message := range conflicts {
			if _, ok := candidates[file]; ok {
				fallback(file, message)
			}
		}
	}
	for _, p := range next.files {
		next.versions[p.identity()] = p
		if !p.info.Enabled {
			continue
		}
		if p.info.Kind == "camera" {
			next.cameras[p.camera] = p
			next.cameraIDs[p.info.ID] = p
		} else {
			next.lenses[p.lens] = p.info.ID
		}
	}
	slices.SortFunc(next.issues, func(a, b api.EquipmentIssue) int { return strings.Compare(a.File, b.File) })
	return next, nil
}

func profileConflicts(files map[string]profile) map[string]string {
	ids := make(map[profileID][]string)
	cameras := make(map[cameraKey][]string)
	lenses := make(map[lensKey][]string)
	for file, p := range files {
		ids[p.identity()] = append(ids[p.identity()], file)
		if !p.info.Enabled {
			continue
		}
		if p.info.Kind == "camera" {
			cameras[p.camera] = append(cameras[p.camera], file)
		} else {
			lenses[p.lens] = append(lenses[p.lens], file)
		}
	}
	conflicts := make(map[string]string)
	mark := func(group []string, message string) {
		if len(group) > 1 {
			for _, file := range group {
				conflicts[file] = message
			}
		}
	}
	for _, group := range cameras {
		mark(group, "ambiguous camera match")
	}
	for _, group := range lenses {
		mark(group, "ambiguous lens match")
	}
	for _, group := range ids {
		mark(group, "duplicate profile ID")
	}
	return conflicts
}

func readProfile(root *storage.Root, kind, file string) (profile, error) {
	if err := regularFile(root, file); err != nil {
		return profile{}, err
	}
	data, err := fs.ReadFile(root.FS(), file)
	if err != nil {
		return profile{}, fmt.Errorf("cannot read profile: %w", err)
	}
	p := profile{content: string(data), info: api.EquipmentProfile{Kind: kind}}
	decoder := toml.NewDecoder(strings.NewReader(p.content)).DisallowUnknownFields()
	var enabled *bool
	if kind == "camera" {
		var cfg cameraConfig
		if err := decoder.Decode(&cfg); err != nil {
			return p, fmt.Errorf("invalid camera TOML: %w", err)
		}
		p.info.ID, p.info.Version, enabled = cfg.ID, cfg.Version, cfg.Enabled
		p.camera = cameraKey{normalize(cfg.Match.Make), normalize(cfg.Match.Model)}
		if p.camera.makeName == "" || p.camera.model == "" {
			return p, fmt.Errorf("match.make and match.model are required")
		}
		if len(cfg.RawExtensions) == 0 {
			return p, fmt.Errorf("raw_extensions must not be empty")
		}
		for _, extension := range cfg.RawExtensions {
			extension = normalizeExtension(extension)
			if extension == "" || strings.ContainsFunc(extension, func(c rune) bool {
				return (c < 'a' || c > 'z') && (c < '0' || c > '9')
			}) {
				return p, fmt.Errorf("raw_extensions entries must be alphanumeric extensions")
			}
			p.extensions = append(p.extensions, extension)
		}
		for _, asset := range append([]string{cfg.Assets.ColorProfile, cfg.Assets.NoiseProfile}, cfg.Assets.Looks...) {
			if asset == "" {
				continue
			}
			if err := regularFile(root, asset); err != nil {
				return p, fmt.Errorf("invalid camera asset: %w", err)
			}
		}
		calibrated := cfg.Assets.ColorProfile != ""
		p.info.ColorCalibrationAvailable = &calibrated
	} else {
		var cfg lensConfig
		if err := decoder.Decode(&cfg); err != nil {
			return p, fmt.Errorf("invalid lens TOML: %w", err)
		}
		p.info.ID, p.info.Version, enabled = cfg.ID, cfg.Version, cfg.Enabled
		p.lens = lensKey{normalize(cfg.Match.LensName), cfg.Match.Camera}
		if p.lens.name == "" {
			return p, fmt.Errorf("match.lens_name is required")
		}
		if p.lens.camera != strings.TrimSpace(p.lens.camera) {
			return p, fmt.Errorf("match.camera must be a profile ID")
		}
		if cfg.Correction != nil {
			switch cfg.Correction.Source {
			case "lensfun", "metadata", "file":
			default:
				return p, fmt.Errorf("correction.source must be lensfun, metadata, or file")
			}
		}
	}
	if p.info.ID == "" || p.info.ID != strings.TrimSpace(p.info.ID) || p.info.Version < 1 || enabled == nil {
		return p, fmt.Errorf("id, positive version, and enabled are required")
	}
	p.info.Enabled = *enabled
	return p, nil
}

func regularFile(root *storage.Root, path string) error {
	if !filepath.IsLocal(path) {
		return fmt.Errorf("path must be relative to the equipment directory")
	}
	info, err := root.Stat(path)
	if err != nil {
		return fmt.Errorf("path is missing, inaccessible, or outside the equipment directory")
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("path must refer to a regular file")
	}
	return nil
}

func normalize(s string) string          { return strings.ToLower(strings.TrimSpace(s)) }
func normalizeExtension(s string) string { return strings.TrimPrefix(normalize(s), ".") }

// Match returns profile IDs, or an empty ID for each unmatched item.
func (p *Profiles) Match(makeName, model, lensName string) (cameraID, lensID string) {
	cameraID = p.cameras[cameraKey{normalize(makeName), normalize(model)}].info.ID
	name := normalize(lensName)
	if cameraID != "" {
		lensID = p.lenses[lensKey{name, cameraID}]
	}
	if lensID == "" {
		lensID = p.lenses[lensKey{name, ""}]
	}
	return cameraID, lensID
}

// HasLensProfile reports whether the accepted profile set contains the lens ID.
func (p *Profiles) HasLensProfile(id string) bool {
	for _, lensID := range p.lenses {
		if lensID == id {
			return true
		}
	}
	return false
}

// AcceptsRawExtension checks the enabled camera profile's RAW allowlist.
// Yeuta-generated HDR DNGs bypass this check at the caller.
func (p *Profiles) AcceptsRawExtension(cameraID, extension string) bool {
	return slices.Contains(p.cameraIDs[cameraID].extensions, normalizeExtension(extension))
}

// List returns the accepted profiles and the current reload's diagnostics.
func (p *Profiles) List() api.ListEquipmentResult {
	result := api.ListEquipmentResult{
		Profiles: make([]api.EquipmentProfile, 0, len(p.files)),
		Errors:   append(make([]api.EquipmentIssue, 0, len(p.issues)), p.issues...),
	}
	for _, value := range p.files {
		info := value.info
		if info.ColorCalibrationAvailable != nil {
			available := *info.ColorCalibrationAvailable
			info.ColorCalibrationAvailable = &available
		}
		result.Profiles = append(result.Profiles, info)
	}
	slices.SortFunc(result.Profiles, func(a, b api.EquipmentProfile) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return result
}

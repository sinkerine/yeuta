package equipment_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/internal/equipment"
)

const camera = `id = "example"
version = 1
enabled = true
raw_extensions = ["arw"]
[match]
make = "EXAMPLE"
model = "X1"
`

func lens(id string, specific bool) string {
	text := fmt.Sprintf("id = %q\nversion = 1\nenabled = true\n[match]\nlens_name = \"Example 35mm\"\n", id)
	if specific {
		text += `camera = "example"` + "\n"
	}
	return text
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func reload(t *testing.T, dir string, prior *equipment.Profiles) *equipment.Profiles {
	t.Helper()
	p, err := equipment.Reload(dir, prior)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMatchAfterAddingFiles(t *testing.T) {
	dir := t.TempDir()
	old := reload(t, dir, nil)
	write(t, dir, "cameras/example.toml", camera)
	write(t, dir, "lenses/general.toml", lens("general", false))
	write(t, dir, "lenses/specific.toml", lens("specific", true))
	next := reload(t, dir, old)
	if c, l := old.Match("Example", "X1", "Example 35mm"); c != "" || l != "" {
		t.Fatalf("old snapshot changed: %q %q", c, l)
	}
	if c, l := next.Match("\tExample ", " x1\u00a0", "  eXample 35MM "); c != "example" || l != "specific" {
		t.Fatalf("matched %q %q", c, l)
	}
	if c, l := next.Match("Example", "unknown", "Example 35mm"); c != "" || l != "general" {
		t.Fatalf("fallback = %q %q", c, l)
	}
	if !next.AcceptsRawExtension("example", ".ARW") || next.AcceptsRawExtension("example", "jpg") {
		t.Fatal("wrong accepted RAW extensions")
	}
	if got := next.List(); len(got.Profiles) != 3 || len(got.Errors) != 0 {
		t.Fatalf("list = %+v", got)
	}
}

func TestAmbiguousProfiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "cameras/example.toml", camera)
	write(t, dir, "lenses/general.toml", lens("general", false))
	write(t, dir, "lenses/first.toml", lens("first", true))
	old := reload(t, dir, nil)
	write(t, dir, "lenses/second.toml", lens("second", true))
	ambiguous := reload(t, dir, nil)
	if c, l := ambiguous.Match("Example", "X1", "Example 35mm"); c != "example" || l != "general" {
		t.Fatalf("ambiguous match = %q %q", c, l)
	}
	for i, file := range []string{"lenses/first.toml", "lenses/second.toml"} {
		issues := ambiguous.List().Errors
		if len(issues) != 2 || issues[i].File != file {
			t.Fatalf("expected both files in errors: %+v", issues)
		}
	}
	if _, l := reload(t, dir, old).Match("Example", "X1", "Example 35mm"); l != "first" {
		t.Fatalf("lost previously valid match: %q", l)
	}
	write(t, dir, "cameras/another.toml", strings.Replace(camera, `id = "example"`, `id = "another"`, 1))
	ambiguous = reload(t, dir, nil)
	if c, _ := ambiguous.Match("Example", "X1", ""); c != "" {
		t.Fatalf("ambiguous camera matched %q", c)
	}
	if len(ambiguous.List().Errors) != 4 {
		t.Fatalf("expected camera and lens errors: %+v", ambiguous.List())
	}
}

func TestInvalidProfilesAndAssetConfinement(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "color.dcp", "generated asset")
	write(t, dir, "assets/local.dcp", "generated asset")
	if err := os.Symlink(filepath.Join(outside, "color.dcp"), filepath.Join(dir, "assets", "escape.dcp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("local.dcp", filepath.Join(dir, "assets", "inside.dcp")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "cameras/valid.toml", camera+"[assets]\ncolor_profile = \"assets/inside.dcp\"\n")
	tests := map[string]string{
		"bad-toml": "id = [", "unknown": "unexpected = true\n" + camera,
		"unknown-nested": camera + "bogus = true\n", "missing-model": strings.Replace(camera, `model = "X1"`, "", 1),
		"version-zero":  strings.Replace(camera, "version = 1", "version = 0", 1),
		"no-extensions": strings.Replace(camera, `["arw"]`, `[]`, 1),
	}
	for name, path := range map[string]string{"traversal": "../color.dcp", "absolute": filepath.Join(outside, "color.dcp"), "symlink": "assets/escape.dcp", "missing": "assets/missing.dcp", "directory": "assets"} {
		tests[name] = camera + fmt.Sprintf("[assets]\ncolor_profile = %q\n", path)
	}
	for name, content := range tests {
		write(t, dir, "cameras/"+name+".toml", content)
	}
	write(t, dir, "lenses/bad-source.toml", lens("invalid", false)+"[correction]\nsource = \"invalid\"\n")
	write(t, dir, "lenses/valid.toml", lens("valid", false))
	issues := reload(t, dir, nil).List()
	if len(issues.Errors) != len(tests)+1 || len(issues.Profiles) != 2 {
		t.Fatalf("list = %+v", issues)
	}
	for _, issue := range issues.Errors {
		if issue.Message == "" || strings.Contains(issue.Message, outside) || strings.Contains(issue.Message, dir) {
			t.Fatalf("bad diagnostic: %+v", issue)
		}
	}
}

func TestReloadRetainsLastValidVersion(t *testing.T) {
	dir := t.TempDir()
	const file = "cameras/example.toml"
	write(t, dir, file, camera)
	old := reload(t, dir, nil)
	for _, content := range []string{"id = [", strings.Replace(camera, "true", "false", 1)} {
		write(t, dir, file, content)
		old = reload(t, dir, old)
		if c, _ := old.Match("Example", "X1", ""); c != "example" {
			t.Fatalf("previous version lost: %q", c)
		}
		list := old.List()
		if len(list.Errors) != 1 || len(list.Profiles) != 1 || list.Profiles[0].Version != 1 {
			t.Fatalf("list = %+v", list)
		}
	}
	disabled := strings.NewReplacer("version = 1", "version = 2", "enabled = true", "enabled = false").Replace(camera)
	write(t, dir, file, disabled)
	old = reload(t, dir, old)
	if c, _ := old.Match("Example", "X1", ""); c != "" {
		t.Fatalf("disabled profile matched: %q", c)
	}
	if got := old.List(); len(got.Errors) != 0 || len(got.Profiles) != 1 || got.Profiles[0].Version != 2 || got.Profiles[0].Enabled {
		t.Fatalf("list = %+v", got)
	}
	write(t, dir, file, camera)
	old = reload(t, dir, old)
	if got := old.List(); len(got.Errors) != 1 || got.Profiles[0].Version != 2 {
		t.Fatalf("downgrade accepted: %+v", got)
	}
	if err := os.Remove(filepath.Join(dir, file)); err != nil {
		t.Fatal(err)
	}
	old = reload(t, dir, old)
	if got := old.List(); len(got.Errors) != 0 || len(got.Profiles) != 0 {
		t.Fatalf("deleted profile remains active: %+v", got)
	}
}

func TestReferenceProfiles(t *testing.T) {
	p := reload(t, "../../equipment", nil)
	for _, name := range []string{
		"16-28mm F2.8 DG DN | Contemporary 022", "FE 35mm F1.4 GM", "FE 24-70mm F2.8 GM II", "FE 70-200mm F2.8 GM OSS II", "FE 70-200mm F2.8 GM OSS II + 2X Teleconverter", "E 28-200mm F2.8-5.6 A071",
	} {
		c, l := p.Match("SONY", "ILCE-7CM2", name)
		if c != "sony-ilce-7cm2" || l == "" {
			t.Errorf("reference lens %s: %q %q", name, c, l)
		}
	}
	if got := p.List(); len(got.Errors) != 0 || len(got.Profiles) != 7 {
		t.Fatalf("list = %+v", got)
	}
}

package tsconfig

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

// fixtureResult is what testdata/generate.mjs recorded for one fixture config, with the fixture root as <root>.
type fixtureResult struct {
	goldenConfig
	Settings string `json:"settings"`
}

// TestFixtures compares the fixture tree in testdata/fixtures.txtar with the Node results in expected.json.
func TestFixtures(t *testing.T) {
	root := materializeFixtures(t, filepath.Join("testdata", "fixtures.txtar"))
	var expected []fixtureResult
	readJSON(t, filepath.Join("testdata", "expected.json"), &expected)
	host := OSHost(root)
	slashRoot := filepath.ToSlash(root)
	for _, want := range expected {
		t.Run(want.Config, func(t *testing.T) {
			golden := withRoot(t, want.goldenConfig, slashRoot, root)
			parsed, err := Parse(filepath.Join(root, filepath.FromSlash(want.Config)), host)
			if diff := compareGolden(golden, parsed, err); diff != "" {
				t.Fatal(diff)
			}
			if err != nil {
				return
			}
			settings := strings.ReplaceAll(want.Settings, "<root>", slashRoot)
			if got := Stringify(PlannedSettings(parsed, HasMissingPackageBase(parsed.Errors))); got != settings {
				t.Errorf("settings\n  want %s\n  got  %s", settings, got)
			}
		})
	}
}

// withRoot puts the fixture root back into a recorded result: slash paths everywhere, native ones in error files.
func withRoot(t *testing.T, golden goldenConfig, slashRoot, root string) goldenConfig {
	t.Helper()
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(golden); err != nil {
		t.Fatal(err)
	}
	var restored goldenConfig
	if err := json.Unmarshal([]byte(strings.ReplaceAll(encoded.String(), "<root>", slashRoot)), &restored); err != nil {
		t.Fatal(err)
	}
	for index, diagnostic := range restored.Errors {
		if diagnostic.File != nil && strings.Contains(*golden.Errors[index].File, `<root>\`) {
			file := strings.ReplaceAll(winrecording.Paths(*golden.Errors[index].File, `\`), "<root>", root)
			restored.Errors[index].File = &file
		}
	}
	return restored
}

var fixtureHeader = regexp.MustCompile(`^-- (.+?) --$`)

// materializeFixtures writes the txtar-style fixture tree into a temporary directory and returns its real path.
func materializeFixtures(t *testing.T, archive string) string {
	t.Helper()
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	root, err := nativepath.Realpath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var links [][2]string
	file := ""
	var lines []string
	flush := func() {
		if file != "" {
			writeFixture(t, file, strings.Join(lines, ""))
		}
		lines = nil
	}
	text := strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for line := range strings.SplitSeq(text, "\n") {
		header := fixtureHeader.FindStringSubmatch(line)
		if header == nil {
			lines = append(lines, line+"\n")
			continue
		}
		flush()
		file = ""
		if name, target, ok := strings.Cut(header[1], " -> "); ok {
			links = append(links, [2]string{name, target})
			continue
		}
		file = filepath.Join(root, filepath.FromSlash(header[1]))
	}
	flush()
	for _, link := range links {
		path := filepath.Join(root, filepath.FromSlash(link[0]))
		linkDirectory(t, filepath.Join(filepath.Dir(path), filepath.FromSlash(link[1])), path)
	}
	return root
}

func writeFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

// linkDirectory links like Node's fs.symlinkSync with type "junction": a junction on Windows, which needs no
// symlink privilege, and a directory symlink elsewhere.
func linkDirectory(t *testing.T, target, path string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return
	}
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", path, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, output)
	}
}

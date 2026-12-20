package filesnginx

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// goldenRootEnvironment names the folder of the exported JavaScript goldens (fixture-export/goldens/sec).
const goldenRootEnvironment = "LOADWISE_GOLDENS_SEC"

const defaultGoldenRoot = `C:\Users\Zstations\Desktop\AI Output\loadwise-speed-experiments\go-port-research\fixture-export\goldens\sec`

type golden struct {
	Entry    string            `json:"entry"`
	Target   string            `json:"target"`
	Files    map[string]string `json:"files"`
	Expected json.RawMessage   `json:"expected"`
}

// tokensOf is the token stream of a JSON value: it compares values and the order of object keys.
func tokensOf(t *testing.T, raw []byte) []string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var tokens []string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return tokens
		}
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(token)
		tokens = append(tokens, string(encoded))
	}
}

func runGoldens(t *testing.T, entry string, run func(golden golden) []model.FileFinding) {
	root := os.Getenv(goldenRootEnvironment)
	if root == "" {
		root = defaultGoldenRoot
	}
	if _, err := os.Stat(root); err != nil {
		t.Skipf("goldens not found at %s", root)
	}
	total, failed := 0, 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkError error) error {
		if walkError != nil || info.IsDir() || !strings.HasSuffix(path, ".json") {
			return walkError
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(content, []byte(`"entry": "`+entry+`"`)) {
			return nil
		}
		var current golden
		if err := json.Unmarshal(content, &current); err != nil {
			return err
		}
		if current.Entry != entry {
			return nil
		}
		total++
		findings := run(current)
		if findings == nil {
			findings = []model.FileFinding{}
		}
		actual, err := json.Marshal(findings)
		if err != nil {
			return err
		}
		if strings.Join(tokensOf(t, actual), " ") != strings.Join(tokensOf(t, current.Expected), " ") {
			failed++
			if failed <= 5 {
				t.Errorf("%s\nexpected %s\nactual   %s", path, current.Expected, actual)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d goldens, %d failed", entry, total, failed)
	if total == 0 {
		t.Fatalf("no goldens for %s", entry)
	}
}

func TestCheckWebServerConfigGoldens(t *testing.T) {
	runGoldens(t, "checkWebServerConfig", func(current golden) []model.FileFinding {
		return CheckWebServerConfig(current.Files[current.Target])
	})
}

func TestCheckPackageScriptsGoldens(t *testing.T) {
	runGoldens(t, "checkPackageScripts", func(current golden) []model.FileFinding {
		return CheckPackageScripts(current.Target, current.Files[current.Target])
	})
}

func TestCheckTemplateUrlBindingsGoldens(t *testing.T) {
	runGoldens(t, "checkTemplateUrlBindings", func(current golden) []model.FileFinding {
		files := map[string]string{}
		for name, text := range current.Files {
			files["/"+name] = text
		}
		return CheckTemplateUrlBindings(vfstest.FromMap(files, true), current.Target, current.Files[current.Target], nil)
	})
}

package migrationscli

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
)

// testdata/cli_cases.json records what the JavaScript `loadwise rel migrations` printed for each project; see
// testdata/generate.mjs.
func TestOutputMatchesTheJavaScriptCommand(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	content, err := os.ReadFile("testdata/cli_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string            `json:"name"`
		Args   []string          `json:"args"`
		Files  map[string]string `json:"files"`
		Code   int               `json:"code"`
		Stdout string            `json:"stdout"`
		Stderr string            `json:"stderr"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for _, expected := range cases {
		t.Run(expected.Name, func(t *testing.T) {
			// The command prints the real path of a file it cannot read.
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for name, encoded := range expected.Files {
				data, err := base64.StdEncoding.DecodeString(encoded)
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, root, name, string(data))
			}
			result := Run(Options{Cwd: root, Args: expected.Args})
			stderr := strings.ReplaceAll(result.Stderr, root+string(filepath.Separator), "<root>/")
			stderr = strings.ReplaceAll(stderr, root, "<root>")
			// The recorded paths are Windows ones, with the separators after the root kept.
			want := expected.Stderr
			if runtime.GOOS != "windows" {
				want = strings.ReplaceAll(want, `\`, "/")
			}
			if result.Code != expected.Code || result.Stdout != expected.Stdout || stderr != want {
				t.Errorf("exit %d, want %d\nstdout: %q\n  want: %q\nstderr: %q\n  want: %q",
					result.Code, expected.Code, result.Stdout, expected.Stdout, stderr, want)
			}
		})
	}
}

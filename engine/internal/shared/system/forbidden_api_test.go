package system

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/lintcheck"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// notPortedCall is the Symbol lintcheck gives a rule.NotPorted call.
const notPortedCall = "rule.NotPorted"

// sweptPackages are the packages of WP-7, relative to the shared folder.
var sweptPackages = []string{"system", "sharedmisc", "sharedcore", "perfmisc", "schema", "relcore", "reportcontextunit", "secexposure", "maintanalysis"}

// TestSweptPackagesUseNoForbiddenAPI applies the D12 check of lintcheck (no working directory, no disk access behind
// the engine file system's back, system/git*.go excepted) to every source file of the swept packages, also those the
// binary does not link yet, and the D13 rule that only jskit collates with golang.org/x/text.
func TestSweptPackagesUseNoForbiddenAPI(t *testing.T) {
	for _, packageName := range sweptPackages {
		importPath := lintcheck.ModulePath + "/internal/shared/" + packageName
		files, err := filepath.Glob(filepath.Join("..", packageName, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			violations, err := lintcheck.ScanSource(file, source, importPath)
			if err != nil {
				t.Fatal(err)
			}
			for _, violation := range violations {
				// NotPorted calls are the other lintcheck test's subject (git.go is not WP-7's).
				if violation.Symbol != notPortedCall {
					t.Error(violation)
				}
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), file, source, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imported := range parsed.Imports {
				if strings.Contains(imported.Path.Value, "golang.org/x/text") {
					t.Errorf("%s imports %s", file, imported.Path.Value)
				}
			}
		}
	}
}

func TestRelativeToCurrentDirectory(t *testing.T) {
	directory := testRoot + "/project"
	if got := RelativeToCurrentDirectory(directory, directory+"/src/a.ts"); got != "src/a.ts" {
		t.Errorf("inside = %q", got)
	}
	if got := RelativeToCurrentDirectory(directory, ""); got != "" {
		t.Errorf("empty path is the directory itself, got %q", got)
	}
	if got := RelativeToCurrentDirectory(directory, "src/a.ts"); got != "src/a.ts" {
		t.Errorf("relative path resolves against the directory, got %q", got)
	}
}

func TestReadRawText(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{testRoot + "/p/a.json": &fstest.MapFile{Data: []byte("{}")}}, true)
	if text, ok := ReadRawText(fileSystem, testRoot+"/p/a.json"); !ok || text != "{}" {
		t.Errorf("ReadRawText = %q, %v", text, ok)
	}
	if _, ok := ReadRawText(fileSystem, testRoot+"/p/missing.json"); ok {
		t.Error("a missing file is not readable")
	}
}

func TestCurrentDirectoryOfForeignFileSystemIsEmpty(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{}, true)
	if got := CurrentDirectory(fileSystem); got != "" {
		t.Errorf("CurrentDirectory = %q", got)
	}
}

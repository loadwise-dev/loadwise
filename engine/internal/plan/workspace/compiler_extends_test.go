package workspace

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type configReads struct {
	vfs.FS
	count map[string]int
}

func (fs configReads) ReadFile(file string) (string, bool) {
	fs.count[file]++
	return fs.FS.ReadFile(file)
}

func TestCompilerReadsSharedBaseOncePerParse(t *testing.T) {
	files := configReads{vfstest.FromMap(map[string]string{
		"/app/tsconfig.json": `{"extends":["./left.json","./right.json"],"files":["app.ts"]}`,
		"/app/left.json":     `{"extends":"./base.json","compilerOptions":{"strict":false}}`,
		"/app/right.json":    `{"extends":"./base.json","compilerOptions":{"strict":true}}`,
		"/app/base.json":     `{"compilerOptions":{"allowJs":true}}`,
		"/app/app.ts":        "export {}",
	}, true), map[string]int{}}
	host := &configHost{fileSystem: files, currentDirectory: "/app"}
	for pass := 1; pass <= 2; pass++ {
		parsed, err := tsoptions.GetParsedCommandLineOfConfigFile("/app/tsconfig.json", &core.CompilerOptions{}, nil, host, nil)
		if err != nil || parsed == nil || len(parsed.Errors) != 0 {
			t.Fatal("expected a valid compiler configuration")
		}
		if !parsed.CompilerOptions().Strict.IsTrue() || !parsed.CompilerOptions().AllowJs.IsTrue() {
			t.Error("lost merge order or inherited options")
		}
		if reads := files.count["/app/base.json"]; reads != pass {
			t.Errorf("%d parses read the shared base %d times", pass, reads)
		}
	}
}

func TestCompilerExtendsCyclesStayBranchLocal(t *testing.T) {
	files := configReads{vfstest.FromMap(map[string]string{
		"/app/tsconfig.json": `{"extends":["./left.json","./right.json"],"files":["app.ts"]}`,
		"/app/left.json":     `{"extends":"./right.json"}`,
		"/app/right.json":    `{"extends":"./left.json"}`,
		"/app/app.ts":        "export {}",
	}, true), map[string]int{}}
	host := &configHost{fileSystem: files, currentDirectory: "/app"}
	parsed, err := tsoptions.GetParsedCommandLineOfConfigFile("/app/tsconfig.json", &core.CompilerOptions{}, nil, host, nil)
	if err != nil || parsed == nil || len(parsed.Errors) != 2 {
		t.Fatal("expected one circularity diagnostic per branch")
	}
	for _, diagnostic := range parsed.Errors {
		if diagnostic.Code() != 18000 {
			t.Errorf("unexpected diagnostic %d", diagnostic.Code())
		}
	}
	if files.count["/app/left.json"] != files.count["/app/right.json"] {
		t.Error("reused a cycle outcome from a different resolution stack")
	}
}

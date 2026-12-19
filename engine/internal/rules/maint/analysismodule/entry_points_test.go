package analysismodule

import (
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/microsoft/typescript-go/internal/vfs/vfstest"
)

func TestExportTargetMatcher(test *testing.T) {
	single := exportTargetMatcher("dist/*.js")
	if !single("dist/a/b.js") || single("dist/a/b.ts") || single("lib/a.js") {
		test.Errorf("one star: %v %v %v", single("dist/a/b.js"), single("dist/a/b.ts"), single("lib/a.js"))
	}
	double := exportTargetMatcher("pkg/*/index/*.js")
	if !double("pkg/x/index/x.js") || double("pkg/x/index/y.js") {
		test.Errorf("two stars must substitute the same capture: %v %v", double("pkg/x/index/x.js"), double("pkg/x/index/y.js"))
	}
	if exportTargetMatcher("dist/main.js")("dist/main.js") {
		test.Errorf("a pattern without a star never matches")
	}
}

func TestEntryStems(test *testing.T) {
	want := []string{"dist/esm/api", "src/dist/esm/api", "src/esm/api", "lib/esm/api", "esm/api", "src/api", "lib/api", "api"}
	if got := entryStems("dist/esm/api"); !reflect.DeepEqual(got, want) {
		test.Errorf("entryStems = %v, want %v", got, want)
	}
	if got := entryStems("queue/worker"); !reflect.DeepEqual(got, []string{"queue/worker", "src/queue/worker"}) {
		test.Errorf("entryStems of a source folder = %v", got)
	}
	if got := entryStems("dist/*"); !reflect.DeepEqual(got, []string{"dist/*", "src/dist/*", "src/*", "lib/*"}) {
		test.Errorf("a bare star at the root is not an entry: %v", got)
	}
}

func TestCommandPaths(test *testing.T) {
	got := commandPaths([]string{`node dist/main.js --entryFile=queue/worker "build"`})
	want := []string{"dist/main.js", "queue/worker"}
	if !reflect.DeepEqual(got, want) {
		test.Errorf("commandPaths = %v, want %v", got, want)
	}
}

func TestNestEntryPaths(test *testing.T) {
	config := parseConfigObject("/p/nest-cli.json", `{"sourceRoot":"apps/api/src","projects":{"worker":{"root":"apps/worker","entryFile":"queue"},"other":{}}}`)
	want := []string{"apps/api/src/main", "apps/worker/queue", "apps/api/src/main"}
	if got := nestEntryPaths(config); !reflect.DeepEqual(got, want) {
		test.Errorf("nestEntryPaths = %v, want %v", got, want)
	}
	if got := nestEntryPaths(parseConfigObject("/p/nest-cli.json", `{}`)); !reflect.DeepEqual(got, []string{"src/main"}) {
		test.Errorf("default source root = %v", got)
	}
}

func TestIsUTF16File(test *testing.T) {
	if isUTF16File("abc", 3) || isUTF16File("abc", 6) {
		test.Errorf("UTF-8 with or without a mark is not UTF-16")
	}
	if !isUTF16File("abc", 8) {
		test.Errorf("a UTF-16 file is a two byte mark plus two bytes per unit")
	}
	if !isUTF16File("\U0001F600", 6) {
		test.Errorf("an astral character is two UTF-16 units")
	}
}

func TestCreateEntryPoints(test *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		"/proj/package.json":      &fstest.MapFile{Data: []byte(`{"name":"proj","main":"dist/index.js","scripts":{"start":"node server/run.js"},"dependencies":{"nuxt":"1"}}`)},
		"/proj/src/index.ts":      &fstest.MapFile{Data: []byte("export const a = 1")},
		"/proj/server/run.ts":     &fstest.MapFile{Data: []byte("export const b = 1")},
		"/proj/src/lib/helper.ts": &fstest.MapFile{Data: []byte("export const c = 1")},
		"/proj/src/empty.ts":      &fstest.MapFile{Data: []byte("// kept on purpose\n")},
	}, true)
	files := []string{"package.json", "server/run.ts", "src/empty.ts", "src/index.ts", "src/lib/helper.ts"}
	entryPoints := createEntryPoints(fileSystem, "/proj", files, []string{"server/run.ts", "src/empty.ts", "src/index.ts", "src/lib/helper.ts"}, nil)
	for file, want := range map[string]bool{
		"src/index.ts":      true,
		"server/run.ts":     true,
		"src/empty.ts":      true,
		"src/lib/helper.ts": false,
	} {
		if got := entryPoints.IsEntryPoint(file); got != want {
			test.Errorf("IsEntryPoint(%s) = %v, want %v", file, got, want)
		}
	}
	if entryPoints.WorkspacePackages.Len() != 0 {
		test.Errorf("a root package is not a workspace package: %v", entryPoints.WorkspacePackages.Keys())
	}
}

package analysismodule

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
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

func TestConventionalNamesMatchEachFile(test *testing.T) {
	samples := []string{"src/app.config.ts", "src/app.ts", ".eslintrc.js", "app/root.tsx", "lib/app/root.tsx", "1700000000-init.ts", "jest.setup.ts", "x.y/jest.setup", "main.ts"}
	files := []string{}
	for index := range 3 * conventionalNamesPerPart {
		files = append(files, fmt.Sprintf("packages/p%d/%s", index%7, samples[index%len(samples)]))
	}
	names := conventionalNames(files)
	for _, file := range files {
		if names[file] != hasConventionalName(file) {
			test.Errorf("%s: %v, want %v", file, names[file], hasConventionalName(file))
		}
	}
	if len(conventionalNames(nil)) != 0 {
		test.Error("no files must give no names")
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

type sourceBytesFS struct {
	vfs.FS
	raw []byte
}

func (fileSystem sourceBytesFS) ReadFileBytes(name string) ([]byte, bool) {
	return fileSystem.raw, fileSystem.FileExists(name)
}

func TestReadSourceFilesEncoding(test *testing.T) {
	for _, sample := range []struct {
		encoded, text string
		utf16         bool
	}{
		{"abc", "abc", false},
		{"\xef\xbb\xbfa", "a", false},
		{"\xff\xfea\x00", "a", true},
		{"\xfe\xff\x00a", "a", true},
		{"\xff\xfe\x3d\xd8\x00\xde", "\U0001F600", true},
	} {
		raw := []byte(sample.encoded)
		files := map[string]any{"/proj/source.ts": &fstest.MapFile{Data: raw}}
		fileSystem := sourceBytesFS{FS: vfstest.FromMap(files, true), raw: raw}
		entry := ReadSourceFiles(fileSystem, "/proj", []string{"source.ts"})[0]
		if entry.Text == nil || *entry.Text != sample.text || entry.Size == nil || *entry.Size != len(raw) || entry.UTF16 != sample.utf16 {
			test.Errorf("read %x: got %+v, want %q, %d bytes, UTF-16 %v", raw, entry, sample.text, len(raw), sample.utf16)
		}
	}
}

func TestCompilerProjectsReadRelativeManifest(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		"/proj/package.json": &fstest.MapFile{Data: []byte(`{"scripts":{"build":"tsc -p build.json"}}`)},
	}, true)
	projects, ok := configuredCompilerProjects(fileSystem, "/proj", []string{"package.json", "build.json"})
	if !ok || !reflect.DeepEqual(projects, []string{"build.json"}) {
		t.Fatalf("expected the project's build.json, got %v, ok=%v", projects, ok)
	}
}

func TestEntryPointPathGuardsMatchExpressions(test *testing.T) {
	for _, prefix := range []string{
		"", "/", "src/", "packages/deep/src/", "nested/app/", "App/", "nested/aPP/",
		"app/nested/", "abc.app/", "jest.setup/tools/", "VITEST.globalsetup/deep/",
		"tests/.mocharc.json/", "équipe/", "日本/app/", "bad\xff/", "bad\xff/App/",
	} {
		for _, name := range []string{
			"", "main.ts", "library.ts", "root.tsx", "routes.js", "entry.client.ts", "entry.server.jsx",
			"vite.config.ts", "vitest.browser.config.mts", "jest.config.json", "jest.config.json\n",
			"webpack.local.config.cjs", ".mocharc.json", ".mocharc.js", ".mocharc.CJS", "karma.config.mjs",
			"VITE.CONFIG.TS", "config.json", "apprc.ts", "1234567890Seed.ts", "lib.global-setup.ts",
			"ſervice.story.tsx", "π.entity.ts", "vite\xff.config.ts", "input\xff.ts", "main.ts\r\n",
		} {
			file := prefix + name
			if hasConventionalName(file) != conventionalName.Test(file) {
				test.Errorf("entry point name differs for %q", file)
			}
			if isToolConfig(file) != (configFile.Test(file) || jsonConfigFile.Test(file)) {
				test.Errorf("tool config classification differs for %q", file)
			}
		}
	}
}

func TestEntryPointClassificationsMatchOriginalPaths(test *testing.T) {
	files := []string{
		"src/app/routes.ts", "src/App/ENTRY.SERVER.tsx", "src/App/library.ts",
		"packages/tool/jest.setup/other/lib/child.ts", "packages/Vitest.global-setup/a/b/c.ts",
		"packages/équipe/src/api/thing.entity.ts", "src/lib/other.ts", "src/lib/name.ts",
		"src/db-migrations-old/api/first.ts", "src/db-migrations-old/api/second.ts",
		"src/static/unused.js", "src/public/worker.ts", "src/bin/run.js", "entry.ts",
	}
	sources := map[string]string{"/proj/package.json": "{}"}
	for _, file := range files {
		sources["/proj/"+file] = "export const value = 1;"
	}
	fileSystem := vfstest.FromMap(sources, true)
	entries := createEntryPoints(entryPointInput{fileSystem: fileSystem, root: "/proj", inventory: append(slices.Clone(files), "package.json"), sourceFiles: files})
	for pass := 0; pass < 2; pass++ {
		for _, file := range files {
			if hasConventionalName(file) != conventionalName.Test(file) {
				test.Errorf("filename classification differs for %q", file)
			}
			tooling := sharedmisc.TestPathKindInProject(fileSystem, "/proj/"+file, nil) != sharedmisc.TestPathNone ||
				conventionalFolder.Test(file) || conventionalName.Test(file) || file == "entry.ts"
			if entries.IsToolingFile(file) != (staticAssetFolder.Test(file) || tooling) {
				test.Errorf("tooling classification differs for %q", file)
			}
			if tooling && !entries.IsExecutableEntryPoint(file) {
				test.Errorf("expected executable tooling for %q", file)
			}
		}
		slices.Reverse(files)
	}
}

func TestNuxtLoadsItsLocalModules(test *testing.T) {
	files := []string{"modules/headers.ts", "modules/reports/index.ts", "modules/reports/runtime/plugin.ts", "src/modules/orders.ts"}
	for manifest, loaded := range map[string][]string{
		`{"name":"site","private":true,"dependencies":{"nuxt":"4"}}`: files[:2],
		`{"name":"site","private":true,"dependencies":{"vue":"3"}}`:  nil,
	} {
		onDisk := map[string]string{"/proj/package.json": manifest}
		for _, file := range files {
			onDisk["/proj/"+file] = "export const value = 1"
		}
		entryPoints := createEntryPoints(entryPointInput{fileSystem: vfstest.FromMap(onDisk, true), root: "/proj",
			inventory: append([]string{"package.json"}, files...), sourceFiles: files})
		for _, file := range files {
			if got, want := entryPoints.IsEntryPoint(file), slices.Contains(loaded, file); got != want {
				test.Errorf("%s with %s: entry point %v, want %v", file, manifest, got, want)
			}
		}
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
	entryPoints := createEntryPoints(entryPointInput{fileSystem: fileSystem, root: "/proj", inventory: files, sourceFiles: []string{"server/run.ts", "src/empty.ts", "src/index.ts", "src/lib/helper.ts"}})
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

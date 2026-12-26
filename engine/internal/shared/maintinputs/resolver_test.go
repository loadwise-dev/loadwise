package maintinputs

import (
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/wrapvfs"
)

func TestResolverTargets(t *testing.T) {
	files := map[string]string{
		"/repo/main.ts":                          "",
		"/repo/lib/index.ts":                     "",
		"/repo/types.d.ts":                       "",
		"/repo/ignored.ts":                       "",
		"/repo/style.css":                        "",
		"/repo/.env":                             "",
		"/repo/node_modules/external/index.d.ts": "",
	}
	resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", []string{"main.ts", "lib/index.ts", "types.d.ts", "../outside.ts"}, []string{"types.d.ts"}, nil)
	for _, test := range []struct {
		from, specifier, want string
		location              model.UnscannedLocation
	}{
		{"main.ts", "./lib", "lib/index.ts", ""},
		{"types.d.ts", "./main.js", "main.ts", ""},
		{"ignored.ts", "./main", "", ""},
		{"main.ts", "./ignored", "", model.UnscannedLocationProject},
		{"main.ts", "./types", "", model.UnscannedLocationProject},
		{"main.ts", "./style.css", "", model.UnscannedLocationProject},
		{"main.ts", "./.env", "", ""},
		{"main.ts", "external", "", model.UnscannedLocationPackage},
		{"main.ts", "./missing", "", ""},
	} {
		var location model.UnscannedLocation
		got, ok := resolver.Resolve(test.specifier, "/repo/"+test.from, nil, func(target model.UnscannedLocation) { location = target })
		if got != test.want || ok != (test.want != "") || location != test.location {
			t.Errorf("%s -> %s: got %q, %v, %q", test.from, test.specifier, got, ok, location)
		}
	}
	if resolver.OptionsFor("/repo/types.d.ts") != nil || resolver.OptionsFor("/outside.ts") != nil || resolver.OptionsFor("/repo/main.ts") == nil {
		t.Fatal("unexpected options scope")
	}
}

func TestResolverConfigScopes(t *testing.T) {
	for _, test := range []struct {
		name   string
		config map[string]string
	}{
		{"local", map[string]string{"/repo/src/tsconfig.json": `{"compilerOptions":{"paths":{"@lib":["./lib.ts"]}}}`}},
		{"ancestor", map[string]string{"/repo/tsconfig.json": `{"compilerOptions":{"paths":{"@lib":["./src/lib.ts"]}}}`, "/repo/src/tsconfig.json": "{}"}},
		{"solution", map[string]string{"/repo/src/tsconfig.json": `{"files":[],"references":[{"path":"./tsconfig.app.json"}]}`, "/repo/src/tsconfig.app.json": `{"files":["main.ts"],"compilerOptions":{"paths":{"@lib":["./lib.ts"]}}}`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.config["/repo/src/main.ts"] = ""
			test.config["/repo/src/lib.ts"] = ""
			resolver := CreateResolver(vfstest.FromMap(test.config, true), "/repo/src", []string{"main.ts", "lib.ts"}, nil, nil)
			if got, ok := resolver.Resolve("@lib", "/repo/src/main.ts", nil, nil); !ok || got != "lib.ts" {
				t.Errorf("alias resolved to %q", got)
			}
		})
	}
}

func TestResolverUsageMode(t *testing.T) {
	source := "import '#api';"
	files := map[string]string{
		"/repo/main.ts":      source,
		"/repo/import.ts":    "",
		"/repo/require.ts":   "",
		"/repo/package.json": `{"imports":{"#api":{"import":"./import.ts","require":"./require.ts"}}}`,
	}
	resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", []string{"main.ts", "import.ts", "require.ts"}, nil, nil)
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/repo/main.ts", Path: "/repo/main.ts"}, source, core.ScriptKindTS)
	usage := file.Statements.Nodes[0].AsImportDeclaration().ModuleSpecifier
	if got, ok := resolver.Resolve("#api", "/repo/main.ts", usage, nil); !ok || got != "import.ts" {
		t.Errorf("expected ESM import, got %q", got)
	}
}

func TestResolverKeepsDefaultsWhenGeneratedConfigDisappears(test *testing.T) {
	const config = "/repo/.nuxt/tsconfig.json"
	files := vfstest.FromMap(map[string]string{config: "{}", "/repo/.nuxt/main.ts": ""}, true)
	readAttempted := false
	fileSystem := wrapvfs.Wrap(files, wrapvfs.Replacements{
		ReadFile: func(filename string) (string, bool) {
			if filename == config {
				readAttempted = true
				return "", false
			}
			return files.ReadFile(filename)
		},
	})
	resolver := CreateResolver(fileSystem, "/repo", []string{".nuxt/main.ts"}, nil, nil)
	options := resolver.OptionsFor("/repo/.nuxt/main.ts")
	if !readAttempted {
		test.Fatal("resolver did not attempt to read the generated config")
	}
	if options == nil || options.Module != core.ModuleKindESNext ||
		options.ModuleResolution != core.ModuleResolutionKindBundler || options.AllowJs != core.TSTrue {
		test.Fatal("expected default options after an unreadable generated config")
	}
}

func TestResolverRejectsInvalidConfig(t *testing.T) {
	files := map[string]string{"/repo/main.ts": "", "/repo/tsconfig.json": `{"compilerOptions":{"strict":"yes"}}`}
	resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", []string{"main.ts"}, nil, nil)
	defer func() {
		failure, ok := recover().(error)
		if !ok || !strings.Contains(failure.Error(), "Invalid compiler configuration /repo/tsconfig.json") {
			t.Errorf("unexpected error: %v", failure)
		}
	}()
	resolver.OptionsFor("/repo/main.ts")
}

// programFS gives the resolver a program to print its notes with.
type programFS struct {
	vfs.FS
	program *rule.Program
}

func (fileSystem programFS) LoadwiseProgram() *rule.Program { return fileSystem.program }

// The note about a base that is not installed is printed even when the config is also invalid.
func TestResolverNotesMissingBaseBeforeAnError(t *testing.T) {
	files := map[string]string{
		"/repo/main.ts":       "",
		"/repo/tsconfig.json": `{"compilerOptions":{"strict":"yes"},"extends":"not-installed/tsconfig.json"}`,
	}
	program := &rule.Program{}
	resolver := CreateResolver(programFS{vfstest.FromMap(files, true), program}, "/repo", []string{"main.ts"}, nil, nil)
	defer func() {
		if failure, ok := recover().(ConfigError); !ok || failure.Message != "Compiler option 'strict' requires a value of type boolean." {
			t.Errorf("unexpected failure %v", failure)
		}
		if program.NoteCount() != 1 {
			t.Errorf("got %d notes", program.NoteCount())
		}
	}()
	resolver.OptionsFor("/repo/main.ts")
}

// An option a newer TypeScript knows is noted, and stops nothing.
func TestResolverIgnoresAnUnknownOption(t *testing.T) {
	files := map[string]string{"/repo/main.ts": "", "/repo/tsconfig.json": `{"compilerOptions":{"newerOption":true}}`}
	program := &rule.Program{}
	resolver := CreateResolver(programFS{vfstest.FromMap(files, true), program}, "/repo", []string{"main.ts"}, nil, nil)
	resolver.OptionsFor("/repo/main.ts")
	if program.NoteCount() != 1 {
		t.Errorf("got %d notes", program.NoteCount())
	}
}

func TestResolverRemovedOptions(test *testing.T) {
	const invalidChoice = "Argument for '--importsNotUsedAsValues' option must be: 'remove', 'preserve', 'error'."
	const invalidType = "Compiler option 'importsNotUsedAsValues' requires a value of type string."
	for _, scenario := range []struct {
		name      string
		option    string
		inherited bool
		wantError string
	}{
		{"jsconfig", `"importsNotUsedAsValues": /* Svelte */ "error"`, false, ""},
		{"remove", `"importsNotUsedAsValues":"remove"`, false, ""},
		{"inherited", `"importsNotUsedAsValues":"PRESERVE"`, true, ""},
		{"unset", `"importsNotUsedAsValues":null`, false, ""},
		{"invalid choice", `"importsNotUsedAsValues":" error "`, false, invalidChoice},
		{"inherited wrong type", `"importsNotUsedAsValues":true`, true, invalidType},
		{"boolean", `"suppressImplicitAnyIndexErrors":true,"noImplicitUseStrict":false,"keyofStringsOnly":true`, true, ""},
		{"string", `"charset":"utf8","out":"bundle.js"`, false, ""},
		{"other case", `"NoStrictGenericChecks":true`, false, ""},
		{"boolean of wrong type", `"suppressExcessPropertyErrors":"yes"`, false, "Compiler option 'suppressExcessPropertyErrors' requires a value of type boolean."},
		{"typo", `"importsNotUsedAsValue":"error"`, false, ""},
		{"unrelated error", `"importsNotUsedAsValues":"error","unknownOption":true`, false, ""},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			const config = "/repo/jsconfig.json"
			files := map[string]string{
				"/repo/main.js": "",
				config:          `{"compilerOptions":{"checkJs":true,` + scenario.option + `}}`,
			}
			if scenario.inherited {
				files["/repo/base.json"] = files[config]
				files[config] = `{"extends":"./base.json"}`
			}
			resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", []string{"main.js"}, nil, nil)
			if scenario.wantError != "" {
				defer func() {
					want := ConfigError{Filename: config, Message: scenario.wantError}
					if failure := recover(); failure != want {
						test.Errorf("got %v, want %s", failure, scenario.wantError)
					}
				}()
			}
			if options := resolver.OptionsFor("/repo/main.js"); options.CheckJs != core.TSTrue {
				test.Error("expected to retain checkJs")
			}
		})
	}
}

func TestResolverPreserveValueImportsKeepsImports(t *testing.T) {
	const option = `{"compilerOptions":{"preserveValueImports":`
	for name, scenario := range map[string]struct {
		own, base string
		want      core.Tristate
	}{
		"own":       {option + `true}}`, `{}`, core.TSTrue},
		"off":       {option + `false}}`, `{}`, core.TSUnknown},
		"inherited": {`{"extends":"./base.json"}`, option + `true}}`, core.TSTrue},
		"overridden": {
			`{"extends":"./base.json",` + option[1:] + `false}}`, option + `true}}`, core.TSUnknown,
		},
	} {
		files := map[string]string{"/repo/main.ts": "", "/repo/tsconfig.json": scenario.own, "/repo/base.json": scenario.base}
		resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", []string{"main.ts"}, nil, nil)
		if got := resolver.OptionsFor("/repo/main.ts").IsolatedModules; got != scenario.want {
			t.Errorf("%s: isolatedModules is %v, want %v", name, got, scenario.want)
		}
	}
}

func TestResolverInheritedBaseURL(t *testing.T) {
	files := map[string]string{
		"/repo/configs/base.json":     `{"compilerOptions":{"baseUrl":"..","paths":{"@core/*":["src/core/*"]}}}`,
		"/repo/tsconfig.json":         `{"extends":"./configs/base.json"}`,
		"/repo/src/entry.ts":          "",
		"/repo/src/core/item.ts":      "",
		"/repo/feature/jsconfig.json": `{}`,
		"/repo/feature/main.js":       "",
		"/repo/other/jsconfig.json":   `{"compilerOptions":{"allowSyntheticDefaultImports":false}}`,
		"/repo/other/main.js":         "",
	}
	resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", []string{"src/entry.ts", "src/core/item.ts", "feature/main.js", "other/main.js"}, nil, nil)
	for _, specifier := range []string{"@core/item", "src/core/item"} {
		if got, ok := resolver.Resolve(specifier, "/repo/src/entry.ts", nil, nil); !ok || got != "src/core/item.ts" {
			t.Errorf("%s resolved to %q", specifier, got)
		}
	}
	if options := resolver.OptionsFor("/repo/src/entry.ts"); options.PathsBasePath != "/repo/configs" || options.Paths.Size() != 1 {
		t.Error("resolution modified public paths")
	}
	if resolver.OptionsFor("/repo/feature/main.js").AllowSyntheticDefaultImports != core.TSTrue || resolver.OptionsFor("/repo/other/main.js").AllowSyntheticDefaultImports != core.TSFalse {
		t.Error("unexpected jsconfig defaults")
	}
}

func TestResolverReportsMalformedConfig(t *testing.T) {
	files := map[string]string{"/repo/main.ts": "", "/repo/tsconfig.json": "{ unfinished"}
	var broken []tsconfig.BrokenConfig
	resolver := CreateResolver(vfstest.FromMap(files, true), "/repo", []string{"main.ts"}, nil,
		func(config tsconfig.BrokenConfig) { broken = append(broken, config) })
	if resolver.OptionsFor("/repo/main.ts") == nil {
		t.Error("a broken config left the file without settings")
	}
	want := []tsconfig.BrokenConfig{{File: filepath.FromSlash("/repo/tsconfig.json"), Message: "'}' expected."}}
	if !slices.Equal(broken, want) {
		t.Errorf("unexpected report: %+v", broken)
	}
}

package tsconfig_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func writeProject(t *testing.T, configs map[string]string) string {
	t.Helper()
	root := t.TempDir()
	configs["main.ts"] = "export const names = [1].map(String); export const wait = new Promise<Map<string, string>>(() => {});\n"
	for name, text := range configs {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return tspath.NormalizeSlashes(root)
}

func parseOwn(t *testing.T, root, config string) *tsconfig.Parsed {
	t.Helper()
	parsed, err := tsconfig.Parse(root+"/"+config, tsconfig.OSHost(root))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func texts(diagnostics []*tsconfig.Diagnostic) string {
	lines := make([]string, len(diagnostics))
	for index, diagnostic := range diagnostics {
		lines[index] = diagnostic.Text
	}
	return strings.Join(lines, "\n")
}

// compile builds the program the way the engine does: the compiler's parse, then Tolerate.
func compile(t *testing.T, root string) (*tsoptions.ParsedCommandLine, []string) {
	t.Helper()
	fileSystem := bundled.WrapFS(osvfs.FS())
	host := compiler.NewCompilerHost(root, fileSystem, bundled.LibPath(), nil, nil)
	config := root + "/tsconfig.json"
	parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(config, &core.CompilerOptions{}, nil, host, nil)
	tsconfig.Tolerate(parsed, config, fileSystem, root)
	program := compiler.NewProgram(compiler.ProgramOptions{Config: parsed, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	var missing []string
	for _, name := range []string{"Promise", "Map", "Array"} {
		symbol := typeChecker.GetGlobalSymbol(name, ast.SymbolFlagsInterface, nil)
		if symbol == nil || name == "Array" && typeChecker.GetPropertyOfType(typeChecker.GetDeclaredTypeOfSymbol(symbol), "map") == nil {
			missing = append(missing, name)
		}
	}
	return parsed, missing
}

func TestUnknownOptionsAndValuesDoNotFailTheConfig(t *testing.T) {
	cases := []struct {
		name, options, note string
		libraries           []string
		target              core.ScriptTarget
	}{
		{name: "option", options: `"noSuchOption": true`, note: "Unknown compiler option 'noSuchOption'. Ignored."},
		{name: "newer target", options: `"target": "ES2026"`, target: core.ScriptTargetESNext,
			note: "Unknown value 'ES2026' for compiler option 'target'. Using 'esnext' instead."},
		{name: "newer year library", options: `"lib": ["es2026"]`, libraries: []string{"lib.esnext.d.ts"},
			note: "Unknown value 'es2026' for compiler option 'lib'. Using 'esnext' instead."},
		{name: "newer library part", options: `"lib": ["es2024", "es2026.intl"]`,
			libraries: []string{"lib.es2024.d.ts", "lib.esnext.intl.d.ts"},
			note:      "Unknown value 'es2026.intl' for compiler option 'lib'. Using 'esnext.intl' instead."},
		{name: "unknown library beside a known one", options: `"lib": ["es2024", "nothing"]`,
			libraries: []string{"lib.es2024.d.ts"}, note: "Unknown value 'nothing' for compiler option 'lib'. Ignored."},
		{name: "only unknown libraries", options: `"lib": ["es2026.nothing"]`,
			note: "Unknown value 'es2026.nothing' for compiler option 'lib'. Ignored."},
		{name: "older unknown target", options: `"target": "es2014"`,
			note: "Unknown value 'es2014' for compiler option 'target'. Ignored."},
		{name: "module", options: `"module": "es2099"`, note: "Unknown value 'es2099' for compiler option 'module'. Ignored."},
		{name: "resolution", options: `"moduleResolution": "newer"`,
			note: "Unknown value 'newer' for compiler option 'moduleResolution'. Ignored."},
		{name: "jsx", options: `"jsx": "newer"`, note: "Unknown value 'newer' for compiler option 'jsx'. Ignored."},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"tsconfig.json": `{"compilerOptions": {` + test.options + `}, "files": ["main.ts"]}`})
			own := parseOwn(t, root, "tsconfig.json")
			if len(own.Errors) != 0 || texts(own.Ignored) != test.note {
				t.Fatalf("errors %q, ignored %q", texts(own.Errors), texts(own.Ignored))
			}
			parsed, missing := compile(t, root)
			options := parsed.CompilerOptions()
			if len(parsed.Errors) != 0 || !slices.Equal(options.Lib, test.libraries) || options.Target != test.target {
				t.Fatalf("%d errors, lib %q, target %v", len(parsed.Errors), options.Lib, options.Target)
			}
			// A part alone brings no base library, as with a known one.
			if len(missing) != 0 {
				t.Fatalf("missing globals %q", missing)
			}
		})
	}
}

func TestIgnoredOptionsComeThroughExtendsAndReferences(t *testing.T) {
	root := writeProject(t, map[string]string{
		"tsconfig.json": `{"files": [], "references": [{"path": "./app"}]}`,
		"base.json":     `{"compilerOptions": {"lib": ["es2026"], "newerOption": true}}`,
		"app/tsconfig.json": `{"extends": "../base.json", "compilerOptions": {"target": "es2027"},
			"files": ["../main.ts"]}`,
	})
	if solution := parseOwn(t, root, "tsconfig.json"); len(solution.Errors)+len(solution.Ignored) != 0 {
		t.Fatalf("solution: %q %q", texts(solution.Errors), texts(solution.Ignored))
	}
	app := parseOwn(t, root, "app/tsconfig.json")
	if len(app.Errors) != 0 || len(app.Ignored) != 3 {
		t.Fatalf("errors %q, ignored %q", texts(app.Errors), texts(app.Ignored))
	}
	for _, ignored := range app.Ignored {
		if inherited := !strings.Contains(ignored.Text, "es2027"); inherited != strings.HasSuffix(ignored.File, "/base.json") {
			t.Fatalf("%q names %q", ignored.Text, ignored.File)
		}
	}
}

func TestConfigErrorsStayErrors(t *testing.T) {
	for name, config := range map[string]string{
		"wrong type":      `{"compilerOptions": {"strict": "yes"}, "files": ["main.ts"]}`,
		"wrong item type": `{"compilerOptions": {"lib": [1]}, "files": ["main.ts"]}`,
		"missing base":    `{"extends": "./none.json", "files": ["main.ts"]}`,
		"missing files":   `{"compilerOptions": {"newerOption": 1}, "files": []}`,
		"watch option":    `{"watchOptions": {"watchFile": "newer"}, "files": ["main.ts"]}`,
		"syntax":          `{"compilerOptions": {`,
	} {
		t.Run(name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"tsconfig.json": config})
			if parsed := parseOwn(t, root, "tsconfig.json"); len(parsed.Errors)+len(parsed.BrokenConfigs()) == 0 {
				t.Fatal("no error")
			}
		})
	}
}

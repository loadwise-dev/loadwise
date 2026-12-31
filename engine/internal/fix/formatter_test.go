package fix

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// A copy of this test program named biome stands in for Biome. It notes each call in the folder it runs in.
func init() {
	if !strings.HasPrefix(filepath.Base(os.Args[0]), "biome") {
		return
	}
	last, isProbe := os.Args[len(os.Args)-1], os.Args[2] == "--reporter=json"
	call := "format\n"
	if isProbe {
		call = "probe\n"
	}
	log, _ := os.OpenFile("calls.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	_, _ = log.WriteString(call)
	_ = log.Close()
	switch {
	case isProbe && last == "slow.ts":
		time.Sleep(20 * time.Second)
		_ = os.WriteFile("probe-finished", nil, 0o644)
	case isProbe && strings.Contains(last, "ignored"):
		_, _ = os.Stdout.WriteString(`{"command":"format","summary":{"changed":0,"unchanged":0,"skipped":1},"diagnostics":[]}`)
	case isProbe:
		_, _ = os.Stdout.WriteString(`{"command":"format","summary":{"changed":1,"unchanged":0,"skipped":0},"diagnostics":[]}`)
	case strings.Contains(last, "invalid.ts"):
		_, _ = os.Stdout.WriteString("export const changed = ;\n")
	default:
		input, _ := io.ReadAll(os.Stdin)
		_, _ = strings.NewReplacer("untouched=1", "untouched = 1", "changed=2", "changed = 2", "upper=2;", "upper =\n  2;").WriteString(os.Stdout, string(input))
	}
	os.Exit(0)
}

func put(t *testing.T, contents string, path ...string) string {
	t.Helper()
	file := filepath.Join(path...)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

func realFolder(t *testing.T) string {
	t.Helper()
	folder, err := fixwrite.RealTarget(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func putBiomeLauncher(t *testing.T, folder string) string {
	return put(t, "", folder, "node_modules", "@biomejs", "biome", "bin", "biome")
}

// installBiome gives the folder this program as its Biome.
func installBiome(t *testing.T, folder string) (executable string) {
	t.Helper()
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no Biome for this system")
	}
	launcher := putBiomeLauncher(t, folder)
	put(t, "{}", folder, "biome.json")
	platform, arch, program := runtime.GOOS, runtime.GOARCH, "biome"
	if platform == "windows" {
		platform, program = "win32", "biome.exe"
	}
	if arch == "amd64" {
		arch = "x64"
	}
	if musl, _ := filepath.Glob("/lib/ld-musl-*"); platform == "linux" && len(musl) > 0 {
		arch += "-musl"
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	executable = put(t, string(contents), folder, "node_modules", "@biomejs", "cli-"+platform+"-"+arch, program)
	if found := biomeExecutable(launcher); found != executable {
		t.Fatalf("found %q", found)
	}
	return executable
}

func callsIn(folder string) string {
	calls, _ := os.ReadFile(filepath.Join(folder, "calls.log"))
	return strings.ReplaceAll(string(calls), "\n", " ")
}

func oneRow(file, before, after string, row int) EditedFile {
	return EditedFile{fixwrite.Edit{File: file, Before: &before, After: &after}, []edit.AppliedHunk{{Key: filepath.Base(file), Row: row, Removed: 1, Added: 1}}}
}

func pointerTo(text string) *string { return &text }

func TestBiome(t *testing.T) {
	root := realFolder(t)
	installBiome(t, root)
	var notes []string
	format := func(update EditedFile) Formatted {
		put(t, *update.Before, update.File)
		formatted, err := ProjectFormatter("", func(note string) { notes = append(notes, note) })(root, []EditedFile{update})
		if err != nil {
			t.Fatal(err)
		}
		return formatted
	}
	changed := "export const changed = 1;\n"
	eligible := oneRow(filepath.Join(root, "eligible.ts"), changed, "export const changed=2;\n", 0)

	t.Setenv(allowBiomeVariable, "")
	if formatted := format(eligible); len(formatted.Texts) != 0 || callsIn(root) != "" || !reflect.DeepEqual(notes, []string{missingFormatterNote}) {
		t.Errorf("before it is allowed: %v, calls %q, notes %q", formatted.Texts, callsIn(root), notes)
	}
	t.Setenv(allowBiomeVariable, "1")
	t.Setenv(biomeBinaryVariable, "elsewhere")
	if formatted := format(eligible); len(formatted.Texts) != 0 || callsIn(root) != "" {
		t.Errorf("a custom executable: %v, calls %q", formatted.Texts, callsIn(root))
	}
	t.Setenv(biomeBinaryVariable, "")
	formatted := format(eligible)
	if text := formatted.Texts[eligible.File]; text != "export const changed = 2;\n" || formatted.Hunks["eligible.ts"].After != "export const changed = 2;" {
		t.Errorf("formatted %q %v", text, formatted.Hunks)
	}
	if textOf(t, root, "eligible.ts") != changed || callsIn(root) != "probe format " {
		t.Errorf("calls %q", callsIn(root))
	}
	for name, update := range map[string]EditedFile{
		"ignored":           oneRow(filepath.Join(root, "ignored.ts"), changed, "export const changed=2;\n", 0),
		"breaks the syntax": oneRow(filepath.Join(root, "invalid.ts"), changed, "export const changed=2;\n", 0),
		"joins the rows of two changes": {fixwrite.Edit{File: filepath.Join(root, "adjacent.ts"), Before: pointerTo("const upper = 1;\n" + changed), After: pointerTo("const upper=2;\nexport const changed=2;\n")},
			[]edit.AppliedHunk{{Key: "upper", Row: 0, Removed: 1, Added: 1}, {Key: "lower", Row: 1, Removed: 1, Added: 1}}},
		"changes other rows": oneRow(filepath.Join(root, "unsafe.ts"), "const untouched=1;\n"+changed, "const untouched=1;\nexport const changed=2;\n", 1),
	} {
		if formatted := format(update); len(formatted.Texts) != 0 {
			t.Errorf("%s: %v", name, formatted.Texts)
		}
	}
	before, after := "const upper = 1;\nconst middle = 3;\nconst lower = 1;\n", "const upper=2;\nconst middle = 3;\nconst lower = 2;\n"
	owners := oneRow(filepath.Join(root, "owners.ts"), before, after, 0)
	owners.Hunks = []edit.AppliedHunk{{Key: "upper", Row: 0, Removed: 1, Added: 1}, {Key: "lower", Row: 2, Removed: 1, Added: 1}}
	if hunks := format(owners).Hunks; hunks["upper"].After != "const upper =\n  2;" || hunks["lower"] != (edit.ShownHunk{Line: 3, Before: "const lower = 1;", After: "const lower = 2;"}) {
		t.Errorf("owners %v", hunks)
	}

	spent, stop := context.WithCancel(context.Background())
	stop()
	before = callsIn(root)
	waiting := formatFile{eligible.File, *eligible.After, []edit.OwnedRange{{Start: 0, End: 1}}}
	if result := projectBiome(root, root).format(spent, waiting); !reflect.DeepEqual(result.steps, []string{waiting.text}) || callsIn(root) != before {
		t.Errorf("after the time ran out: %v, calls %q", result, callsIn(root))
	}

	slow := put(t, "const answer = 42;\n", root, "slow.ts")
	input := formatFile{slow, "const answer = 42;\n", []edit.OwnedRange{{Start: 0, End: 1}}}
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := projectBiome(root, root).format(ctx, input)
	if !reflect.DeepEqual(result.steps, []string{input.text}) || time.Since(started) > 10*time.Second || exists(filepath.Join(root, "probe-finished")) {
		t.Errorf("slow probe %v after %v", result, time.Since(started))
	}
}

func TestBiomeOutsideTheProjectIsNotStarted(t *testing.T) {
	parent := realFolder(t)
	installBiome(t, parent)
	root := filepath.Join(parent, "workspace")
	putBiomeLauncher(t, root)
	put(t, "{}", root, "biome.json")
	text := "const changed=2;\n"
	file := put(t, text, root, "eligible.ts")
	result := projectBiome(root, root).format(context.Background(), formatFile{file, text, []edit.OwnedRange{{Start: 0, End: 1}}})
	if !reflect.DeepEqual(result.steps, []string{text}) || callsIn(root) != "" {
		t.Errorf("%v, calls %q", result, callsIn(root))
	}
	// The project's own package folder can also be a link to that installation.
	platform := filepath.Base(filepath.Dir(biomeExecutable(filepath.Join(root, "node_modules", "@biomejs", "biome", "bin", "biome"))))
	linkFolder(t, filepath.Join(parent, "node_modules", "@biomejs", platform), filepath.Join(root, "node_modules", "@biomejs", platform))
	result = projectBiome(root, root).format(context.Background(), formatFile{file, text, []edit.OwnedRange{{Start: 0, End: 1}}})
	if !reflect.DeepEqual(result.steps, []string{text}) || callsIn(root) != "" {
		t.Errorf("a linked package: %v, calls %q", result, callsIn(root))
	}
}

func TestNearestFormatterWins(t *testing.T) {
	root := realFolder(t)
	app := filepath.Join(root, "packages", "app")
	source := filepath.Join(app, "src")
	rootLauncher := putBiomeLauncher(t, root)
	put(t, "{}", source, "biome.jsonc")
	expect := func(step, boundary string, expected *biomeProject) {
		t.Helper()
		if found := projectBiome(source, boundary); !reflect.DeepEqual(found, expected) {
			t.Errorf("%s: %v", step, found)
		}
	}
	expect("a config below the installation", root, &biomeProject{source, rootLauncher, root})
	expect("an installation above the boundary", app, nil)
	put(t, "{}", root, "node_modules", "prettier", "package.json")
	expect("Prettier beside Biome", root, nil)
	put(t, "{}", root, "biome.json")
	appLauncher := putBiomeLauncher(t, app)
	expect("a nearer Biome", root, &biomeProject{source, appLauncher, root})
	put(t, "{}", app, "node_modules", "prettier", "package.json")
	expect("a nearer Prettier", root, nil)
}

// A small Prettier: it puts spaces around "=" in the whole text and runs a JavaScript config like the real one.
const fakePrettier = `
const fs = require('node:fs');
const path = require('node:path');
const find = (file, name = 'prettier.config.js') => {
  for (let folder = path.dirname(file); ; folder = path.dirname(folder)) {
    const config = path.join(folder, name);
    if (fs.existsSync(config)) return config;
    if (path.dirname(folder) === folder) return null;
  }
};
module.exports = {
  version: '3.0.0',
  resolveConfigFile: async (file) => find(file),
  resolveConfig: async (file, options) => (options.editorconfig && find(file, '.editorconfig') ? { space: '   ' } : find(file) ? require(find(file)) : null),
  getFileInfo: async (file, { ignorePath }) => ({
    ignored: fs.existsSync(ignorePath) && fs.readFileSync(ignorePath, 'utf8').includes(path.basename(file)), inferredParser: 'typescript',
  }),
  format: async (text, { space = ' ' }) => {
    if (text.includes('refuse')) throw new Error('refused');
    return text.replace(/(\w)=(\w)/g, '$1' + space + '=' + space + '$2');
  },
};
`

func TestPrettier(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is not installed")
	}
	const before, after = "const first=1;\nconst second = 1;\n", "const first=1;\nconst second=2;\n"
	const formattedText = "const first=1;\nconst second = 2;\n"
	install := func(t *testing.T, folder string) {
		put(t, `{"name":"prettier","main":"index.cjs"}`, folder, "node_modules", "prettier", "package.json")
		put(t, fakePrettier, folder, "node_modules", "prettier", "index.cjs")
	}
	// Prettier 2 looks for a config by loading each one it finds.
	installVersion2 := func(t *testing.T, folder string) {
		install(t, folder)
		older := strings.NewReplacer("version: '3.0.0'", "version: '2.8.8'", "async (file) => find(file),", "async (file) => (find(file) ? require(find(file)) && find(file) : null),")
		put(t, older.Replace(fakePrettier), folder, "node_modules", "prettier", "index.cjs")
	}
	const loadsMarker = "require('node:fs').writeFileSync(require('node:path').join(__dirname, 'ran'), '');"
	for name, sample := range map[string]struct {
		prepare  func(t *testing.T, outer, root string)
		text     string
		expected string
		notes    []string
	}{
		"only the changed row": {prepare: func(t *testing.T, _, root string) { install(t, root) }, expected: formattedText},
		"a config that prints": {prepare: func(t *testing.T, _, root string) {
			install(t, root)
			put(t, "console.log('hello'); module.exports = { space: '  ' };", root, "prettier.config.js")
		}, expected: "const first=1;\nconst second  =  2;\n"},
		"no formatter": {prepare: func(*testing.T, string, string) {}, notes: []string{missingFormatterNote}},
		"an ignored file": {prepare: func(t *testing.T, _, root string) {
			install(t, root)
			put(t, "a.ts\n", root, ".prettierignore")
		}},
		"text Prettier refuses": {prepare: func(t *testing.T, _, root string) { install(t, root) }, text: "const first=1;\nconst refuse=2;\n"},
		"a Prettier above the project is not loaded": {prepare: func(t *testing.T, outer, _ string) {
			install(t, outer)
			put(t, loadsMarker, outer, "node_modules", "prettier", "index.cjs")
		}, notes: []string{missingFormatterNote}},
		"a config above the project does not run": {prepare: func(t *testing.T, outer, root string) {
			install(t, root)
			put(t, loadsMarker, outer, "prettier.config.js")
		}},
		"an EditorConfig of the project": {prepare: func(t *testing.T, _, root string) {
			install(t, root)
			put(t, "", root, ".editorconfig")
		}, expected: "const first=1;\nconst second   =   2;\n"},
		"an EditorConfig above the project": {prepare: func(t *testing.T, outer, root string) {
			install(t, root)
			put(t, "", outer, ".editorconfig")
		}, expected: formattedText},
		"the Prettier of the repository": {prepare: func(t *testing.T, outer, _ string) {
			put(t, "ref: refs/heads/main\n", outer, ".git", "HEAD")
			install(t, outer)
		}, expected: formattedText},
		"a file the repository ignores": {prepare: func(t *testing.T, outer, _ string) {
			put(t, "ref: refs/heads/main\n", outer, ".git", "HEAD")
			install(t, outer)
			put(t, "project/a.ts\n", outer, ".prettierignore")
		}},
		"an ignore file above the project": {prepare: func(t *testing.T, outer, root string) {
			install(t, root)
			put(t, "project/a.ts\n", outer, ".prettierignore")
		}, expected: formattedText},
		"a linked Prettier from outside the project": {prepare: func(t *testing.T, outer, root string) {
			install(t, outer)
			put(t, loadsMarker, outer, "node_modules", "prettier", "index.cjs")
			linkFolder(t, filepath.Join(outer, "node_modules"), filepath.Join(root, "node_modules"))
		}, notes: []string{missingFormatterNote}},
		"a config linked from outside the project": {prepare: func(t *testing.T, outer, root string) {
			install(t, root)
			config := put(t, loadsMarker, outer, "shared", "config.js")
			if err := os.Symlink(config, filepath.Join(root, "prettier.config.js")); err != nil {
				t.Skip("no file links:", err)
			}
		}},
		"Prettier 2": {prepare: func(t *testing.T, _, root string) { installVersion2(t, root) }, expected: formattedText},
		"Prettier 2 below a config outside": {prepare: func(t *testing.T, outer, root string) {
			installVersion2(t, root)
			put(t, loadsMarker, outer, "prettier.config.js")
		}},
		// Its search passes over an empty config, so one inside the project does not stop it.
		"Prettier 2 with an empty config below a config outside": {prepare: func(t *testing.T, outer, root string) {
			installVersion2(t, root)
			put(t, "", root, ".prettierrc")
			put(t, loadsMarker, outer, "prettier.config.js")
		}},
		"a broken Prettier": {prepare: func(t *testing.T, _, root string) {
			install(t, root)
			put(t, "process.exit(3);", root, "node_modules", "prettier", "index.cjs")
		}, notes: []string{"Could not format applied fixes: Prettier stopped before it finished"}},
	} {
		t.Run(name, func(t *testing.T) {
			outer := realFolder(t)
			root := filepath.Join(outer, "project")
			text := sample.text
			if text == "" {
				text = after
			}
			file := put(t, before, root, "a.ts")
			sample.prepare(t, outer, root)
			var notes []string
			formatted, err := ProjectFormatter(node, func(note string) { notes = append(notes, note) })(root, []EditedFile{oneRow(file, before, text, 1)})
			if err != nil {
				t.Fatal(err)
			}
			if formatted.Texts[file] != sample.expected || !reflect.DeepEqual(notes, sample.notes) {
				t.Errorf("%q, notes %q", formatted.Texts[file], notes)
			}
			for _, marker := range []string{filepath.Join(outer, "ran"), filepath.Join(outer, "node_modules", "prettier", "ran"), filepath.Join(outer, "shared", "ran")} {
				if exists(marker) {
					t.Errorf("code outside the project ran: %s", marker)
				}
			}
		})
	}
}

func TestFileStyle(t *testing.T) {
	for name, sample := range map[string]struct{ before, written, expected string }{
		"no semicolons and single quotes": {
			"import a from 'a'\nimport b from 'b'\nimport c from 'c'\nrun('x')\n", "run(\"y\");", "run('y')"},
		"a semicolon that separates stays": {
			"const a = 1\nconst b = 2\nconst c = 3\nrun(4)\n", "run(5);\n[1].map(run);", "run(5);\n[1].map(run)"},
		"semicolons are added": {
			"const a = 1;\nconst b = 2;\nconst c = 3;\nrun(4);\n", "run(5)", "run(5);"},
		"tabs": {
			"function a() {\n\tone();\n\ttwo();\n\tthree();\n}\nrun(4);\n", "if (a) {\n  run(4);\n}", "if (a) {\n\trun(4);\n}"},
		"a template keeps its rows": {
			"function a() {\n\tone();\n\ttwo();\n\tthree();\n}\nrun(4);\n", "if (a) {\n  run(`\n  x`);\n}", "if (a) {\n\trun(`\n  x`);\n}"},
		"a string holding a quote keeps its own": {
			"run('a');\nrun('b');\nrun('c');\nrun(4);\n", `run("it's");`, `run("it's");`},
		"too few samples": {"const a = 1\nrun(4)\n", "run(5);", "run(5);"},
	} {
		t.Run(name, func(t *testing.T) {
			rows := edit.SplitRows(sample.before)
			row := len(rows) - 2
			head := strings.Join(rows[:row], "\n") + "\n"
			region := edit.StyleRegion{Start: row, End: row + strings.Count(sample.written, "\n") + 1, BeforeRows: rows[row : row+1]}
			for _, lineEnd := range []string{"\n", "\r\n"} {
				withEnds := func(text string) string { return strings.ReplaceAll(text, "\n", lineEnd) }
				styled, err := inFileStyle(styledFile{"a.ts", withEnds(head + sample.written + "\n"), []edit.StyleRegion{region}})
				if expected := withEnds(head + sample.expected + "\n"); err != nil || styled != expected {
					t.Errorf("%q, expected %q (%v)", styled, expected, err)
				}
			}
		})
	}
}

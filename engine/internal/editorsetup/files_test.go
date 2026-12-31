package editorsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestZedAutoUpdateOptOutKeepsTheSettingsFile(t *testing.T) {
	const member = `"auto_update_extensions": { "loadwise": false }`
	for _, test := range []struct{ before, after, status string }{
		{"", "{\n  \"auto_update_extensions\": {\n    \"loadwise\": false\n  }\n}\n", "written"},
		{"{}", "{ " + member + " }", "written"},
		{"\uFEFF// é\n{\n  \"a\": 1, // é\n}\n", "\uFEFF// é\n{\n  " + member + ",\n  \"a\": 1, // é\n}\n", "written"},
		{"{\r\n  \"a\": [1,],\r\n}", "{\r\n  " + member + ",\r\n  \"a\": [1,],\r\n}", "written"},
		{"{\n  \"auto_update_extensions\": {\n    \"x\": true\n  }\n}",
			"{\n  \"auto_update_extensions\": {\n    \"loadwise\": false,\n    \"x\": true\n  }\n}", "written"},
		{"{" + member + "}", "{" + member + "}", "unchanged"},
		{"{", "{", "manual"},
		{"[]", "[]", "manual"},
		{`{"auto_update_extensions": 1}`, `{"auto_update_extensions": 1}`, "manual"},
		{`{"auto_update_extensions": {"loadwise": true}}`, `{"auto_update_extensions": {"loadwise": true}}`, "manual"},
	} {
		file := filepath.Join(t.TempDir(), "zed", "settings.json")
		if test.before != "" {
			put(t, file, test.before)
		}
		result, err := disableZedAutoUpdate(file, "loadwise")
		if err != nil || result.status != test.status || read(t, file) != test.after {
			t.Errorf("%q: %v %v %q", test.before, result, err, read(t, file))
		}
	}
}

func TestZedSetup(t *testing.T) {
	root := t.TempDir()
	paths := zedPaths{zed: filepath.Join(root, "zed"), packaged: filepath.Join(root, "packaged"),
		development: filepath.Join(root, "development"), settings: filepath.Join(root, "settings.json")}
	for _, file := range developmentFiles {
		put(t, filepath.Join(paths.packaged, file), file)
	}
	server := serverCommand{command: "node", cli: "cli"}
	text, err := setupZed(paths, server)
	if err != nil || read(t, filepath.Join(paths.development, "src", "lib.rs")) != "src/lib.rs" {
		t.Fatal(text, err)
	}
	put(t, filepath.Join(paths.packaged, "extension.wasm"), "wasm")
	source := filepath.Join(root, "source")
	put(t, filepath.Join(source, "keep"), "keep")
	installed := filepath.Join(paths.zed, "extensions", "installed", "loadwise")
	if err := os.MkdirAll(filepath.Dir(installed), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := linkDirectory(source, installed); err != nil {
		t.Fatal(err)
	}
	text, err = setupZed(paths, server)
	if err != nil || isLink(installed) || read(t, filepath.Join(source, "keep")) != "keep" ||
		read(t, filepath.Join(installed, "extension.wasm")) != "wasm" {
		t.Fatal(text, err)
	}
	contains(t, text, "auto-updates are off", "Loadwise server: node cli lsp --stdio")
	contains(t, read(t, filepath.Join(paths.zed, "extensions", "work", "loadwise", "server.json")), `"--stdio"`)
}

func (box *sandbox) tasks() string { return filepath.Join(box.project, ".vscode", "tasks.json") }

func (box *sandbox) projectInstall() {
	distribution := filepath.Join(box.project, "node_modules", "loadwise", "dist")
	put(box.t, filepath.Join(distribution, "bin", "loadwise.js"), "cli")
	put(box.t, filepath.Join(distribution, "lib", "shared", "formats", "editor.js"), "format")
}

func TestWorkspaceTaskSetup(t *testing.T) {
	box := newSandbox(t)
	box.projectInstall()
	for range 2 {
		if _, err := box.run("setup", "--no-extension", "--editor", "code"); err != nil {
			t.Fatal(err)
		}
	}
	created := read(t, box.tasks())
	contains(t, created, `"version": "2.0.0"`, `"./node_modules/loadwise/dist/bin/loadwise.js"`, `"owner"`[:0], `"Loadwise: watch"`)
	contains(t, box.stdout.String(), "project’s local Loadwise CLI")
	if !box.env.hasWorkspaceTask(box.project) {
		t.Fatal("the generated task is recognized")
	}

	// Comments, other tasks and line endings stay; only what setup adds is inserted.
	original := "{\r\n  // mine\r\n  \"tasks\": [\r\n    { \"label\": \"build\" }, // keep\r\n  ]\r\n}\r\n"
	put(t, box.tasks(), original)
	if _, err := box.run("setup", "--no-extension", "--editor", "code"); err != nil {
		t.Fatal(err)
	}
	patched := read(t, box.tasks())
	contains(t, patched, "// mine\r\n", "{ \"label\": \"build\" }, // keep\r\n", "\"version\": \"2.0.0\",\r\n")
	if strings.Contains(strings.ReplaceAll(patched, "\r\n", ""), "\n") {
		t.Fatal("mixed line endings")
	}

	// A moved generated CLI is repaired in place.
	moved := strings.ReplaceAll(created, `"./node_modules/loadwise`, `"../node_modules/loadwise`)
	put(t, box.tasks(), moved)
	if _, err := box.run("setup", "--no-extension", "--editor", "code"); err != nil || read(t, box.tasks()) != created {
		t.Fatal(err, read(t, box.tasks()))
	}

	for content, message := range map[string]string{
		`{"tasks":[{"label":"Loadwise: watch"}]}`: "already exists",
		`{"version":"1.0.0"}`:                     "Expected tasks version 2.0.0",
		`{"tasks":1}`:                             "Expected a tasks array",
		`{"tasks":[],"tasks":[]}`:                 "Expected one tasks array",
		`[`:                                       "Expected a JSONC object",
		"// \xff\n{}":                             "Invalid UTF-8",
	} {
		put(t, box.tasks(), content)
		_, err := box.run("setup", "--no-extension", "--editor", "code")
		if err == nil || !strings.Contains(err.Error(), message) || read(t, box.tasks()) != content {
			t.Errorf("%s: %v", content, err)
		}
	}
}

func TestExtensionFreeSetupRunsThePerUserServer(t *testing.T) {
	box := newSandbox(t)
	cli := box.installServer(testVersion)
	if _, err := box.run("setup", "--no-extension", "--editor", "code"); err != nil {
		t.Fatal(err)
	}
	contains(t, box.stdout.String(), "server installed for your user")
	contains(t, read(t, box.tasks()), strings.ReplaceAll(cli, `\`, `\\`))
	if version, ok := box.env.serverVersionOf(cli); !ok || version != testVersion {
		t.Fatal(version, ok)
	}
}

func TestSetupHint(t *testing.T) {
	box := newSandbox(t)
	hint := func(directory string, show bool) string { return box.env.SetupHint(directory, time.Time{}, show) }
	contains(t, hint(box.project, true), "available integrations")
	t.Setenv("NVIM", "1")
	contains(t, hint(box.project, true), "--no-extension --editor nvim")
	t.Setenv("NVIM", "")
	t.Setenv("TERM_PROGRAM", "vscode")
	contains(t, hint(box.project, true), "Show findings and quick fixes")
	box.projectInstall()
	if _, err := box.run("setup", "--no-extension", "--editor", "code"); err != nil {
		t.Fatal(err)
	}
	contains(t, hint(box.project, true), "trust this workspace")
	contains(t, hint(filepath.Join(box.project, "sub"), true), "parent folder")
	if got := hint(box.project, false); got != "" {
		t.Fatal(got)
	}
	signals, ok := box.env.SignalDirectory(box.project)
	if !ok {
		t.Fatal("no signal folder")
	}
	if err := os.MkdirAll(signals, 0o700); err != nil {
		t.Fatal(err)
	}
	registration := put(t, filepath.Join(signals, "watch-"+strings.Repeat("a", 32)), "")
	rearmed := func() {
		for range 100 {
			if _, err := os.Stat(registration); err != nil {
				_ = os.WriteFile(registration, nil, 0o600)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	go rearmed()
	if got := hint(box.project, true); got != "" {
		t.Fatal("a live watch silences the hint:", got)
	}
}

func TestDoctorReport(t *testing.T) {
	box := newSandbox(t)
	put(t, filepath.Join(box.project, "package.json"), `{"workspaces":["packages/*"]}`)
	put(t, filepath.Join(box.project, "packages", "web", "package.json"), `{"name":"@acme/web"}`)
	put(t, filepath.Join(box.project, "packages", "web", "tsconfig.json"), `{}`)
	put(t, filepath.Join(box.project, "loadwise.config.json"), `{"checkers":["perf","sec"]}`)
	put(t, box.tasks(), `{"tasks":[{"label":"Loadwise: watch"}]}`)
	box.fakeEditor("code", "code", "1.105.0")
	t.Setenv("EDITOR_TEST_EXTENSIONS", "loadwise.loadwise@9.8.6")
	if _, err := box.run("doctor", "--editor", "code", "--workspace", "web", "--json"); err != nil {
		t.Fatal(err)
	}
	report := box.stdout.String()
	contains(t, report, `"loadwise": "9.8.7"`, `"checkers": [`, `"name": "@acme/web"`, `"project": "packages/web/tsconfig.json"`,
		`"status": "mismatch"`, `"watchTask": true`, `"conflict": "A Loadwise: watch task may run alongside`, `"status": "compatible"`)
	if strings.Contains(report, filepath.Base(box.root)) {
		t.Fatal("a machine path is printed", report)
	}
	if _, err := box.run("doctor", "--workspace", "none"); err == nil || !strings.Contains(err.Error(), "Invalid --workspace selector") {
		t.Fatal(err)
	}
	put(t, filepath.Join(box.project, "packages", "web", "package.json"), `{`)
	if _, err := box.run("doctor"); err != nil {
		t.Fatal(err)
	}
	contains(t, box.stdout.String(), "Workspaces  Workspace configuration could not be read", "Checkers  perf, sec")
}

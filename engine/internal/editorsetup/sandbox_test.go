package editorsetup

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testVersion = "9.8.7"

// TestMain doubles as the fake editor: a copy of the test binary records its arguments and answers like an editor CLI.
// No test starts a real editor.
func TestMain(main *testing.M) {
	if len(os.Args) > 1 && filepath.Base(os.Args[1]) == "npm-cli.js" {
		os.Exit(fakeNpm(os.Args[2:]))
	}
	if log := os.Getenv("EDITOR_TEST_LOG"); log != "" && len(os.Args) > 1 && strings.HasSuffix(os.Args[1], "cli.js") {
		file, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			os.Exit(3)
		}
		_, _ = file.WriteString(strings.Join(os.Args[2:], "|") + "\n")
		_ = file.Close()
		if len(os.Args) > 2 && os.Args[2] == "--version" {
			_, _ = os.Stdout.Write(must(os.ReadFile(log + ".version")))
		}
		if len(os.Args) > 2 && os.Args[2] == "--list-extensions" {
			_, _ = os.Stdout.WriteString(strings.ReplaceAll(os.Getenv("EDITOR_TEST_EXTENSIONS"), ",", "\n"))
		}
		os.Exit(0)
	}
	os.Exit(main.Run())
}

// must is content, or nothing when the sandbox wrote none.
func must(content []byte, _ error) []byte { return content }

// fakeNpm installs a server into --prefix the way npm would, or fails when the sandbox asks it to.
func fakeNpm(args []string) int {
	if os.Getenv("HTTPS_PROXY") != "http://proxy.invalid" || os.Getenv("DATABASE_URL") != "" {
		_, _ = os.Stderr.WriteString("wrong environment")
		return 1
	}
	if os.Getenv("NODE_ENV") == "stall" {
		time.Sleep(time.Minute)
	}
	if os.Getenv("NODE_ENV") == "fail" {
		_, _ = os.Stderr.WriteString("registry down")
		return 1
	}
	installed := filepath.Join(args[2], serverPackage)
	for file, content := range map[string]string{
		"package.json":         `{"name":"loadwise","version":"` + testVersion + `"}`,
		"dist/bin/loadwise.js": "cli", "dist/bin/go-check.js": "server",
		"engine/bin/" + engineExecutable(): "engine",
	} {
		target := filepath.Join(installed, filepath.FromSlash(file))
		if os.MkdirAll(filepath.Dir(target), 0o777) != nil || os.WriteFile(target, []byte(content), 0o644) != nil {
			return 1
		}
	}
	return 0
}

type sandbox struct {
	t                        *testing.T
	root, home, bin, project string
	env                      *Env
	stdout, stderr           *bytes.Buffer
}

func put(t *testing.T, file, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

func read(t *testing.T, file string) string {
	t.Helper()
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// newSandbox points every folder setup writes to, and PATH, at folders of the test.
func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	root, err := realpath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	box := &sandbox{t: t, root: root, home: filepath.Join(root, "home"), bin: filepath.Join(root, "bin"),
		project: filepath.Join(root, "project"), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	for _, folder := range []string{box.home, box.bin, box.project} {
		if err := os.MkdirAll(folder, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]string{"HOME": box.home, "USERPROFILE": box.home,
		"APPDATA": filepath.Join(box.home, "roaming"), "LOCALAPPDATA": filepath.Join(box.home, "local"),
		"XDG_CONFIG_HOME": filepath.Join(box.home, "config"), "XDG_DATA_HOME": filepath.Join(box.home, "data"),
		"ProgramFiles": filepath.Join(box.root, "programs"), "ProgramFiles(x86)": filepath.Join(box.root, "programs86"),
		"PATH": box.bin, "TEMP": filepath.Join(root, "temp"), "TMP": filepath.Join(root, "temp"),
		"TMPDIR": filepath.Join(root, "temp")} {
		t.Setenv(name, value)
	}
	for _, name := range []string{"TERM_PROGRAM", "VSCODE_GIT_ASKPASS_NODE", "VSCODE_GIT_ASKPASS_MAIN",
		"__CFBundleIdentifier", "NVIM", "VIM_TERMINAL", "INSIDE_EMACS", "TERMINAL_EMULATOR", "NVIM_APPNAME",
		"npm_execpath", "FLATPAK_XDG_CONFIG_HOME", "FLATPAK_XDG_DATA_HOME", "LOADWISE_ENGINE_BINARY"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	if err := os.MkdirAll(filepath.Join(root, "temp"), 0o777); err != nil {
		t.Fatal(err)
	}
	package_ := filepath.Join(root, "package")
	put(t, filepath.Join(package_, "package.json"), `{"name":"loadwise","version":"`+testVersion+`","engines":{"node":">=22.0.0"}}`)
	box.env = &Env{Cwd: box.project, PackageRoot: package_, NodePath: filepath.Join(box.bin, "node"), NodeVersion: "24.1.0",
		Stdin: strings.NewReader(""), Stdout: box.stdout, Stderr: box.stderr,
		SignalDirectory: func(directory string) (string, bool) {
			return filepath.Join(root, "signals", digest(directory)[:16]), true
		},
		RegisteredSignals: func(directory string) []string {
			found, _ := filepath.Glob(filepath.Join(directory, "watch-*"))
			return found
		}}
	return box
}

// installServer fakes a usable per-user install, so no test runs npm.
func (box *sandbox) installServer(version string) string {
	box.t.Helper()
	destination := filepath.Join(editorDataDirectory(), "servers", version+"-"+nodePlatform()+"-"+nodeArch())
	installed := filepath.Join(destination, serverPackage)
	put(box.t, filepath.Join(installed, "package.json"), `{"name":"loadwise","version":"`+version+`"}`)
	put(box.t, filepath.Join(installed, "dist", "bin", "go-check.js"), "server")
	put(box.t, filepath.Join(installed, "engine", "bin", engineExecutable()), "engine")
	return put(box.t, filepath.Join(destination, serverCli), "cli")
}

// fakeEditor installs a launcher of the product whose executable is a copy of this test binary.
func (box *sandbox) fakeEditor(name, applicationName, api string) string {
	box.t.Helper()
	known, _ := productNamed(name)
	install := filepath.Join(box.root, "editors", name)
	log := filepath.Join(box.root, name+".log")
	box.t.Setenv("EDITOR_TEST_LOG", log)
	self, err := os.Executable()
	if err != nil {
		box.t.Fatal(err)
	}
	bin := filepath.Join(install, "bin")
	metadata := `{"applicationName":"` + applicationName + `","version":"` + api + `","vscodeVersion":"` + api + `"}`
	if runtime.GOOS == "windows" {
		content := read(box.t, self)
		put(box.t, filepath.Join(install, known.exes[0]), content)
		put(box.t, filepath.Join(install, "resources", "app", "out", "cli.js"), "cli")
		put(box.t, filepath.Join(install, "resources", "app", "product.json"), metadata)
		put(box.t, filepath.Join(bin, known.commands[0]+".cmd"),
			"@echo off\r\n\"%~dp0..\\"+known.exes[0]+"\" \"%~dp0..\\resources\\app\\out\\cli.js\" %*\r\n")
	} else {
		bin = filepath.Join(install, "resources", "app", "bin")
		put(box.t, filepath.Join(install, "resources", "app", "product.json"), metadata)
		put(box.t, filepath.Join(bin, known.commands[0]), "#!/bin/sh\nexec '"+self+"' cli.js \"$@\"\n")
	}
	box.t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func (box *sandbox) run(args ...string) (int, error) {
	box.stdout.Reset()
	box.stderr.Reset()
	return box.env.Run(args)
}

func contains(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, part := range wanted {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in:\n%s", part, text)
		}
	}
}

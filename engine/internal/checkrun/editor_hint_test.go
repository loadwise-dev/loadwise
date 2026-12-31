package checkrun

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

const generalHint = "For editor diagnostics, see the available integrations: npx loadwise editor setup --help\n"

// A check on a fake terminal: the engine words the hint, with the reference's text, and asks the launcher for nothing.
func TestCheckPrintsTheEditorHintOnATerminal(t *testing.T) {
	root := hintProject(t)
	context := &Context{Options: Options{StdoutTTY: true, StderrTTY: true}, Getenv: func(string) string { return "" }}
	if !context.offersEditorSetup() {
		t.Fatal("a terminal check offers the hint")
	}
	request := filepath.Join(root, "request.json")
	variables := map[string]string{launcherRequestVariable: request, "LOADWISE_PACKAGE_ROOT": root, "TEMP": root, "TMPDIR": root}
	printed := stderrOf(t, func() {
		LauncherRequest{EditorHint: &EditorHint{Directory: root, ShowSetup: true}}.Send(func(name string) string { return variables[name] })
	})
	if printed != generalHint {
		t.Fatal(printed)
	}
	if _, err := os.Stat(request); !os.IsNotExist(err) {
		t.Fatal("the hint asked something of the launcher", err)
	}
}

// hintProject is a package root in a home folder and a terminal that name no editor.
func hintProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_DATA_HOME", "TEMP", "TMP", "TMPDIR"} {
		t.Setenv(name, root)
	}
	for _, name := range []string{"CI", "NVIM", "VIM_TERMINAL", "INSIDE_EMACS", "TERMINAL_EMULATOR", "TERM_PROGRAM",
		"VSCODE_GIT_ASKPASS_NODE", "VSCODE_GIT_ASKPASS_MAIN", "__CFBundleIdentifier"} {
		t.Setenv(name, "")
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"loadwise","version":"1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func stderrOf(t *testing.T, print func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = writer
	print()
	os.Stderr = stderr
	_ = writer.Close()
	printed, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(printed)
}

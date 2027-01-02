package tui

// The programs the browser starts besides the engine: the editor and the clipboard.

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func editorURIScheme(getenv func(string) string) string {
	hint := strings.ToLower(strings.Join([]string{getenv("VSCODE_GIT_ASKPASS_NODE"), getenv("VSCODE_GIT_ASKPASS_MAIN"),
		getenv("VSCODE_CLI"), getenv("TERM_PROGRAM")}, " "))
	for _, scheme := range []string{"vscodium", "cursor", "windsurf"} {
		if strings.Contains(hint, scheme) {
			return scheme
		}
	}
	return "vscode"
}

func isDriveName(part string) bool {
	return len(part) == 2 && part[1] == ':' && (part[0]|0x20) >= 'a' && (part[0]|0x20) <= 'z'
}

func editorURI(path string, line, column *float64, getenv func(string) string, windows bool) string {
	slashed := path
	if windows {
		slashed = strings.ReplaceAll(path, `\`, "/")
	}
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	parts := strings.Split(slashed, "/")
	for index, part := range parts {
		if index != 1 || !isDriveName(part) {
			parts[index] = jskit.EncodeURIComponent(part)
		}
	}
	uri := editorURIScheme(getenv) + "://file" + strings.Join(parts, "/")
	if line != nil {
		uri += ":" + formatNumber(*line)
		if column != nil {
			uri += ":" + formatNumber(*column)
		}
	}
	return uri
}

func system32(program string) string {
	root, set := os.LookupEnv("SystemRoot")
	if !set {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", program)
}

func editorCommand(uri string) []string {
	switch runtime.GOOS {
	case "windows":
		return []string{system32("rundll32.exe"), "url.dll,FileProtocolHandler", uri}
	case "darwin":
		return []string{"/usr/bin/open", uri}
	}
	return []string{checkrun.XdgOpen(os.Getenv("PATH")), uri}
}

func openInEditor(path string, line, column *float64) bool {
	argv := editorCommand(editorURI(path, line, column, os.Getenv, isWindows))
	command := exec.Command(argv[0], argv[1:]...)
	detach(command)
	return command.Run() == nil
}

func clipboardCommands() [][]string {
	switch runtime.GOOS {
	case "windows":
		return [][]string{{system32("clip.exe")}}
	case "darwin":
		return [][]string{{"/usr/bin/pbcopy"}}
	}
	return [][]string{{"/usr/bin/wl-copy"}, {"/usr/bin/xclip", "-selection", "clipboard"}}
}

func copyToClipboard(text string) bool { return copyThrough(clipboardCommands(), text) }

// copyThrough hands text to the first of the programs that takes it.
func copyThrough(commands [][]string, text string) bool {
	for _, argv := range commands {
		command := exec.Command(argv[0], argv[1:]...)
		command.Stdin = strings.NewReader(text)
		if command.Run() == nil {
			return true
		}
	}
	return false
}

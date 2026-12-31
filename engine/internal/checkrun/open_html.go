package checkrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

var openBrowserFunc = defaultOpenBrowser

func defaultOpenBrowser(file string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		systemRoot := os.Getenv("SystemRoot")
		if systemRoot == "" {
			systemRoot = `C:\Windows`
		}
		cmd = exec.Command(filepath.Join(systemRoot, "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", file)
	case "darwin":
		cmd = exec.Command("/usr/bin/open", file)
	default:
		cmd = exec.Command(xdgOpen(os.Getenv("PATH")), file)
	}
	return cmd.Start()
}

// xdgOpen finds the xdg-open program: NixOS, Guix and the BSDs keep it outside /usr/bin. Relative entries of the search
// path and the package binaries npm adds to it could be the checked project's own.
func xdgOpen(searchPath string) string {
	for _, directory := range filepath.SplitList(searchPath) {
		if !filepath.IsAbs(directory) || slices.Contains(strings.Split(filepath.ToSlash(directory), "/"), "node_modules") {
			continue
		}
		if program, err := observed.LookPath(filepath.Join(directory, "xdg-open")); err == nil {
			return program
		}
	}
	return "/usr/bin/xdg-open"
}

func openHTMLReportOutput(stdout string, notes *strings.Builder) string {
	file, openErr := writeAndOpenHTMLReport(stdout)
	if openErr == nil {
		return "Opened HTML report: " + file + "\n"
	}
	if file != "" {
		notes.WriteString("Note: saved HTML report to " + file + " but could not open browser: " + openErr.Error() + "\n")
		return "Saved HTML report: " + file + "\n"
	}
	notes.WriteString("Note: could not write HTML report: " + openErr.Error() + "\n")
	return stdout
}

func writeAndOpenHTMLReport(html string) (string, error) {
	f, err := os.CreateTemp("", "loadwise-report-*.html")
	if err != nil {
		return "", err
	}
	file := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(file)
		return "", err
	}
	if _, err := f.WriteString(html); err != nil {
		_ = f.Close()
		_ = os.Remove(file)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(file)
		return "", err
	}
	if err := openBrowserFunc(file); err != nil {
		return file, err
	}
	return file, nil
}

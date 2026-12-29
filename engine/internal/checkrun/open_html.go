package checkrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
		cmd = exec.Command("/usr/bin/xdg-open", file)
	}
	return cmd.Start()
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

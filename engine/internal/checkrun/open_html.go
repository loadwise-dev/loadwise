package checkrun

import (
	"os"
	"os/exec"
	"runtime"
)

var openBrowserFunc = defaultOpenBrowser

func defaultOpenBrowser(file string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", file)
	case "darwin":
		cmd = exec.Command("open", file)
	default:
		cmd = exec.Command("xdg-open", file)
	}
	return cmd.Start()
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

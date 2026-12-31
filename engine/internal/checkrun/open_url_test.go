package checkrun

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A bare program name would be looked up in the checked project's folder first.
func TestWindowsBrowserLauncherIsTheOneOfTheSystemFolder(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("rundll32 is the Windows launcher")
	}
	// An empty system folder starts nothing, and the failure names the program that was tried.
	systemRoot := t.TempDir()
	t.Setenv("SystemRoot", systemRoot)
	err := defaultOpenBrowser("https://example.invalid/")
	want := filepath.Join(systemRoot, "System32", "rundll32.exe")
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want one naming %s", err, want)
	}
}

package system

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// HideWindow keeps a console program from opening a window of its own on Windows.
func HideWindow(command *exec.Cmd) { command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

func cleanupGit(command *exec.Cmd, started time.Time) {
	root, ok := GitRootFromExecutable(command.Path)
	if !ok {
		return
	}
	const cleanupTimeout = 20 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	script := BuildCleanupScript(command.Process.Pid, started, time.Now(), root)
	windows := os.Getenv("SystemRoot")
	if windows == "" {
		windows = "C:\\Windows"
	}
	powershell := filepath.Join(windows, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cleanup := exec.CommandContext(ctx, powershell, "-NoProfile", "-NonInteractive", "-Command", script)
	HideWindow(cleanup)
	cleanup.Env = gitEnvironment("", false)
	_ = cleanup.Run()
}

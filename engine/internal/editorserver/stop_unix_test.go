//go:build !windows

package editorserver

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsonrpc"
)

// servedEditor is a server in a process of its own whose checker hangs.
type servedEditor struct {
	command *exec.Cmd
	client  *testClient
	stdin   io.Closer
	stdout  io.Closer
	exited  chan struct{}
	checker int
}

func serveHangingChecker(t *testing.T) *servedEditor {
	t.Helper()
	root, home := t.TempDir(), t.TempDir()
	for _, name := range []string{"HOME", "XDG_CACHE_HOME"} {
		t.Setenv(name, home)
	}
	writeFiles(t, root, map[string]string{"app.ts": "run();\n"})
	pidFile := filepath.Join(home, "checker.pid")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable)
	command.Env = append(os.Environ(), helperVariable+"=serve", checkerPidVariable+"="+pidFile)
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, serverOutput, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stdout = serverOutput
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	_ = serverOutput.Close()
	made := &servedEditor{command: command, stdin: stdin, stdout: stdout, exited: make(chan struct{}),
		client: &testClient{t: t, writer: jsonrpc.NewWriter(stdin)}}
	go func() { _ = command.Wait(); close(made.exited) }()
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = stdout.Close()
		if made.checker != 0 {
			_ = syscall.Kill(-made.checker, syscall.SIGKILL)
		}
	})
	made.client.send(map[string]any{"id": 1, "method": "initialize",
		"params": map[string]any{"rootUri": fileURI(root), "capabilities": map[string]any{}}})
	made.client.notify("initialized", map[string]any{})
	waitFor(t, "the checker to start", func() bool {
		written, _ := os.ReadFile(pidFile)
		made.checker, _ = strconv.Atoi(string(written))
		return made.checker != 0
	})
	return made
}

func (e *servedEditor) endsWithItsChecker(t *testing.T) {
	t.Helper()
	select {
	case <-e.exited:
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not exit")
	}
	if code := e.command.ProcessState.ExitCode(); code != 1 {
		t.Errorf("exit %s", e.command.ProcessState)
	}
	waitFor(t, "the checker to end", func() bool { return errors.Is(syscall.Kill(e.checker, 0), syscall.ESRCH) })
}

func TestAStopSignalEndsTheChecker(t *testing.T) {
	for _, stop := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		t.Run(stop.String(), func(t *testing.T) {
			editor := serveHangingChecker(t)
			if err := editor.command.Process.Signal(stop); err != nil {
				t.Fatal(err)
			}
			editor.endsWithItsChecker(t)
		})
	}
}

func TestAnEditorThatIsGoneEndsTheChecker(t *testing.T) {
	editor := serveHangingChecker(t)
	_ = editor.stdout.Close()
	// The answer to this has no reader.
	editor.client.send(map[string]any{"id": 2, "method": "unknown"})
	_ = editor.stdin.Close()
	editor.endsWithItsChecker(t)
}

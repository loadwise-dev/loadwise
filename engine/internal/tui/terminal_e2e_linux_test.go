package tui

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type pseudoTerminal struct {
	shown         output
	master, slave *os.File
	command       *exec.Cmd
	found         unix.Termios
}

func startOnTerminal(t *testing.T, argument string) *pseudoTerminal {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo terminal:", err)
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: 100, Row: 30}); err != nil {
		t.Fatal(err)
	}
	found, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, argument)
	command.Stdin, command.Stdout, command.Stderr = slave, slave, slave
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	terminal := &pseudoTerminal{master: master, slave: slave, command: command, found: *found}
	go func() { _, _ = io.Copy(&terminal.shown, master) }()
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = slave.Close()
		_ = master.Close()
	})
	return terminal
}

func (p *pseudoTerminal) send(t *testing.T, typed string) {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
	if _, err := p.master.WriteString(typed); err != nil {
		t.Fatal(err)
	}
}

func (p *pseudoTerminal) wait(t *testing.T) int {
	t.Helper()
	done := make(chan struct{})
	go func() { _ = p.command.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("still running: %q", p.shown.String())
	}
	return p.command.ProcessState.ExitCode()
}

// restored checks that the screen was left and the modes are the ones found.
func (p *pseudoTerminal) restored(t *testing.T) {
	t.Helper()
	p.shown.await(t, leaveScreen)
	now, err := unix.IoctlGetTermios(int(p.slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if *now != p.found {
		t.Fatalf("modes %+v, found %+v", *now, p.found)
	}
}

const jobStopped = "the job is stopped"

func init() {
	if os.Getenv(terminalChild) != "" && len(os.Args) > 1 && os.Args[1] == "browse-as-job" {
		os.Exit(browseAsJob())
	}
}

// browseAsJob stands in for a shell: it runs the browser as the foreground job, and lets its scan end and continues
// it once it is stopped. The kernel ignores Ctrl+Z for a process without such a parent.
func browseAsJob() int {
	command := exec.Command(os.Args[0], "browse")
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Foreground: true, Ctty: int(os.Stdin.Fd())}
	if command.Start() != nil {
		return 2
	}
	job := command.Process.Pid
	for {
		var status syscall.WaitStatus
		_, err := syscall.Wait4(job, &status, syscall.WUNTRACED, nil)
		switch {
		case err == syscall.EINTR:
		case err != nil:
			return 2
		case status.Stopped():
			_, _ = os.Stdout.WriteString(jobStopped)
			if os.WriteFile(os.Getenv(releaseVariable), nil, 0o666) != nil || syscall.Kill(-job, syscall.SIGCONT) != nil {
				return 2
			}
		default:
			return status.ExitStatus()
		}
	}
}

func TestSuspendDuringTheFirstScan(t *testing.T) {
	isolate(t)
	t.Setenv(terminalChild, "1")
	t.Setenv(releaseVariable, filepath.Join(t.TempDir(), "release"))
	root := t.TempDir()
	t.Chdir(root)
	project := sampleProject()
	delete(project, "src/save.tsx")
	writeFiles(t, root, project)
	terminal := startOnTerminal(t, "browse-as-job")
	terminal.shown.await(t, "Scanning project")
	if _, err := terminal.master.WriteString("\x1a"); err != nil {
		t.Fatal(err)
	}
	terminal.shown.await(t, jobStopped)
	terminal.shown.await(t, "LOADWISE")
	terminal.send(t, "q")
	if code := terminal.wait(t); code != 0 {
		t.Fatal(code)
	}
	terminal.restored(t)
}

func TestSuspendGivesTheTerminalBack(t *testing.T) {
	isolate(t)
	t.Setenv(terminalChild, "1")
	root := t.TempDir()
	t.Chdir(root)
	project := sampleProject()
	delete(project, "src/save.tsx")
	writeFiles(t, root, project)
	terminal := startOnTerminal(t, "browse")
	terminal.shown.await(t, "LOADWISE")
	if err := terminal.command.Process.Signal(syscall.SIGTSTP); err != nil {
		t.Fatal(err)
	}
	terminal.shown.await(t, leaveScreen)
	time.Sleep(200 * time.Millisecond)
	if err := terminal.command.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	terminal.send(t, "q")
	if code := terminal.wait(t); code != 0 {
		t.Fatal(code)
	}
	terminal.restored(t)
}

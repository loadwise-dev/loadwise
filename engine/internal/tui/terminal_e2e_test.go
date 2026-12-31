//go:build windows || linux

package tui

// The whole command on a pseudo terminal. The test binary stands in for both the CLI and the engine it starts.

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

const terminalChild = "LOADWISE_TUI_TEST_CHILD"

// releaseVariable names a file; a scan of the test waits until it exists.
const releaseVariable = "LOADWISE_TUI_TEST_RELEASE"

func waitForRelease() {
	release := os.Getenv(releaseVariable)
	if release == "" {
		return
	}
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(release); err == nil {
			return
		}
	}
}

func TestMain(m *testing.M) {
	if os.Getenv(terminalChild) != "" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "cli":
			waitForRelease()
			directory, err := os.Getwd()
			if err != nil {
				os.Exit(2)
			}
			result, err := checkrun.Run(checkrun.Options{Cwd: directory, Argv: os.Args[2:], Getenv: os.Getenv})
			if err != nil {
				os.Exit(2)
			}
			fmt.Println(result.Stdout)
			os.Exit(result.Code)
		case "clipboard-takes":
			read, err := io.ReadAll(os.Stdin)
			if err != nil || string(read) != "copied text" {
				os.Exit(2)
			}
		case "clipboard-refuses":
			os.Exit(1)
		case "browse", "browse-noisy":
			if os.Args[1] == "browse-noisy" {
				// Something in this process prints while the screens are up.
				go func() {
					time.Sleep(time.Second)
					fmt.Fprintln(os.Stderr, "stray warning")
				}()
			}
			executable, err := os.Executable()
			if err != nil {
				os.Exit(2)
			}
			directory, err := os.Getwd()
			if err != nil {
				os.Exit(2)
			}
			os.Exit(Run(Options{Project: ProjectOptions{Directory: directory}, Cwd: directory, Engine: executable,
				Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}))
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// output collects what a pseudo terminal shows.
type output struct {
	mutex sync.Mutex
	text  bytes.Buffer
}

func (o *output) Write(read []byte) (int, error) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return o.text.Write(read)
}

func (o *output) String() string {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return o.text.String()
}

func (o *output) await(t *testing.T, wanted string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !strings.Contains(o.String(), wanted); {
		if time.Now().After(deadline) {
			t.Fatalf("no %q in %q", wanted, o.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOnAPseudoTerminal(t *testing.T) {
	isolate(t)
	t.Setenv(terminalChild, "1")
	for _, item := range []struct {
		name string
		// steps are what is waited for and what is then typed.
		steps [][2]string
		code  int
		// written is what the source may be afterwards: "no", "yes", or "either" for a Ctrl+C that races the run.
		written string
	}{
		{"q leaves", [][2]string{{"LOADWISE", "q"}}, 0, "no"},
		{"Ctrl+C aborts", [][2]string{{"LOADWISE", "\x03"}}, 130, "no"},
		{"a fix is applied", [][2]string{{"LOADWISE", "F"}, {"Applied 2 safe fixes.", "q"}}, 0, "yes"},
		{"Ctrl+C after the write", [][2]string{{"LOADWISE", "F"}, {"Applied 2 safe fixes.", "\x03"}}, 130, "yes"},
		{"Ctrl+C while the fix runs", [][2]string{{"LOADWISE", "F"}, {"Applying", "\x03"}}, 130, "either"},
		{"Ctrl+C twice while the fix runs", [][2]string{{"LOADWISE", "F"}, {"Applying", "\x03"}, {"", "\x03"}}, 130,
			"either"},
	} {
		t.Run(item.name, func(t *testing.T) {
			// The child inherits this folder, which is the project it browses.
			root := t.TempDir()
			t.Chdir(root)
			project := sampleProject()
			delete(project, "src/save.tsx")
			writeFiles(t, root, project)
			terminal := startOnTerminal(t, "browse")
			for _, step := range item.steps {
				terminal.shown.await(t, step[0])
				terminal.send(t, step[1])
			}
			if code := terminal.wait(t); code != item.code {
				t.Fatalf("exit %d, want %d: %q", code, item.code, terminal.shown.String())
			}
			terminal.restored(t)
			// Whatever the moment of the Ctrl+C, the file is whole: as it was, or with both fixes.
			source := readSource(t, root, filepath.Join("src", "index.ts"))
			untouched, fixed := source == sampleIndex, source == strings.Replace(sampleIndex,
				"import { readFile, writeFile, rm } from 'node:fs/promises';",
				"// Loadwise unused-import: The import was never used in this file, so removing\n"+
					"// it changes nothing at runtime.\n"+fixedIndex, 1)
			if !untouched && !fixed || item.written == "no" && !untouched || item.written == "yes" && !fixed {
				t.Fatalf("source %q", source)
			}
			if entries, err := os.ReadDir(filepath.Join(root, "src")); err != nil || len(entries) != 2 {
				t.Fatal("staged copies stayed", entries, err)
			}
			t.Logf("written: %v", fixed)
		})
	}
}

func TestRedirectedOutputFallsBackToGroupedText(t *testing.T) {
	isolate(t)
	t.Setenv(terminalChild, "1")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeFiles(t, root, sampleProject())
	t.Chdir(root)
	capture := func() *os.File {
		file, err := os.CreateTemp(t.TempDir(), "output")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	stdin, stdout, stderr := capture(), capture(), capture()
	code := Run(Options{Engine: executable, Stdin: stdin, Stdout: stdout, Stderr: stderr})
	printed, _ := os.ReadFile(stdout.Name())
	noted, _ := os.ReadFile(stderr.Name())
	if code != 1 || !strings.Contains(string(noted), "falling back to --format grouped") ||
		!strings.Contains(string(printed), "maintainability/unused-import") || strings.Contains(string(printed), "\x1b[?1049h") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, printed, noted)
	}
}

func TestRawModeFailureLeavesTheTerminalAlone(t *testing.T) {
	notATerminal, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notATerminal.Close() }()
	screen := newTerminal(notATerminal, notATerminal)
	if err := screen.enter(); err == nil {
		t.Fatal("raw mode on a file")
	}
	screen.Restore()
	if written, err := os.ReadFile(notATerminal.Name()); err != nil || len(written) != 0 {
		t.Fatalf("wrote %q", written)
	}
}

func TestClipboardFallsBackOnce(t *testing.T) {
	t.Setenv(terminalChild, "1")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	takes, refuses := []string{executable, "clipboard-takes"}, []string{executable, "clipboard-refuses"}
	missing := []string{filepath.Join(t.TempDir(), "missing")}
	if !copyThrough([][]string{refuses, takes}, "copied text") || !copyThrough([][]string{missing, takes}, "copied text") {
		t.Error("the next program was not tried")
	}
	// A program that leaves without reading closes the pipe.
	if copyThrough([][]string{refuses, missing}, strings.Repeat("x", 1<<20)) {
		t.Error("copied to nothing")
	}
}

func TestPrintedLinesNeverReachTheScreen(t *testing.T) {
	isolate(t)
	t.Setenv(terminalChild, "1")
	root := t.TempDir()
	t.Chdir(root)
	writeFiles(t, root, sampleProject())
	terminal := startOnTerminal(t, "browse-noisy")
	terminal.shown.await(t, "LOADWISE")
	time.Sleep(2 * time.Second)
	if strings.Contains(terminal.shown.String(), "stray warning") {
		t.Fatalf("printed over the screen: %q", terminal.shown.String())
	}
	terminal.send(t, "q")
	terminal.wait(t)
	terminal.shown.await(t, "stray warning")
	shown := terminal.shown.String()
	if strings.Index(shown, "stray warning") < strings.LastIndex(shown, "\x1b[?1049l") {
		t.Fatalf("printed before the screen was left: %q", shown)
	}
	terminal.restored(t)
}

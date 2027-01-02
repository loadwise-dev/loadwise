package watch

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/fswatch"
)

const helperVariable = "LOADWISE_TEST_WATCH_HELPER"

const reportWait = 30 * time.Second

// TestMain makes the test binary a fake scan engine: source.txt in its working directory says what it does.
func TestMain(m *testing.M) {
	if os.Getenv(helperVariable) == "" {
		os.Exit(m.Run())
	}
	source, _ := os.ReadFile("source.txt")
	text := strings.TrimSpace(string(source))
	input, _ := io.ReadAll(os.Stdin)
	switch {
	case strings.HasPrefix(text, "slow"):
		time.Sleep(700 * time.Millisecond)
	case text == "hang":
		time.Sleep(time.Minute)
	case text == "crash":
		os.Exit(7)
	case text == "words":
		fmt.Println("no report here")
		os.Exit(2)
	case text == "silent":
		os.Exit(2)
	}
	report, _ := json.Marshal(map[string]string{"source": text, "input": string(input),
		"agent": os.Getenv("LOADWISE_AGENT"), "group": os.Getenv("LOADWISE_CHECKER_GROUP"),
		"skipRefresh": os.Getenv("LOADWISE_SKIP_EDITOR_REFRESH"), "arguments": strings.Join(os.Args[1:], " ")})
	fmt.Println(string(report))
	os.Exit(0)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

type running struct {
	t       *testing.T
	lines   chan string
	signals chan os.Signal
	code    chan int
	stopped bool
	last    string
}

// startSession watches directory with the fake engine and reads what the watch prints.
func startSession(t *testing.T, directory, format string, change func(*session)) *running {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	watched := session{directory: directory, format: format, arguments: []string{"cli", "."},
		environment: []string{helperVariable + "=1"}, inherited: func() ([]string, error) { return nil, nil }}
	if change != nil {
		change(&watched)
	}
	engine, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	options := Options{Cwd: directory, Engine: engine, Getenv: os.Getenv, Stdout: writer, Stderr: writer}
	run := &running{t: t, lines: make(chan string, 1000), signals: make(chan os.Signal, 1), code: make(chan int, 1)}
	go func() {
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			run.lines <- scanner.Text()
		}
	}()
	go func() {
		code, err := watch(options, watched, run.signals)
		if err != nil {
			run.lines <- "start: " + err.Error()
		}
		_ = writer.Close()
		run.code <- code
	}()
	t.Cleanup(func() { run.stop() })
	return run
}

func (r *running) line() string {
	r.t.Helper()
	select {
	case line := <-r.lines:
		r.last = line
		return line
	case <-time.After(reportWait):
		r.t.Fatal("the watch printed nothing")
		return ""
	}
}

// report waits for the report of a scan that read source, skipping one announced twice.
func (r *running) report(source string) map[string]string {
	r.t.Helper()
	for {
		line := r.line()
		var report map[string]string
		if json.Unmarshal([]byte(line), &report) != nil {
			r.t.Fatalf("expected the report of %q, got %q", source, line)
		}
		if report["source"] == source {
			return report
		}
	}
}

// quiet expects nothing new: Windows can announce one save twice, and each announcement is scanned.
func (r *running) quiet(period time.Duration) {
	r.t.Helper()
	deadline := time.After(period)
	for {
		select {
		case line := <-r.lines:
			if line != r.last {
				r.t.Fatalf("unexpected output %q", line)
			}
		case <-deadline:
			return
		}
	}
}

func (r *running) stop() int {
	if r.stopped {
		return 0
	}
	r.stopped = true
	r.signals <- os.Interrupt
	select {
	case code := <-r.code:
		return code
	case <-time.After(reportWait):
		r.t.Error("the watch did not stop")
		return -1
	}
}

func TestScansAfterChanges(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	write(t, source, "first")
	write(t, filepath.Join(directory, "node_modules", "a", "index.js"), "")
	run := startSession(t, directory, formatJSON, nil)
	first := run.report("first")
	if first["agent"] != "0" || first["group"] != "1" || first["skipRefresh"] != "" || first["arguments"] != "cli ." {
		t.Fatalf("scan environment %v", first)
	}
	// Ignored folders are not watched.
	write(t, filepath.Join(directory, "node_modules", "a", "index.js"), "changed")
	write(t, filepath.Join(directory, "dist", "out.js"), "")
	write(t, filepath.Join(directory, ".git", "HEAD"), "")
	run.quiet(time.Second)
	// A burst is one scan.
	for index := range 5 {
		write(t, source, "burst"+strconv.Itoa(index))
		time.Sleep(20 * time.Millisecond)
	}
	run.report("burst4")
	run.quiet(time.Second)
	// Save by rename, then a folder removed and made again.
	write(t, source+".new", "renamed")
	if err := os.Rename(source+".new", source); err != nil {
		t.Fatal(err)
	}
	run.report("renamed")
	nested := filepath.Join(directory, "src", "deep")
	for _, text := range []string{"created", "recreated"} {
		write(t, source, text)
		write(t, filepath.Join(nested, "a.ts"), text)
		run.report(text)
		run.quiet(500 * time.Millisecond)
		if err := os.RemoveAll(filepath.Join(directory, "src")); err != nil {
			t.Fatal(err)
		}
		run.report(text)
		run.quiet(500 * time.Millisecond)
	}
	// Edits inside a folder made after the watch started are seen.
	write(t, filepath.Join(nested, "a.ts"), "one")
	run.report("recreated")
	run.quiet(500 * time.Millisecond)
	write(t, filepath.Join(nested, "a.ts"), "two")
	run.report("recreated")
	if code := run.stop(); code != 0 {
		t.Fatalf("exit code %d", code)
	}
}

func TestContinuousEditsAndSupersededScans(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	write(t, source, "hang")
	run := startSession(t, directory, formatJSON, nil)
	time.Sleep(500 * time.Millisecond)
	write(t, source, "replacement")
	// The scan that hangs is stopped for the new state.
	run.report("replacement")
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for index := 0; ; index++ {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
				_ = os.WriteFile(source, []byte("slow"+strconv.Itoa(index)), 0o644)
			}
		}
	}()
	// A report still arrives while edits never settle.
	line := run.line()
	close(done)
	<-finished
	if !strings.Contains(line, `"source":"slow`) {
		t.Fatalf("got %q", line)
	}
}

func TestFailuresKeepWatching(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	write(t, source, "words")
	run := startSession(t, directory, formatJSON, nil)
	if line := run.line(); line != "no report here" {
		if line != `{"watchError":"Check exited with status 2 without a JSON report. See stderr for details."}` {
			t.Fatalf("got %q", line)
		}
	}
	write(t, source, "fixed")
	run.report("fixed")
	write(t, source, "crash")
	want := `{"watchError":"Check exited with status 7 without a JSON report. See stderr for details."}`
	if runtime.GOOS == "windows" {
		want = `{"watchError":"Watch could not confirm that the checker process tree stopped."}`
	}
	if line := run.line(); line != want {
		t.Fatalf("got %q", line)
	}
	code := run.stop()
	if code != 2 {
		t.Fatalf("exit code %d", code)
	}
}

func TestScannerContextAndSilentScan(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	write(t, source, "silent")
	run := startSession(t, directory, formatJSON, func(watched *session) {
		watched.scanner = true
		watched.input = func() ([]byte, error) { return []byte("context"), nil }
	})
	run.quiet(2 * time.Second)
	write(t, source, "next")
	if report := run.report("next"); report["input"] != "context" {
		t.Fatalf("input %v", report)
	}
}

func TestTextAndEditorFraming(t *testing.T) {
	directory := t.TempDir()
	write(t, filepath.Join(directory, "source.txt"), "words")
	text := startSession(t, directory, formatText, nil)
	for _, want := range []string{"no report here", "-- Watching for changes. Press Ctrl+C to stop. --"} {
		if line := text.line(); line != want {
			t.Fatalf("got %q, want %q", line, want)
		}
	}
	text.stop()
	write(t, filepath.Join(directory, "source.txt"), "editor")
	editor := startSession(t, directory, formatEditor, nil)
	if line := editor.line(); !strings.HasPrefix(line, editorScanReady+" ") {
		t.Fatalf("got %q", line)
	}
	for _, want := range []string{editorScanEnd, editorScanStart} {
		if line := editor.line(); line != want {
			t.Fatalf("got %q, want %q", line, want)
		}
	}
	if line := editor.line(); !strings.Contains(line, `"skipRefresh":"1"`) {
		t.Fatalf("got %q", line)
	}
	if line := editor.line(); line != editorScanEnd {
		t.Fatalf("got %q", line)
	}
}

// A launcher closes the watch's input when the program that started it goes away.
func TestAClosedInputStopsTheWatch(t *testing.T) {
	input, launcher, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdin
	os.Stdin = input
	t.Cleanup(func() { os.Stdin = original })
	t.Setenv(stopVariable, stopOnClosedInput)
	directory := t.TempDir()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	code := make(chan int, 1)
	go func() {
		result, _ := runSession(Options{Cwd: directory, Engine: filepath.Join(directory, "missing"), Getenv: os.Getenv,
			Stdout: writer, Stderr: writer},
			session{directory: directory, format: formatText, inherited: func() ([]string, error) { return nil, nil }})
		code <- result
	}()
	if _, err := bufio.NewReader(reader).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if _, set := os.LookupEnv(stopVariable); set {
		t.Error("the scans would inherit the stop variable")
	}
	select {
	case result := <-code:
		t.Fatalf("stopped with %d while the input was open", result)
	case <-time.After(200 * time.Millisecond):
	}
	_ = launcher.Close()
	select {
	case <-code:
	case <-time.After(reportWait):
		t.Fatal("the watch did not stop")
	}
}

func TestEngineThatCannotStart(t *testing.T) {
	directory := t.TempDir()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	signals := make(chan os.Signal, 1)
	code := make(chan int, 1)
	go func() {
		result, _ := watch(Options{Cwd: directory, Engine: filepath.Join(directory, "missing"), Getenv: os.Getenv,
			Stdout: writer, Stderr: writer},
			session{directory: directory, format: formatText, inherited: func() ([]string, error) { return nil, nil }}, signals)
		code <- result
	}()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "Loadwise could not start its scan engine: ") ||
		!strings.HasSuffix(strings.TrimSpace(line), "install loadwise again, or allow the file.") {
		t.Fatalf("got %q %v", line, err)
	}
	signals <- syscall.SIGTERM
	if result := <-code; result != 2 {
		t.Fatalf("exit code %d", result)
	}
}

func TestRequestedByAFile(t *testing.T) {
	directory := t.TempDir()
	outside := filepath.Join(t.TempDir(), "extends.json")
	write(t, filepath.Join(directory, "source.txt"), "start")
	run := startSession(t, directory, formatJSON, func(watched *session) {
		watched.dependencyFiles = []string{outside}
	})
	run.report("start")
	write(t, outside, "{}")
	run.report("start")
	run.quiet(time.Second)
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	run.report("start")
}

func TestRemovedRootIsWatchedAgain(t *testing.T) {
	outside := t.TempDir()
	directory := filepath.Join(outside, "project")
	source := filepath.Join(directory, "source.txt")
	write(t, source, "first")
	run := startSession(t, directory, formatJSON, nil)
	run.report("first")
	if err := os.RemoveAll(directory); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	for len(run.lines) > 0 {
		<-run.lines
	}
	write(t, source, "back")
	run.report("back")
	run.quiet(2 * time.Second)
	write(t, source, "edited")
	run.report("edited")
}

func TestScanArguments(t *testing.T) {
	got := scanArguments([]string{"perf", "--watch", "--json", "--", "--watch"})
	if !slices.Equal(got, []string{"perf", "--json", "--", "--watch"}) {
		t.Fatal(got)
	}
}

func TestIgnoredPaths(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "venv", "pyvenv.cfg"), "")
	write(t, filepath.Join(root, "pkg", "package.json"), "{}")
	for path, ignored := range map[string]bool{
		"src/a.ts": false, "src/build/a.ts": false, "build/a.js": true, "pkg/dist/a.js": true,
		"a/node_modules/b.js": true, ".git/HEAD": true, "venv/lib/a.py": true, "venv/pyvenv.cfg": false,
		"loadwise-baseline.json": false,
	} {
		if got := isIgnoredPath(root, filepath.Join(root, filepath.FromSlash(path))); got != ignored {
			t.Errorf("%s: ignored %v", path, got)
		}
	}
}

func TestReplacementBeforeFirstPoll(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "config.json")
	replacement := filepath.Join(root, "replacement.json")
	modified := time.Unix(1700000000, 0)
	for path, contents := range map[string]string{config: "[1]", replacement: "[2]"} {
		write(t, path, contents)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	watched := &inputs{polls: map[string]*polledFile{}}
	watched.update([]string{config})
	if err := os.Rename(replacement, config); err != nil {
		t.Fatal(err)
	}
	if !watched.pollFiles() {
		t.Fatal("missed config replacement with unchanged size and timestamp")
	}
	if watched.pollFiles() {
		t.Fatal("reported the same replacement twice")
	}
}

func TestNativeProjectEditWithUnchangedMetadata(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "shared", "tsconfig.json")
	modified := time.Unix(1700000000, 0)
	rewrite := func(contents string) {
		t.Helper()
		write(t, config, contents)
		if err := os.Chtimes(config, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	rewrite(`{"files":["a.ts"]}`)
	changes := 0
	watched := &inputs{root: root, polls: map[string]*polledFile{}, rerun: func() { changes++ }}
	watched.update([]string{config})
	rewrite(`{"files":["b.ts"]}`)
	if watched.pollFiles() {
		t.Fatal("expected unchanged size, timestamp and file identity")
	}
	watched.changed(config)
	if changes != 1 || watched.pollFiles() {
		t.Fatal("native event must report the same-size edit exactly once")
	}
	rewrite(`{"files":[]}`)
	watched.changed(config)
	if changes != 2 || watched.pollFiles() {
		t.Fatal("the next poll repeated the native update")
	}
	watched.sayPolling()
	watched.changed(config)
	if changes != 2 {
		t.Fatal("fallback tree polling repeated the file notification")
	}
}

func TestOutputFilesAreIgnored(t *testing.T) {
	root := t.TempDir()
	output, err := os.Create(filepath.Join(root, "report.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	changes := 0
	watched := &inputs{root: root, outputs: outputFiles(output, nil), polls: map[string]*polledFile{},
		rerun: func() { changes++ }}
	watched.update([]string{output.Name()})
	write(t, filepath.Join(root, "a.ts"), "")
	watched.changed(output.Name())
	watched.changed(filepath.Join(root, "a.ts"))
	watched.changed("")
	if changes != 2 {
		t.Fatalf("%d changes", changes)
	}
}

type heard struct{ paths chan string }

func (h heard) listener(t *testing.T) treeListener {
	return treeListener{changed: func(path string) { h.paths <- path }, failed: func(err error) { t.Error(err) }}
}

func (h heard) wait(t *testing.T, path string) {
	t.Helper()
	deadline := time.After(reportWait)
	for {
		select {
		case got := <-h.paths:
			if got == path {
				return
			}
		case <-deadline:
			t.Fatalf("no change of %s", path)
		}
	}
}

func (h heard) drain() {
	for {
		select {
		case <-h.paths:
		case <-time.After(500 * time.Millisecond):
			return
		}
	}
}

// exerciseTree changes a tree the ways editors and tools do, and expects each change to be heard.
func exerciseTree(t *testing.T, start func(string, treeListener) (treeWatch, error)) {
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "a.ts"), "a")
	write(t, filepath.Join(root, "node_modules", "dependency", "a.js"), "a")
	h := heard{paths: make(chan string, 10000)}
	watch, err := start(root, h.listener(t))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.close()
	write(t, filepath.Join(root, "src", "a.ts"), "changed")
	h.wait(t, filepath.Join(root, "src", "a.ts"))
	later := filepath.Join(root, "src", "later", "deeper")
	for range 2 {
		write(t, filepath.Join(later, "b.ts"), "b")
		h.wait(t, filepath.Join(root, "src", "later"))
		h.drain()
		write(t, filepath.Join(later, "b.ts"), "bb")
		h.wait(t, filepath.Join(later, "b.ts"))
		if err := os.RemoveAll(filepath.Join(root, "src", "later")); err != nil {
			t.Fatal(err)
		}
		h.wait(t, filepath.Join(root, "src", "later"))
		h.drain()
	}
	if err := os.Rename(filepath.Join(root, "src"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	h.wait(t, filepath.Join(root, "moved"))
	h.drain()
	write(t, filepath.Join(root, "moved", "a.ts"), "after the move")
	h.wait(t, filepath.Join(root, "moved", "a.ts"))
}

func TestPolledTree(t *testing.T) {
	pollInterval = 50 * time.Millisecond
	defer func() { pollInterval = time.Second }()
	root := t.TempDir()
	write(t, filepath.Join(root, "a.ts"), "a")
	h := heard{paths: make(chan string, 100)}
	watch := pollTree(root, h.listener(t))
	defer watch.close()
	write(t, filepath.Join(root, "a.ts"), "longer")
	h.wait(t, filepath.Join(root, "a.ts"))
	write(t, filepath.Join(root, "new", "b.ts"), "b")
	h.wait(t, filepath.Join(root, "new", "b.ts"))
	if err := os.RemoveAll(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	h.wait(t, filepath.Join(root, "new"))
}

func TestSystemTree(t *testing.T) { exerciseTree(t, watchTree) }

// fullBackend is a system with room for `room` watches.
type fullBackend struct {
	fswatch.Watcher
	room    *int
	deliver *fswatch.WatchCallback
}

type heldWatch struct{ fswatch.Watch }

func (heldWatch) Close() error { return nil }

func (b fullBackend) WatchDirectory(_ string, fn fswatch.WatchCallback, _ ...fswatch.WatchOption) (fswatch.Watch, error) {
	if *b.room == 0 {
		return nil, fmt.Errorf("inotify_add_watch failed: %w", syscall.ENOSPC)
	}
	*b.room--
	*b.deliver = fn
	return heldWatch{}, nil
}

func TestQueuedTerminationBelongsToOriginalFolderWatch(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "src")
	nested := filepath.Join(source, "nested")
	var deliver fswatch.WatchCallback
	var failure error
	var changes []string
	room := 4 // root, original src, replacement src and its child
	watched := &folderWatch{
		root: root, backend: fullBackend{room: &room, deliver: &deliver},
		watches: map[string]*folderRegistration{},
		listener: treeListener{
			changed: func(path string) { changes = append(changes, path) },
			failed:  func(err error) { failure = err },
		},
	}
	defer watched.remove(root)
	if err := watched.add(root); err != nil {
		t.Fatal(err)
	}
	deliverRoot := deliver
	write(t, filepath.Join(source, "original.ts"), "")
	if err := watched.add(source); err != nil {
		t.Fatal(err)
	}
	// Deliver the old folder's self-delete and termination together, after its replacement already exists.
	write(t, filepath.Join(nested, "new.ts"), "")
	deliver([]fswatch.Event{{Path: source, Kind: fswatch.EventDelete}}, fswatch.ErrWatchTerminated)
	for _, event := range watched.take() {
		watched.handle(event)
	}
	if watched.watches[source] == nil || watched.watches[nested] == nil || failure != nil {
		t.Fatalf("lost replacement watches: %v, failure: %v", watched.watches, failure)
	}
	edited := filepath.Join(nested, "new.ts")
	deliver([]fswatch.Event{{Path: edited, Kind: fswatch.EventUpdate}}, nil)
	deliverRoot(nil, fswatch.ErrWatchTerminated)
	for _, event := range watched.take() {
		watched.handle(event)
	}
	if !slices.Equal(changes, []string{source, edited}) || failure != fswatch.ErrWatchTerminated {
		t.Fatalf("changes %v, root failure %v", changes, failure)
	}
}

func TestOutOfWatchesPollsTheTree(t *testing.T) {
	pollInterval = 50 * time.Millisecond
	defer func() { pollInterval = time.Second }()
	root := t.TempDir()
	h := heard{paths: make(chan string, 100)}
	room, deliver := 0, fswatch.WatchCallback(nil)
	said := 0
	i := &inputs{polling: func() { said++ }}
	listener := h.listener(t)
	listener.polling = i.sayPolling
	if _, err := watchFolders(root, fullBackend{room: &room, deliver: &deliver}, listener); !outOfWatches(err) {
		t.Fatalf("at the start: %v", err)
	}
	room = 1
	watched, err := watchFolders(root, fullBackend{room: &room, deliver: &deliver}, listener)
	if err != nil {
		t.Fatal(err)
	}
	defer watched.close()
	later := filepath.Join(root, "later")
	if err := os.Mkdir(later, 0o755); err != nil {
		t.Fatal(err)
	}
	// The new folder has no watch left, so the tree is read again from here on.
	deliver([]fswatch.Event{{Path: later, Kind: fswatch.EventUpdate}}, nil)
	h.wait(t, later)
	write(t, filepath.Join(later, "a.ts"), "a")
	h.wait(t, filepath.Join(later, "a.ts"))
	// A second fallback, such as after the folder is watched again, says nothing more.
	pollTree(root, listener).close()
	if said != 1 {
		t.Fatalf("said %d times", said)
	}
}

func TestPollingNote(t *testing.T) {
	const start = "Note: The system has no file watches left, so Loadwise rereads the project to find changes. Raise the limit"
	if got := pollingNote("linux"); got != start+" (fs.inotify.max_user_watches on Linux) for faster updates." {
		t.Error(got)
	}
	if got := pollingNote("windows"); got != start+" for faster updates." {
		t.Error(got)
	}
}

func TestRereadsAreSpacedByTheirCost(t *testing.T) {
	for read, pause := range map[time.Duration]time.Duration{
		0: time.Second, 100 * time.Millisecond: time.Second, 300 * time.Millisecond: 3 * time.Second,
		2 * time.Second: 20 * time.Second,
	} {
		if got := pollPause(read); got != pause {
			t.Errorf("after a read of %v: %v", read, got)
		}
	}
	const cost = 100 * time.Millisecond
	var reads atomic.Int32
	pollInterval = 10 * time.Millisecond
	readTree = func(root string) map[string]polledEntry {
		reads.Add(1)
		time.Sleep(cost)
		return snapshotTree(root)
	}
	defer func() { pollInterval, readTree = time.Second, snapshotTree }()
	watch := pollTree(t.TempDir(), treeListener{changed: func(string) {}})
	time.Sleep(25 * cost)
	watch.close()
	// The first read, then one every eleven costs.
	if count := reads.Load(); count < 2 || count > 3 {
		t.Fatalf("%d reads", count)
	}
}

func TestPrunedFolders(t *testing.T) {
	if !fswatch.Inotify().Available() {
		t.Skip("inotify is Linux's")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "node_modules", "dependency", "a.js"), "a")
	write(t, filepath.Join(root, "src", "a.ts"), "a")
	h := heard{paths: make(chan string, 100)}
	watched, err := watchFolders(root, fswatch.Inotify(), h.listener(t))
	if err != nil {
		t.Fatal(err)
	}
	defer watched.close()
	for folder := range watched.(*folderWatch).watches {
		if strings.Contains(folder, "node_modules") {
			t.Errorf("watches %s", folder)
		}
	}
	if os.Geteuid() == 0 {
		return
	}
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	other, err := watchFolders(root, fswatch.Inotify(), h.listener(t))
	if err != nil {
		t.Fatal(err)
	}
	other.close()
	// An unreadable folder is skipped inside the tree, but watching one as the root fails.
	if unreadable, err := watchFolders(locked, fswatch.Inotify(), h.listener(t)); err == nil {
		unreadable.close()
		t.Error("an unreadable root was watched")
	}
}

func TestWatchConfigDependencies(t *testing.T) {
	directory := t.TempDir()
	base := filepath.Join(directory, "base.json")
	write(t, base, `{"rules":{}}`)
	config := filepath.Join(directory, lwconfig.ConfigFileName)
	write(t, config, `{"extends":"./base.json"}`)
	watched := newWatchConfig(directory, nil, Options{Cwd: directory, Getenv: os.Getenv})
	expect := func(want []string, loaded bool) {
		t.Helper()
		got, err := watched.dependencies()
		if err != nil || !slices.Equal(got, want) || (watched.previous != nil) != loaded {
			t.Fatalf("dependencies %v %v %v", got, err, watched.previous)
		}
	}
	expect([]string{base}, true)
	// A broken config keeps the previous one, and the files it named.
	write(t, config, `{"extends":"./missing.json"}`)
	expect([]string{base, filepath.Join(directory, "missing.json")}, true)
	previous, err := watched.previous.Previous()
	if err != nil || previous.Parent == nil || previous.Filename != config {
		t.Fatalf("previous %+v %v", previous, err)
	}
}

func TestCheckDependencies(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "package.json"), "{}")
	write(t, filepath.Join(root, "tsconfig.base.json"), "{}")
	write(t, filepath.Join(root, "tsconfig.json"), `{"extends":"./tsconfig.base.json","include":["src"]}`)
	write(t, filepath.Join(root, "src", "a.ts"), "export const a = 1;")
	watched := newWatchConfig(filepath.Join(root, "src"), nil, Options{Cwd: root, Getenv: os.Getenv})
	got, err := watched.dependenciesForCheck()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tsconfig.json", "tsconfig.base.json", lwconfig.ConfigFileName} {
		if !slices.ContainsFunc(got, func(file string) bool {
			return strings.EqualFold(filepath.Clean(file), filepath.Join(root, name))
		}) {
			t.Errorf("%s is not among %v", name, got)
		}
	}
}

func TestRestoringAnExternalTsconfigBase(t *testing.T) {
	checkConfigRestoration(t, `{"extends":["../base","@missing/package"],"files":["a.ts"]}`, "base.json", `{"compilerOptions":{"strict":true}}`)
}

func TestRestoringExactBaseWhileJSONFallbackExists(t *testing.T) {
	root := realTemp(t)
	config := filepath.Join(root, "app", "tsconfig.json")
	base := filepath.Join(root, "base")
	write(t, config, `{"extends":"../base"}`)
	write(t, base, `{"files":["app/active.ts"]}`)
	write(t, base+".json", `{"files":["app/fallback.ts"]}`)
	write(t, filepath.Join(root, "app", "active.ts"), "export const value = 1")
	write(t, filepath.Join(root, "app", "fallback.ts"), "export {}")
	watched := &inputs{polls: map[string]*polledFile{}}
	refresh := func(want string) {
		t.Helper()
		files, dependencies, err := readTsconfig(config)
		if err != nil || !slices.Equal(relativeTo(t, root, files), []string{want}) {
			t.Fatalf("compiler selected %v, want %s: %v", files, want, err)
		}
		watched.update(dependencies)
	}
	refresh("app/active.ts")
	if err := os.Rename(base, base+".saved"); err != nil {
		t.Fatal(err)
	}
	if !watched.pollFiles() {
		t.Fatal("missed removal of the preferred base")
	}
	refresh("app/fallback.ts")
	if err := os.Rename(base+".saved", base); err != nil {
		t.Fatal(err)
	}
	if !watched.pollFiles() {
		t.Fatal("missed restoration of the preferred base")
	}
	refresh("app/active.ts")
	if watched.polls[inputKey(base+".json")] != nil {
		t.Fatal("kept polling a fallback shadowed by the preferred base")
	}
	write(t, config, `{"extends":"../base.json"}`)
	refresh("app/fallback.ts")
	if watched.polls[inputKey(base)] != nil {
		t.Fatal("an explicit .json base should not track the extensionless sibling")
	}
}

func TestCompilerDependencyFastPath(t *testing.T) {
	for contents, want := range map[string]bool{
		`{"include":["src/preferences/*.ts"],"compilerOptions":{"baseUrl":"./extendsHelper"}}`: false,
		`{ /* shared */ "references" /* project */ : [] }`:                                     true,
		`{ "refer\u0065nces": [] }`:                                                            true,
		`{ extends: "./base" }`:                                                                true,
		`{ 'references': [] }`:                                                                 true,
		"{\x00":                                                                                true,
	} {
		if configWithDependencies.Match([]byte(contents)) != want {
			t.Errorf("compiler lookup for %q: want %v", contents, want)
		}
	}
}

func TestProjectReferenceCycleThroughDirectoryAlias(t *testing.T) {
	root := realTemp(t)
	app := filepath.Join(root, "app")
	config := filepath.Join(app, "tsconfig.json")
	write(t, config, `{"files":[],"references":[{"path":"./alias"},{"path":"../missing"}]}`)
	linkFolder(t, app, filepath.Join(app, "alias"))
	files, err := compilerDependencies(config)
	want := []string{"app/alias/tsconfig.json", "missing/tsconfig.json"}
	if err != nil || !slices.Equal(relativeTo(t, root, files), want) {
		t.Fatalf("linked cycle: %v %v, want %v", files, err, want)
	}
	watched := &inputs{polls: map[string]*polledFile{}}
	watched.update(files)
	write(t, filepath.Join(root, "missing", "tsconfig.json"), `{"files":[],"references":[{"path":"../app"}]}`)
	if !watched.pollFiles() {
		t.Fatal("missed creation of the referenced project")
	}
	files, err = compilerDependencies(config)
	if err != nil || !slices.Equal(relativeTo(t, root, files), want) {
		t.Fatalf("restored cycle: %v %v, want %v", files, err, want)
	}
}

func TestTransitiveProjectReferenceRestoration(t *testing.T) {
	root := realTemp(t)
	app := filepath.Join(root, "app", "tsconfig.json")
	leaf := filepath.Join(root, "leaf", "build.json")
	write(t, app, `{"files":[],"references":[{"path":"../shared"}]}`)
	write(t, filepath.Join(root, "shared", "tsconfig.json"), `{
		/* escape in the key */ "refer\u0065nces": [{"path":"../leaf/build.json"},{"path":"../app"}],
	}`)
	write(t, leaf, `{"extends":"../base.json","files":["../app/main.ts"]}`)
	write(t, filepath.Join(root, "base.json"), `{}`)
	write(t, filepath.Join(root, "app", "main.ts"), "export const value = 1")
	watched := &inputs{polls: map[string]*polledFile{}}
	refresh := func(want ...string) {
		t.Helper()
		files, err := compilerDependencies(app)
		if err != nil || !slices.Equal(relativeTo(t, root, files), want) {
			t.Fatalf("compiler dependencies: %v %v, want %v", files, err, want)
		}
		watched.update(files)
	}
	refresh("base.json", "leaf/build.json", "shared/tsconfig.json")
	if err := os.Rename(leaf, leaf+".saved"); err != nil {
		t.Fatal(err)
	}
	if !watched.pollFiles() {
		t.Fatal("missed transitive project deletion")
	}
	refresh("leaf/build.json", "shared/tsconfig.json")
	if err := os.Rename(leaf+".saved", leaf); err != nil {
		t.Fatal(err)
	}
	if !watched.pollFiles() {
		t.Fatal("missed transitive project restoration")
	}
	refresh("base.json", "leaf/build.json", "shared/tsconfig.json")
}

func TestRestoringAnExternalProjectReference(t *testing.T) {
	// A referenced project can own sources inside the watched directory.
	const project = `{"compilerOptions":{"composite":true,"rootDir":".."},"files":["../app/a.ts"]}`
	t.Run("directory", func(t *testing.T) {
		checkConfigRestoration(t, `{"files":[],"references":[{"path":"../shared"}]}`, "shared/tsconfig.json", project)
	})
	t.Run("named config", func(t *testing.T) {
		checkConfigRestoration(t, `{"files":[],"references":[{"path":"../shared/build.json"}]}`, "shared/build.json", project)
	})
}

func checkConfigRestoration(t *testing.T, contents, dependency, externalContents string) {
	t.Helper()
	root := t.TempDir()
	app := filepath.Join(root, "app")
	external := filepath.Join(root, dependency)
	write(t, external, externalContents)
	write(t, filepath.Join(app, "tsconfig.json"), contents)
	write(t, filepath.Join(app, "a.ts"), "export const value = 1")
	config := newWatchConfig(app, nil, Options{Cwd: app, Getenv: os.Getenv})
	watched := &inputs{polls: map[string]*polledFile{}}
	refresh := func() {
		t.Helper()
		files, err := config.dependenciesForCheck()
		if err != nil {
			t.Fatal(err)
		}
		watched.update(files)
	}
	refresh()
	if err := os.Rename(external, external+".saved"); err != nil {
		t.Fatal(err)
	}
	if !watched.pollFiles() {
		t.Fatal("missed removal of external config")
	}
	refresh()
	if watched.polls[inputKey(filepath.Join(app, "@missing", "package.json"))] != nil {
		t.Fatal("treated an unresolved package as a relative base")
	}
	if err := os.Rename(external+".saved", external); err != nil {
		t.Fatal(err)
	}
	if !watched.pollFiles() {
		t.Fatal("missed restoration of external config after reloading the broken project")
	}
	refresh()
	if watched.polls[inputKey(external)] == nil || watched.pollFiles() {
		t.Fatal("restored config should be tracked and stable")
	}
}

func TestWatchedRoot(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	write(t, filepath.Join(root, ".git", "HEAD"), "")
	write(t, filepath.Join(project, "a"), "")
	elsewhere := func(string) string { return t.TempDir() }
	if got := watchedRoot(project, elsewhere); got != root {
		t.Fatal(got)
	}
	if got := watchedRoot(project, func(string) string { return root }); got != project {
		t.Fatalf("watches the home folder: %s", got)
	}
}

func TestRefusedBeforeWatching(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "tsconfig.json"), "{}")
	write(t, filepath.Join(root, "bad.json"), "{")
	monorepo := t.TempDir()
	write(t, filepath.Join(monorepo, "package.json"), `{"workspaces":["packages/*"]}`)
	write(t, filepath.Join(monorepo, "packages", "a", "package.json"), `{"name":"a"}`)
	write(t, filepath.Join(monorepo, "packages", "a", "tsconfig.json"), "{}")
	for _, test := range []struct {
		cwd     string
		argv    string
		message string
	}{
		{root, "perf --watch --staged", "--staged and --changed-since cannot be combined"},
		{root, "perf --watch a.ts", "--watch requires a project config."},
		{root, "rel --watch --only x", "--only is only valid with --fix."},
		{root, "a11y --watch --format sarif", "--format sarif and github cannot be combined"},
		{root, "perf --watch --baseline", "--baseline and --write-baseline cannot be combined"},
		{root, "perf --watch --online", "--online needs the security checker."},
		{root, "perf --watch --nope", "Unknown option --nope."},
		{root, "perf --watch --schema bad.json", "Invalid schema snapshot: the file is not valid JSON."},
		{root, "perf --watch -p missing", "Project config does not exist: missing"},
		{root, "perf --watch --policy bad.json", "Cannot load query policy "},
		{monorepo, "perf --watch", "--watch needs one project config, not a monorepo."},
		{root, "check --watch --staged", "--watch cannot be combined with"},
		{root, "--watch nowhere", "No such project directory: nowhere"},
	} {
		_, err := Run(Options{Argv: strings.Fields(test.argv), Cwd: test.cwd, Getenv: os.Getenv,
			Stdout: os.Stdout, Stderr: os.Stderr})
		if err == nil || !strings.Contains(err.Error(), test.message) {
			t.Errorf("%s: %v", test.argv, err)
		}
	}
}

func TestNextEnvDependencies(t *testing.T) {
	root := t.TempDir()
	owner := filepath.Join(root, "app")
	nested := filepath.Join(owner, "src", "pages")
	write(t, filepath.Join(owner, "package.json"), "{}")
	write(t, filepath.Join(nested, "a.ts"), "")
	manifests := []string{filepath.Join(nested, "package.json"), filepath.Join(owner, "src", "package.json"),
		filepath.Join(owner, "package.json")}
	want := slices.Clone(manifests)
	for _, name := range []string{"next.config.js", "next.config.mjs", "next.config.ts", "next.config.mts"} {
		want = append(want, filepath.Join(owner, name))
	}
	if got := nextEnvDependencies(nested); !slices.Equal(got, want) {
		t.Errorf("owned: %v", got)
	}
	// A repository root ends the search, and so does a manifest that is not a file: neither owns a Next config.
	repository := filepath.Join(root, "repository")
	write(t, filepath.Join(repository, ".git", "HEAD"), "")
	write(t, filepath.Join(repository, "lib", "a.ts"), "")
	if got := nextEnvDependencies(filepath.Join(repository, "lib")); !slices.Equal(got, []string{
		filepath.Join(repository, "lib", "package.json"), filepath.Join(repository, "package.json")}) {
		t.Errorf("repository: %v", got)
	}
	odd := filepath.Join(root, "odd")
	write(t, filepath.Join(odd, "package.json", "a"), "")
	if got := nextEnvDependencies(odd); !slices.Equal(got, []string{filepath.Join(odd, "package.json")}) {
		t.Errorf("manifest folder: %v", got)
	}
}

func TestSourcePolicyFile(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, lwconfig.ConfigFileName)
	explicit := filepath.Join(directory, "policy.json")
	write(t, explicit, `{"fireAndForget":["track"]}`)
	options := Options{Cwd: directory, Getenv: os.Getenv}
	read := func(configText string, policy *string) (string, error) {
		t.Helper()
		write(t, config, configText)
		settings, err := lwconfig.LoadSourceSettings(directory, nil, nil, os.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		return readPolicy(options, policy, settings)
	}
	name := "policy.json"
	for _, test := range []struct {
		config string
		policy *string
		want   string
	}{
		{`{}`, nil, ""},
		{`{"performance":{"fireAndForget":["track"]}}`, nil, config},
		// --policy wins over the config's section.
		{`{"performance":{"fireAndForget":["track"]}}`, &name, explicit},
	} {
		if got, err := read(test.config, test.policy); err != nil || got != test.want {
			t.Errorf("%s %v: %q %v", test.config, test.policy, got, err)
		}
	}
	missing := "missing.json"
	if _, err := read(`{}`, &missing); err == nil || !strings.HasPrefix(err.Error(), "Cannot load query policy ") {
		t.Errorf("missing policy: %v", err)
	}
	// The config is checked when it loads, so its section is broken here only after that.
	write(t, config, `{"performance":{"fireAndForget":["track"]}}`)
	settings, err := lwconfig.LoadSourceSettings(directory, nil, nil, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	write(t, config, `{"performance":{"nope":1}}`)
	want := "Cannot load the \"performance\" section of " + config + ": "
	if _, err := readPolicy(options, nil, settings); err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("broken section: %v", err)
	}
}

func TestHelpStartsNoWatch(t *testing.T) {
	for _, argv := range [][]string{{"--watch", "--help"}, {"check", "--watch", "-h"}, {"--report-crashes", "check", "--watch", "--help"}} {
		printed := filepath.Join(t.TempDir(), "output")
		output, err := os.Create(printed)
		if err != nil {
			t.Fatal(err)
		}
		code, err := Run(Options{Argv: argv, Cwd: t.TempDir(), Stdout: output, Stderr: output})
		_ = output.Close()
		text, readErr := os.ReadFile(printed)
		if err != nil || readErr != nil || code != 0 || !strings.HasPrefix(string(text), "Usage: loadwise check ") {
			t.Errorf("%v: %d, %v, %v, %q", argv, code, err, readErr, text)
		}
	}
}

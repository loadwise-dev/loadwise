package watch

// The cases of the former TypeScript watch tests that the other test files do not cover.

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// lineWith reads until a line holds text, and returns the lines read before it.
func (r *running) lineWith(text string) []string {
	r.t.Helper()
	var before []string
	for {
		line := r.line()
		if strings.Contains(line, text) {
			return before
		}
		before = append(before, line)
	}
}

func shortenEditorTimeout(t *testing.T) {
	t.Helper()
	original := editorTimeout
	editorTimeout = 2 * time.Second
	t.Cleanup(func() { editorTimeout = original })
}

// An incomplete scan must not clear the findings the editor shows.
func TestEditorKeepsFindingsAfterAnIncompleteScan(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	write(t, source, "words")
	run := startSession(t, directory, formatEditor, nil)
	for _, line := range run.lineWith("Loadwise scan did not complete.")[2:] {
		if line == editorScanStart {
			t.Fatal("an incomplete scan was published")
		}
	}
	write(t, source, "complete")
	run.lineWith(editorScanStart)
	if line := run.line(); !strings.Contains(line, `"source":"complete"`) {
		t.Fatalf("got %q", line)
	}
}

func TestEditorStopsAStalledScanAndScansTheNextChange(t *testing.T) {
	shortenEditorTimeout(t)
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	write(t, source, "hang")
	run := startSession(t, directory, formatEditor, nil)
	for _, line := range run.lineWith("Loadwise editor scan timed out") {
		if line == editorScanStart {
			t.Fatal("a stalled scan was published")
		}
	}
	// Without a change the watch stays idle.
	select {
	case line := <-run.lines:
		if strings.Contains(line, editorScanStart) || strings.Contains(line, "timed out") {
			t.Fatalf("got %q", line)
		}
	case <-time.After(time.Second):
	}
	write(t, source, "after")
	run.lineWith(editorScanStart)
	if line := run.line(); !strings.Contains(line, `"source":"after"`) {
		t.Fatalf("got %q", line)
	}
}

// A scan whose processes cannot be confirmed gone ends the watch: starting another could leave both running.
func TestAScanThatCannotBeStoppedEndsTheWatch(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	done := make(chan struct{})
	close(done)
	stuck := &scan{output: make(chan []byte), done: make(chan scanResult, 1)}
	w := &watcher{session: session{format: formatEditor}, stdout: writer, stderr: writer, worker: stuck,
		failure: "Loadwise editor scan timed out.", inputs: &inputs{stop: make(chan struct{}), done: done},
		stopFailed: make(chan *scan, 1), exitCode: 0}
	w.stopFailed <- stuck
	w.step(make(chan os.Signal))
	line, err := bufio.NewReader(reader).ReadString('\n')
	want := "Loadwise editor scan timed out. Watch could not confirm that the checker process tree stopped."
	if err != nil || strings.TrimSpace(line) != want {
		t.Errorf("%q %v", line, err)
	}
	if !w.finished || w.exitCode != 2 || w.worker != nil {
		t.Errorf("finished %v, exit %d", w.finished, w.exitCode)
	}
	stuck.done <- scanResult{}
}

func TestARepeatedStopSignalWaitsForTheScan(t *testing.T) {
	directory := t.TempDir()
	write(t, filepath.Join(directory, "source.txt"), "hang")
	run := startSession(t, directory, formatJSON, nil)
	time.Sleep(500 * time.Millisecond)
	run.signals <- os.Interrupt
	run.signals <- os.Interrupt
	run.stopped = true
	select {
	case code := <-run.code:
		if code != 2 {
			t.Fatalf("exit code %d", code)
		}
	case <-time.After(reportWait):
		t.Fatal("the watch did not stop")
	}
}

func TestAConfigThatCannotBeReadIsReportedUntilItIsFixed(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	write(t, source, "first")
	readable := make(chan struct{})
	run := startSession(t, directory, formatJSON, func(watched *session) {
		watched.inherited = func() ([]string, error) {
			select {
			case <-readable:
				return nil, nil
			default:
				return nil, errors.New("Cannot read inherited config")
			}
		}
	})
	const failure = `{"watchError":"Cannot read inherited config"}`
	if line := run.line(); line != failure {
		t.Fatalf("got %q", line)
	}
	write(t, source, "second")
	if line := run.line(); line != failure {
		t.Fatalf("got %q", line)
	}
	close(readable)
	write(t, source, "third")
	run.lineWith(`"source":"third"`)
}

// A watch whose report is redirected into the watched folder must not scan because it wrote.
func TestBothRedirectedStreamsAreIgnored(t *testing.T) {
	root := t.TempDir()
	create := func(name string) *os.File {
		t.Helper()
		file, err := os.Create(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	stdout, stderr := create("out.ndjson"), create("watch.log")
	linked := filepath.Join(root, "watch-link.log")
	if err := os.Link(stderr.Name(), linked); err != nil {
		t.Fatal(err)
	}
	changes := 0
	watched := &inputs{root: root, outputs: outputFiles(stdout, stderr), polls: map[string]*polledFile{},
		rerun: func() { changes++ }}
	write(t, filepath.Join(root, "source.ts"), "")
	for _, name := range []string{"out.ndjson", "watch.log", "watch-link.log", "source.ts"} {
		watched.changed(filepath.Join(root, name))
	}
	if changes != 1 {
		t.Fatalf("%d changes", changes)
	}
}

func relativeTo(t *testing.T, root string, files []string) []string {
	t.Helper()
	var names []string
	for _, file := range files {
		name, err := filepath.Rel(root, file)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, filepath.ToSlash(name))
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func realTemp(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestASourceFolderFollowsTheCompilerConfigThatCoversIt(t *testing.T) {
	root := realTemp(t)
	for name, text := range map[string]string{
		"tsconfig.json": `{"include":["pkg/src/**/*.ts"]}`, "loadwise.config.jsonc": `{"extends":"./root-policy.json"}`,
		"root-policy.json":                    `{}`,
		"pkg/tsconfig.json":                   `{"extends":"./node_modules/base/compiler.json","exclude":["src"]}`,
		"pkg/node_modules/base/compiler.json": `{}`,
		"pkg/loadwise.config.json":            `{"extends":"./package-policy.json"}`, "pkg/package-policy.json": `{}`,
		"pkg/src/page.ts": "", "pkg/src-other/other.ts": "",
	} {
		write(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	directory := filepath.Join(root, "pkg", "src")
	tracked := func(explicit *string) []string {
		t.Helper()
		files, err := newWatchConfig(directory, explicit, Options{Cwd: directory, Getenv: os.Getenv}).dependenciesForCheck()
		if err != nil {
			t.Fatal(err)
		}
		return relativeTo(t, root, files)
	}
	expect := func(files []string, present, absent []string) {
		t.Helper()
		for _, name := range present {
			if !slices.Contains(files, name) {
				t.Errorf("%s is not among %v", name, files)
			}
		}
		for _, name := range absent {
			if slices.Contains(files, name) {
				t.Errorf("%s is among %v", name, files)
			}
		}
	}
	expect(tracked(nil), []string{"pkg/tsconfig.json", "pkg/node_modules/base/compiler.json", "tsconfig.json",
		"loadwise.config.jsonc", "root-policy.json"}, []string{"pkg/package-policy.json"})
	// A nearer covering config takes over, with the settings beside it.
	write(t, filepath.Join(root, "pkg", "tsconfig.json"), `{"include":["src/**/*.ts"]}`)
	expect(tracked(nil), []string{"pkg/loadwise.config.json", "pkg/package-policy.json"},
		[]string{"root-policy.json", "tsconfig.json", "pkg/node_modules/base/compiler.json"})
	explicit := filepath.Join(root, "root-policy.json")
	expect(tracked(&explicit), []string{"pkg/tsconfig.json"}, []string{"pkg/package-policy.json"})
	write(t, filepath.Join(directory, "package.json"), "{}")
	if files := tracked(nil); len(files) != 0 {
		t.Errorf("a package root looks no higher: %v", files)
	}
}

func TestALocalCompilerConfigFollowsItsBases(t *testing.T) {
	root := realTemp(t)
	for name, text := range map[string]string{
		"app/tsconfig.json": `{"extends":"../base.json"}`, "app/main.ts": "", "base.json": `{"extends":"./strict.json"}`,
		"strict.json": `{}`, "next.json": `{}`, "policy.json": `{}`,
	} {
		write(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	app := filepath.Join(root, "app")
	policy := filepath.Join(root, "policy.json")
	config := newWatchConfig(app, &policy, Options{Cwd: app, Getenv: os.Getenv})
	expect := func(want ...string) {
		t.Helper()
		files, err := config.dependenciesForCheck()
		if err != nil || !slices.Equal(relativeTo(t, root, files), want) {
			t.Errorf("got %v %v, want %v", relativeTo(t, root, files), err, want)
		}
	}
	expect("base.json", "strict.json")
	if files, err := config.dependencies(); err != nil || len(files) != 0 {
		t.Errorf("settings: %v %v", files, err)
	}
	// The key may be written with an escape.
	write(t, filepath.Join(app, "tsconfig.json"), `{"\u0065xtends":"../next.json"}`)
	expect("next.json")
	write(t, filepath.Join(app, "tsconfig.json"), `{}`)
	expect()
}

func TestImplicitAndExplicitSettingsFiles(t *testing.T) {
	root := realTemp(t)
	json, jsonc := filepath.Join(root, lwconfig.ConfigFileName), filepath.Join(root, lwconfig.JSONCConfigFileName)
	options := Options{Cwd: root, Getenv: os.Getenv}
	config := newWatchConfig(root, nil, options)
	if !slices.Equal(config.files, []string{json, jsonc}) {
		t.Fatal(config.files)
	}
	for _, expected := range []string{jsonc, json} {
		write(t, expected, "// settings\n{}")
		if expected == json {
			write(t, json, "{}")
		}
		if _, err := config.dependencies(); err != nil || config.previous == nil {
			t.Fatal(config.previous, err)
		}
		previous, err := config.previous.Previous()
		if err != nil || previous.Filename != expected {
			t.Errorf("%+v %v", previous, err)
		}
	}
	if explicit := newWatchConfig(root, &jsonc, options); !slices.Equal(explicit.files, []string{jsonc}) {
		t.Error(explicit.files)
	}
}

func TestInheritedRulePacksAndTheirRepairs(t *testing.T) {
	root := realTemp(t)
	const pack = `{"version":1,"namespace":"team","rules":[{"id":"no-legacy","kind":"forbid-static-import",` +
		`"module":"legacy","message":"Avoid legacy."}]}`
	project, base := filepath.Join(root, "project"), filepath.Join(root, "base.json")
	first, second := filepath.Join(root, "first.loadwise-rules.json"), filepath.Join(root, "second.loadwise-rules.json")
	write(t, filepath.Join(project, lwconfig.ConfigFileName), `{"extends":"../base.json"}`)
	write(t, base, `{"rulePacks":["first.loadwise-rules.json"]}`)
	write(t, first, pack)
	config := newWatchConfig(project, nil, Options{Cwd: project, Getenv: os.Getenv})
	expect := func(want ...string) {
		t.Helper()
		files, err := config.dependencies()
		got := relativeTo(t, root, files)
		if err != nil || !slices.Equal(got, relativeTo(t, root, want)) {
			t.Errorf("got %v %v, want %v", got, err, relativeTo(t, root, want))
		}
	}
	expect(base, first)
	loaded := config.previous
	write(t, base, `{"rulePacks":["second.loadwise-rules.json"]}`)
	expect(base, first, second)
	write(t, second, "{")
	expect(base, first, second)
	if config.previous != loaded {
		t.Error("a broken pack replaced the last valid settings")
	}
	write(t, second, pack)
	expect(base, second)
	if config.previous == loaded {
		t.Error("the repaired settings were not taken")
	}
}

// A file the watch was asked to track is followed even inside a folder whose changes are otherwise ignored.
func TestATrackedFileInAnIgnoredFolderIsFollowed(t *testing.T) {
	directory := t.TempDir()
	tracked := filepath.Join(directory, "dist", "config.json")
	write(t, filepath.Join(directory, "source.txt"), "start")
	write(t, tracked, "{}")
	run := startSession(t, directory, formatJSON, func(watched *session) {
		watched.dependencyFiles = []string{tracked}
	})
	run.report("start")
	run.quiet(time.Second)
	write(t, tracked, `{"changed": true}`)
	run.report("start")
}

// A broken config keeps the last valid chain and follows only the parent it names now.
func TestABrokenConfigFollowsOnlyItsCurrentParent(t *testing.T) {
	root := realTemp(t)
	project := filepath.Join(root, "project")
	settings := filepath.Join(project, lwconfig.ConfigFileName)
	valid, replacement := filepath.Join(root, "valid.json"), filepath.Join(root, "replacement.json")
	write(t, settings, `{"extends":"../valid.json"}`)
	write(t, valid, "{}")
	config := newWatchConfig(project, nil, Options{Cwd: project, Getenv: os.Getenv})
	expect := func(want ...string) {
		t.Helper()
		files, err := config.dependencies()
		if got := relativeTo(t, root, files); err != nil || !slices.Equal(got, want) {
			t.Errorf("got %v %v, want %v", got, err, want)
		}
	}
	expect("valid.json")
	write(t, settings, `{"extends":"../missing.json"}`)
	expect("missing.json", "valid.json")
	write(t, settings, `{"extends":"../replacement.json"}`)
	expect("replacement.json", "valid.json")
	write(t, replacement, "{}")
	expect("replacement.json")
}

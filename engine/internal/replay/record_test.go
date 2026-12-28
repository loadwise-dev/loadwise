package replay

import (
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// link makes a symbolic link, or skips the test where the system does not let this user make one.
func link(t *testing.T, target string, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

// junction makes a Windows junction, the link a package manager makes without any privilege.
func junction(t *testing.T, target string, name string) {
	t.Helper()
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", name, target).CombinedOutput(); err != nil {
		t.Skipf("no junctions here: %v: %s", err, output)
	}
}

func TestALinkOnAnObservedPathIsFollowedAndWatched(t *testing.T) {
	type linker func(t *testing.T, target string, name string)
	kinds := []struct {
		name string
		make linker
		skip bool
	}{
		{name: "symbolic link", make: link},
		{name: "junction", make: junction, skip: runtime.GOOS != "windows"},
	}
	for _, kind := range kinds {
		t.Run(kind.name+" to a folder is pointed elsewhere", func(t *testing.T) {
			if kind.skip {
				t.Skip("not on this system")
			}
			sim := newSimulation(t)
			first := filepath.Dir(sim.write(filepath.Join(sim.outside, "first", "index.js"), "module.exports = 1\n"))
			second := filepath.Dir(sim.write(filepath.Join(sim.outside, "second", "index.js"), "module.exports = 2\n"))
			sim.mkdir(sim.path("node_modules"))
			linked := sim.path("node_modules/linked")
			kind.make(t, first, linked)
			settle()
			read := func() { observed.ReadFile(filepath.Join(linked, "index.js")) }
			sim.mustStore(read)
			sim.mustReplay(read)
			sim.remove(linked)
			kind.make(t, second, linked)
			sim.mustRun(read)
		})
		t.Run(kind.name+" to a folder whose file is edited", func(t *testing.T) {
			if kind.skip {
				t.Skip("not on this system")
			}
			sim := newSimulation(t)
			target := sim.write(filepath.Join(sim.outside, "first", "index.js"), "module.exports = 1\n")
			sim.mkdir(sim.path("node_modules"))
			linked := sim.path("node_modules/linked")
			kind.make(t, filepath.Dir(target), linked)
			settle()
			read := func() { observed.ReadFile(filepath.Join(linked, "index.js")) }
			sim.mustStore(read)
			sim.write(target, "module.exports = 11\n")
			sim.mustRun(read)
		})
		t.Run(kind.name+" to a listed folder gains a file", func(t *testing.T) {
			if kind.skip {
				t.Skip("not on this system")
			}
			sim := newSimulation(t)
			target := filepath.Dir(sim.write(filepath.Join(sim.outside, "first", "index.js"), "module.exports = 1\n"))
			linked := sim.path("linked")
			kind.make(t, target, linked)
			settle()
			read := func() { observed.ReadDir(linked) }
			sim.mustStore(read)
			sim.mustReplay(read)
			sim.write(filepath.Join(target, "new.js"), "")
			sim.mustRun(read)
		})
	}
}

func TestALinkToAFileIsFollowedAndWatched(t *testing.T) {
	sim := newSimulation(t)
	first := sim.write("first.js", "export const value = 1\n")
	second := sim.write("second.js", "export const value = 2\n")
	linked := sim.path("linked.js")
	link(t, first, linked)
	settle()
	read := func() { observed.ReadFile(linked) }
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(first, "export const value = 11\n")
	sim.mustRun(read)
	sim.settled(read)
	sim.remove(linked)
	link(t, second, linked)
	sim.mustRun(read)
}

func TestALinkThatLeadsNowhereIsWatchedForItsTarget(t *testing.T) {
	sim := newSimulation(t)
	target := sim.path("later.js")
	linked := sim.path("linked.js")
	link(t, target, linked)
	settle()
	read := func() { observed.Stat(linked) }
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(target, "")
	sim.mustRun(read)
}

func TestLinksThatPointAtEachOtherAreNotStored(t *testing.T) {
	sim := newSimulation(t)
	link(t, sim.path("two"), sim.path("one"))
	link(t, sim.path("one"), sim.path("two"))
	settle()
	sim.mustRefuse(func() { observed.Stat(sim.path("one")) }, "cannot be observed")
}

// fakeGit answers the queries of these tests in place of git.
var fakeGit struct {
	mutex   sync.Mutex
	answer  observed.Answer
	asked   int
	runner  string
	prepare sync.Once
}

func useFakeGit(t *testing.T, stdout string) {
	t.Helper()
	fakeGit.prepare.Do(func() {
		fakeGit.runner = "replay-test"
		observed.RegisterRunner(fakeGit.runner, func(string, []string, string) observed.Answer {
			fakeGit.mutex.Lock()
			defer fakeGit.mutex.Unlock()
			fakeGit.asked++
			return fakeGit.answer
		})
	})
	setFakeGit(observed.Answer{Stdout: stdout})
}

func setFakeGit(answer observed.Answer) {
	fakeGit.mutex.Lock()
	defer fakeGit.mutex.Unlock()
	fakeGit.answer = answer
}

// askGit is a check asking git, as the recording wrappers of the engine's git runners do.
func askGit(sim *simulation, args ...string) {
	observed.Asking(fakeGit.runner, sim.project, args, "")
	fakeGit.mutex.Lock()
	answer := fakeGit.answer
	fakeGit.mutex.Unlock()
	observed.Asked(fakeGit.runner, sim.project, args, "", answer)
}

func TestAGitAnswerIsAskedAgain(t *testing.T) {
	sim := newSimulation(t)
	useFakeGit(t, "main\n")
	read := func() { askGit(sim, "rev-parse", "--abbrev-ref", "HEAD") }
	sim.mustStore(read)
	sim.mustReplay(read)
	for _, changed := range []observed.Answer{
		{Stdout: "other\n"},
		{Stdout: "main\n", Stderr: "warning: something\n"},
		{Stdout: "main\n", Status: 128},
		{Stdout: "main\n", Failure: "timed out"},
	} {
		setFakeGit(changed)
		if replayed, _ := sim.run(read); replayed != nil {
			t.Errorf("replayed although git now answers %+v", changed)
		}
		// With the first answer back, the check is stored again unless its first result is still there.
		setFakeGit(observed.Answer{Stdout: "main\n"})
		sim.run(read)
		sim.mustReplay(read)
	}
}

func TestAGitQueryThatCannotBeRepeatedIsNotStored(t *testing.T) {
	cases := []struct {
		name   string
		ask    func(sim *simulation)
		reason string
	}{
		{name: "a query that walks the working tree", reason: "cannot follow", ask: func(sim *simulation) {
			askGit(sim, "status", "--porcelain")
		}},
		{name: "a listing of untracked files", reason: "cannot follow", ask: func(sim *simulation) {
			askGit(sim, "ls-files", "-z", "--others", "--exclude-standard")
		}},
		{name: "a query of the history", reason: "cannot follow", ask: func(sim *simulation) { askGit(sim, "diff", "HEAD~1") }},
		{name: "a query that timed out", reason: "did not finish", ask: func(sim *simulation) {
			setFakeGit(observed.Answer{Status: -1, Failure: "timed out"})
			askGit(sim, "rev-parse", "HEAD")
		}},
		{name: "a query that answered differently during the check", reason: "answered differently", ask: func(sim *simulation) {
			askGit(sim, "rev-parse", "HEAD")
			setFakeGit(observed.Answer{Stdout: "another\n"})
			askGit(sim, "rev-parse", "HEAD")
		}},
		{name: "a query recorded without being announced", reason: "cannot follow", ask: func(sim *simulation) {
			// Nothing worked out what such a query depends on, so nothing stands for it.
			observed.Asked(fakeGit.runner, sim.project, []string{"status", "--short"}, "", observed.Answer{})
		}},
		{name: "a query of an unknown runner", reason: "no runner", ask: func(sim *simulation) {
			observed.Asked("nobody", sim.project, []string{"rev-parse", "HEAD"}, "", observed.Answer{})
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sim := newSimulation(t)
			useFakeGit(t, "main\n")
			sim.mustRefuse(func() { test.ask(sim) }, test.reason)
		})
	}
}

func TestOnlyIndexReadingGitQueriesAreRepeatable(t *testing.T) {
	repeatable := [][]string{
		{"rev-parse", "--show-toplevel"},
		{"config", "--get", "core.excludesFile"},
		{"ls-files", "-s", "-v", "-z", "--cached", "--", "."},
		{"ls-files", "-z"},
	}
	for _, args := range repeatable {
		if !repeatableGit(args) {
			t.Errorf("git %v is not repeatable, want it to be", args)
		}
	}
	others := [][]string{
		nil,
		{"status"},
		{"diff", "--name-only"},
		{"log", "-1"},
		{"ls-files", "--others"},
		{"ls-files", "-z", "--modified"},
		{"ls-files", "-z", "--deleted", "--", "."},
		{"grep", "-l", "secret"},
		{"check-ignore", "file"},
	}
	for _, args := range others {
		if repeatableGit(args) {
			t.Errorf("git %v is repeatable, want it refused: it reads the working tree or the history", args)
		}
	}
}

// treeWalk is the first argument of the query the test model answers.
const treeWalk = "replay-test-walk"

var registerTreeWalk sync.Once

// useTreeWalkModel registers a model of "git replay-test-walk <file>": the answer is what the file holds.
func useTreeWalkModel() {
	registerTreeWalk.Do(func() {
		observed.RegisterModel(func(directory string, args []string) (observed.Answer, bool) {
			if len(args) != 2 || args[0] != treeWalk {
				return observed.Answer{}, false
			}
			content, err := observed.ReadFile(filepath.Join(directory, args[1]))
			if err != nil {
				return observed.Answer{Status: 1}, true
			}
			return observed.Answer{Stdout: string(content)}, true
		})
	})
}

func TestAQueryTheEngineCanAnswerItselfIsWatchedThroughItsOwnReads(t *testing.T) {
	useTreeWalkModel()
	sim := newSimulation(t)
	useFakeGit(t, "tracked\n")
	sim.write("listing", "tracked\n")
	settle()
	read := func() { askGit(sim, treeWalk, "listing") }
	sim.mustStore(read)
	sim.mustReplay(read)
	// Git is not asked again on a hit: the file the model read stands for its answer.
	sim.write("listing", "tracked\nuntracked\n")
	sim.mustRun(read)
}

func TestAQueryTheEngineAnswersDifferentlyIsNotStored(t *testing.T) {
	useTreeWalkModel()
	sim := newSimulation(t)
	useFakeGit(t, "tracked\nuntracked\n")
	sim.write("listing", "tracked\n")
	settle()
	sim.mustRefuse(func() { askGit(sim, treeWalk, "listing") }, "the engine's own listing does not")
}

// stalled is the first argument of a query whose model waits until the test lets it go.
const stalled = "replay-test-stall"

var stall struct {
	register sync.Once
	release  chan struct{}
}

func TestStoringThatStallsDoesNotHoldUpTheCheck(t *testing.T) {
	stall.register.Do(func() {
		observed.RegisterModel(func(_ string, args []string) (observed.Answer, bool) {
			if len(args) != 1 || args[0] != stalled {
				return observed.Answer{}, false
			}
			<-stall.release
			return observed.Answer{Stdout: "late\n"}, true
		})
	})
	stall.release = make(chan struct{})
	budget := storeBudget
	storeBudget = 20 * time.Millisecond
	defer func() { storeBudget = budget }()

	sim := newSimulation(t)
	useFakeGit(t, "late\n")
	attempt := Begin(sim.check)
	if attempt == nil || attempt.Stored() != nil {
		t.Fatal("the first check did not start recording")
	}
	askGit(sim, stalled)
	attempt.Store(Outcome{Stdout: storedOutput, Code: 1})
	if note := attempt.Note(); !strings.Contains(note, "took longer") {
		t.Errorf("the note is %q, want storing given up", note)
	}
	// The work ends before the next test starts a record of its own.
	close(stall.release)
	<-attempt.storing
}

// wordCount is a digester for these tests: a file is used only for the number of words in it.
func wordCount(path string, _ string) ([32]byte, bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256([]byte(strings.Join(strings.Fields(string(content)), " "))), true
}

func TestAFileUsedThroughADigesterIsComparedByWhatTheDigesterReads(t *testing.T) {
	observed.RegisterDigester("replay-test-words", wordCount)
	sim := newSimulation(t)
	file := sim.write("index", "one two three\n")
	settle()
	read := func() {
		observed.ReadFile(file)
		observed.ParsedBy(file, "replay-test-words", "")
	}
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(file, "one   two\tthree\n\n")
	sim.mustReplay(read)
	sim.write(file, "one two four\n")
	sim.mustRun(read)
	sim.settled(read)
	sim.remove(file)
	sim.mustRun(read)
}

func TestAnEffectIsHandedBackWithTheReplayedResult(t *testing.T) {
	sim := newSimulation(t)
	sim.check.Effects = []string{"refresh"}
	read := func() { observed.Did("refresh", "the folder") }
	sim.mustStore(read)
	replayed := sim.mustReplay(read)
	if want := []observed.Effect{{Name: "refresh", Argument: "the folder"}}; !slices.Equal(replayed.Effects, want) {
		t.Errorf("the replay hands back %v, want %v", replayed.Effects, want)
	}
	// An engine that cannot repeat an effect must not replay the result of one that could.
	sim.check.Effects = nil
	sim.mustRun(func() {})
}

func TestACheckThatCannotBeDescribedIsNotStored(t *testing.T) {
	sim := newSimulation(t)
	sim.mustRefuse(func() { observed.Taint("it asked the network") }, "it asked the network")
	sim.mustRefuse(func() { observed.FS().WriteFile(slash(sim.path("written.txt")), "") }, "a file was written")
}

func TestOnlyAFinishedCheckIsStored(t *testing.T) {
	for _, code := range []int{2, 3, 70, -1} {
		sim := newSimulation(t)
		attempt := Begin(sim.check)
		attempt.Store(Outcome{Code: code})
		if note := attempt.Note(); !strings.Contains(note, "exit code") || len(sim.entries()) != 0 {
			t.Errorf("exit code %d: the note is %q and the store holds %v, want a refusal", code, note, sim.entries())
		}
	}
	sim := newSimulation(t)
	attempt := Begin(sim.check)
	attempt.Cancel()
	if observed.Active() || len(sim.entries()) != 0 {
		t.Error("a cancelled check is still recording or left an entry")
	}
}

func TestOnlyOptionsKnownToBeRepeatableAreStored(t *testing.T) {
	storable := [][]string{
		{"check"},
		{"check", "src"},
		{"check", "--json"},
		{"check", "--format", "sarif"},
		{"check", "--format=github"},
		{"check", "--only", "perf,sec", "--skip", "a11y"},
		{"check", "--fail-on", "high", "--min-impact", "medium", "--confidence", "high"},
		{"check", "--config", "loadwise.json", "--ignore", "dist"},
		{"check", "--include-contextual", "--all-findings", "--concurrency", "2"},
		{"check", "--baseline", "baseline.json", "--report-unused-dismissals"},
	}
	for _, argv := range storable {
		if option := unstorableOption(argv); option != "" {
			t.Errorf("%v is refused for %s, want it stored", argv, option)
		}
	}
	unstorable := map[string][]string{
		"--online":          {"check", "--online"},
		"--staged":          {"check", "--staged"},
		"--uncommitted":     {"check", "--uncommitted"},
		"--changed-since":   {"check", "--changed-since", "main"},
		"--workspace":       {"check", "--workspace"},
		"--write-baseline":  {"check", "--json", "--write-baseline=baseline.json"},
		"--review":          {"check", "--review"},
		"--watch":           {"check", "--watch"},
		"--fix":             {"check", "--fix"},
		"--help":            {"check", "--help"},
		"-h":                {"check", "-h"},
		"--report-crashes":  {"check", "--report-crashes"},
		"--added-next-year": {"check", "--only", "perf", "--added-next-year"},
		"(not a check)":     {"fix"},
	}
	for want, argv := range unstorable {
		if option := unstorableOption(argv); option != want {
			t.Errorf("%v is refused for %q, want %q", argv, option, want)
		}
	}
	sim := newSimulation(t)
	sim.check.Argv = []string{"check", "--online"}
	sim.mustRefuse(func() {}, "--online")
}

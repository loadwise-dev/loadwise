package replay

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func TestReplayIsOffInCIAndWithNoCache(t *testing.T) {
	cases := []struct {
		optIn, noCache, ci string
		want               bool
	}{
		{optIn: "1", want: true},
		{optIn: "", want: enabledByDefault},
		{optIn: "0", want: enabledByDefault},
		{optIn: "true", want: enabledByDefault},
		{optIn: "1", noCache: "1", want: false},
		{optIn: "1", noCache: "0", want: true},
		{optIn: "1", ci: "true", want: false},
		{optIn: "1", ci: "1", want: false},
		{optIn: "1", ci: "false", want: false},
		{optIn: "", noCache: "1", want: false},
		{optIn: "", ci: "true", want: false},
	}
	for _, test := range cases {
		t.Setenv(optInVariable, test.optIn)
		t.Setenv(noCacheVariable, test.noCache)
		t.Setenv(ciVariable, test.ci)
		if got := Enabled(); got != test.want {
			t.Errorf("with %s=%q %s=%q %s=%q replay is on: %v, want %v", optInVariable, test.optIn, noCacheVariable, test.noCache,
				ciVariable, test.ci, got, test.want)
		}
	}
}

func TestReplayIsOffOnABuildServerThatDoesNotSetCI(t *testing.T) {
	t.Setenv(optInVariable, "1")
	t.Setenv(noCacheVariable, "")
	t.Setenv(ciVariable, "")
	for _, variable := range buildServerVariables {
		t.Setenv(variable, "")
	}
	if !Enabled() {
		t.Fatal("replay is off outside any build server")
	}
	for _, variable := range []string{"TF_BUILD", "JENKINS_URL", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID"} {
		t.Setenv(variable, "set")
		if Enabled() {
			t.Errorf("with %s set replay is on, want it off: that build server does not set %s", variable, ciVariable)
		}
		t.Setenv(variable, "")
	}
}

func TestAnythingOffNeitherLooksUpNorStores(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mustStore(read)
	stored := sim.entries()
	for _, variable := range []string{noCacheVariable, ciVariable} {
		t.Setenv(variable, "1")
		if Begin(sim.check) != nil || observed.Active() {
			t.Errorf("with %s=1 a check is looked up or recorded", variable)
		}
		t.Setenv(variable, "")
	}
	if now := sim.entries(); !slices.Equal(now, stored) {
		t.Errorf("the store went from %v to %v", stored, now)
	}
	var none *Attempt
	none.Store(Outcome{})
	none.Cancel()
	if none.Stored() != nil || none.Note() != "" {
		t.Error("a nil attempt has a result or a note")
	}
}

func TestAStoreThatCannotBeTrustedIsNotUsed(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mustStore(read)
	cases := map[string]func(check *Check){
		"the folder is not private":        func(check *Check) { check.Trusted = func() bool { return false } },
		"the folder is unknown":            func(check *Check) { check.Directory = "" },
		"the folder is relative":           func(check *Check) { check.Directory = filepath.Join("cache", "check-replay") },
		"the folder is inside the project": func(check *Check) { check.Directory = filepath.Join(sim.project, ".cache", "check-replay") },
		"the folder is inside a folder named as an argument": func(check *Check) {
			check.Argv = []string{"check", sim.outside}
			check.Directory = filepath.Join(sim.outside, "check-replay")
		},
	}
	for name, change := range cases {
		check := sim.check
		change(&check)
		if Begin(check) != nil || observed.Active() {
			t.Errorf("%s: the check is looked up or recorded", name)
		}
	}
}

func TestTheFolderMustStillBeTrustedWhenStoring(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	// Begin asks before and after it makes the folder; the third question comes when the result is stored.
	asked := 0
	sim.check.Trusted = func() bool {
		asked++
		return asked <= 2
	}
	sim.mustRefuse(read, "not private")
}

// keyVariations are checks that differ from the simulation's own in one thing a result depends on.
func keyVariations(sim *simulation) map[string]func(t *testing.T, check *Check) {
	return map[string]func(t *testing.T, check *Check){
		"another argument":        func(_ *testing.T, check *Check) { check.Argv = []string{"check", "--json"} },
		"the arguments reordered": func(_ *testing.T, check *Check) { check.Argv = []string{"check", "sec", "--only"} },
		"another working directory": func(_ *testing.T, check *Check) {
			check.Cwd = filepath.Join(sim.project, "src")
		},
		"another package root":      func(_ *testing.T, check *Check) { check.PackageRoot = filepath.Join(sim.base, "other") },
		"output to a terminal":      func(_ *testing.T, check *Check) { check.StdoutTTY, check.StdoutColumns = true, 80 },
		"errors to a terminal":      func(_ *testing.T, check *Check) { check.StderrTTY = true },
		"a variable for colour":     func(t *testing.T, _ *Check) { t.Setenv("NO_COLOR", "1") },
		"a variable forcing colour": func(t *testing.T, _ *Check) { t.Setenv("FORCE_COLOR", "1") },
		"another terminal type":     func(t *testing.T, _ *Check) { t.Setenv("TERM", "dumb-for-this-test") },
		"an agent's variable":       func(t *testing.T, _ *Check) { t.Setenv("LOADWISE_AGENT", "1") },
		"any Loadwise variable":     func(t *testing.T, _ *Check) { t.Setenv("LOADWISE_SOMETHING_NEW", "1") },
		"a variable nobody knows":   func(t *testing.T, _ *Check) { t.Setenv("REPLAY_TEST_UNKNOWN", "1") },
		"another search path": func(t *testing.T, _ *Check) {
			t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+sim.outside)
		},
		"another git configuration":  func(t *testing.T, _ *Check) { t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(sim.outside, "gitconfig")) },
		"a blank agent call id":      func(t *testing.T, _ *Check) { t.Setenv("CODEX_TOOL_CALL_ID", " ") },
		"a first agent call id":      func(t *testing.T, _ *Check) { t.Setenv("CODEX_TOOL_CALL_ID", "call-1") },
		"the entry limit":            func(t *testing.T, _ *Check) { t.Setenv(maxEntriesVariable, "7") },
		"a home folder for the user": func(t *testing.T, _ *Check) { t.Setenv("HOME", sim.outside) },
	}
}

func TestACheckStartedDifferentlyHasItsOwnResult(t *testing.T) {
	// A terminal or agent can already set the values the variations introduce.
	for _, name := range []string{
		"NO_COLOR", "FORCE_COLOR", "TERM", "CODEX_TOOL_CALL_ID", "LOADWISE_AGENT",
		"LOADWISE_SOMETHING_NEW", "REPLAY_TEST_UNKNOWN", maxEntriesVariable,
	} {
		t.Setenv(name, "")
	}
	sim := newSimulation(t)
	sim.check.Argv = []string{"check", "--only", "sec"}
	sim.mkdir(sim.path("src"))
	settle()
	read := func() { observed.ReadDir(sim.project) }
	sim.mustStore(read)
	sim.mustReplay(read)
	for name, change := range keyVariations(sim) {
		t.Run(name, func(t *testing.T) {
			varied := *sim
			varied.t = t
			change(t, &varied.check)
			varied.mustRun(read)
		})
	}
}

func TestTerminalWidthIsPartOfTheResult(t *testing.T) {
	sim := newSimulation(t)
	sim.check.StdoutTTY, sim.check.StdoutColumns = true, 120
	read := func() {}
	sim.mustStore(read)
	sim.mustReplay(read)
	narrow := *sim
	narrow.check.StdoutColumns = 80
	narrow.mustRun(read)
	// A width that nothing prints with must not split the results of a check whose output is not a terminal.
	piped, other := *sim, *sim
	piped.check.StdoutTTY, other.check.StdoutTTY = false, false
	other.check.StdoutColumns = 80
	piped.mustStore(read)
	other.mustReplay(read)
}

func TestVariablesThatNeverReachTheOutputDoNotSplitResults(t *testing.T) {
	sim := newSimulation(t)
	t.Setenv("CODEX_TOOL_CALL_ID", "call-1")
	read := func() {}
	sim.mustStore(read)
	t.Setenv("CODEX_TOOL_CALL_ID", "call-2")
	t.Setenv("OLDPWD", sim.outside)
	t.Setenv("PWD", sim.outside)
	t.Setenv("SHLVL", "7")
	t.Setenv("_", "something")
	t.Setenv("LOADWISE_CHECK_TIMINGS", filepath.Join(sim.outside, "timings.txt"))
	sim.mustReplay(read)
}

func TestANameOfAVariableIsCaseBlindOnlyOnWindows(t *testing.T) {
	upper := keyedEnvironment([]string{"Path=a", "lower=b"})
	want := []string{"Path=a", "lower=b"}
	if runtime.GOOS == "windows" {
		want = []string{"LOWER=b", "PATH=a"}
	}
	if !slices.Equal(upper, want) {
		t.Errorf("the keyed environment is %v, want %v", upper, want)
	}
}

// The Node launcher names a new file for every run that could ask it for something; the check only writes to it.
func TestTheLauncherRequestFileCountsOnlyAsSetOrNot(t *testing.T) {
	first := keyedEnvironment([]string{"LOADWISE_LAUNCHER_REQUEST=" + filepath.Join(t.TempDir(), "a folder", "request.json")})
	second := keyedEnvironment([]string{"LOADWISE_LAUNCHER_REQUEST=" + filepath.Join(t.TempDir(), "request.json")})
	if !slices.Equal(first, second) {
		t.Errorf("two runs have different keys: %v and %v", first, second)
	}
	if without := keyedEnvironment(nil); slices.Equal(first, without) {
		t.Error("a run that nothing can ask the launcher shares the key of one that can")
	}
}

// entryPath is the one entry file of the store.
func (sim *simulation) entryPath() string {
	sim.t.Helper()
	names := sim.entries()
	if len(names) != 1 || !entryName.MatchString(names[0]) {
		sim.t.Fatalf("the store holds %v, want one entry", names)
	}
	return filepath.Join(sim.check.Directory, names[0])
}

func TestADamagedEntryIsNotReplayedAndIsReplaced(t *testing.T) {
	damages := map[string]func(content []byte) []byte{
		"truncated":           func(content []byte) []byte { return content[:len(content)/2] },
		"empty":               func([]byte) []byte { return nil },
		"cut short by a byte": func(content []byte) []byte { return content[:len(content)-1] },
		"a byte added":        func(content []byte) []byte { return append(content, 0) },
		"another magic":       func(content []byte) []byte { return append([]byte("LWREPLAY0\n"), content[len(entryMagic):]...) },
		"a bit of the output": func(content []byte) []byte {
			return flipped(content, len(entryMagic)+digestSize+digestSize+momentSize+3)
		},
		"a bit of the time":    func(content []byte) []byte { return flipped(content, len(entryMagic)+digestSize+digestSize+1) },
		"a bit of the sum":     func(content []byte) []byte { return flipped(content, len(entryMagic)+1) },
		"a bit of a digest":    func(content []byte) []byte { return flipped(content, len(content)-1) },
		"a bit in the middle":  func(content []byte) []byte { return flipped(content, len(content)/2) },
		"something else whole": func([]byte) []byte { return []byte("{\"findings\":[]}\n") },
	}
	for name, damage := range damages {
		t.Run(name, func(t *testing.T) {
			sim := newSimulation(t)
			read := sim.typicalCheck()
			sim.mustStore(read)
			file := sim.entryPath()
			content, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, damage(slices.Clone(content)), privateFile); err != nil {
				t.Fatal(err)
			}
			if note := sim.mustRun(read); note != "" {
				t.Fatalf("the rerun was not stored: %s", note)
			}
			sim.mustReplay(read)
		})
	}
}

func flipped(content []byte, at int) []byte {
	content[at] ^= 0x10
	return content
}

func TestAnEntryUnderAnotherKeysNameIsNotReplayed(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mustStore(read)
	content, err := os.ReadFile(sim.entryPath())
	if err != nil {
		t.Fatal(err)
	}
	other := *sim
	other.check.Argv = []string{"check", "--json"}
	key, err := keyOf(other.check)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entryFile(sim.check.Directory, key), content, privateFile); err != nil {
		t.Fatal(err)
	}
	other.mustRun(read)
}

func TestAnEntryThatIsNotAPlainPrivateFileIsNotReplayed(t *testing.T) {
	cases := map[string]func(t *testing.T, file string){
		"it has a second name": func(t *testing.T, file string) {
			if err := os.Link(file, file+".copy"); err != nil {
				t.Skipf("no hard links here: %v", err)
			}
		},
		"it is a link": func(t *testing.T, file string) {
			moved := filepath.Join(filepath.Dir(filepath.Dir(file)), "elsewhere.lwr")
			if err := os.Rename(file, moved); err != nil {
				t.Fatal(err)
			}
			link(t, moved, file)
		},
		"it is a folder": func(t *testing.T, file string) {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(file, 0o700); err != nil {
				t.Fatal(err)
			}
		},
	}
	if runtime.GOOS != "windows" {
		cases["others can read it"] = func(t *testing.T, file string) {
			if err := os.Chmod(file, 0o640); err != nil {
				t.Fatal(err)
			}
		}
		cases["others can write it"] = func(t *testing.T, file string) {
			if err := os.Chmod(file, 0o602); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			sim := newSimulation(t)
			read := sim.typicalCheck()
			sim.mustStore(read)
			file := sim.entryPath()
			change(t, file)
			sim.mustRun(read)
		})
	}
}

// restamp rewrites the one stored entry as the result of a check that started at the given time.
func (sim *simulation) restamp(created time.Time) {
	sim.t.Helper()
	file := sim.entryPath()
	content, err := os.ReadFile(file)
	if err != nil {
		sim.t.Fatal(err)
	}
	stored, err := decodeEntry(content)
	if err != nil {
		sim.t.Fatal(err)
	}
	stored.created = created
	if err := os.WriteFile(file, stored.encode(), privateFile); err != nil {
		sim.t.Fatal(err)
	}
}

func TestAStoredResultIsReplayedForADayOnly(t *testing.T) {
	ages := map[string]time.Duration{"an hour short of a day": maxAge - time.Hour, "an hour more than a day": maxAge + time.Hour,
		"stored before the clock was set back": -time.Hour}
	for name, age := range ages {
		t.Run(name, func(t *testing.T) {
			sim := newSimulation(t)
			read := sim.typicalCheck()
			sim.mustStore(read)
			sim.restamp(time.Now().Add(-age))
			if age >= 0 && age <= maxAge {
				sim.mustReplay(read)
				return
			}
			attempt := Begin(sim.check)
			if attempt == nil || attempt.Stored() != nil {
				t.Fatal("the result was replayed, want the check to run: a stale result would have been shown")
			}
			attempt.Cancel()
			if !strings.Contains(attempt.Note(), "older than") {
				t.Errorf("the check ran because %q", attempt.Note())
			}
			if left := sim.entries(); len(left) != 0 {
				t.Errorf("the store still holds %v", left)
			}
			// The check that ran in its place is stored and replayed like any other.
			sim.mustStore(read)
			sim.mustReplay(read)
		})
	}
}

func TestOldEntriesAreRemovedAndOtherFilesLeftAlone(t *testing.T) {
	sim := newSimulation(t)
	t.Setenv(maxEntriesVariable, "3")
	read := func() {}
	// The store's folder is made closed to other accounts; one made any other way may not be used.
	if _, err := prepare(sim.check.Directory); err != nil {
		t.Fatal(err)
	}
	foreign := sim.write(filepath.Join(sim.check.Directory, "notes.txt"), "not an entry")
	crashed := sim.write(filepath.Join(sim.check.Directory, "."+hex.EncodeToString(make([]byte, digestSize))+".lwr.0123456789abcdef.tmp"), "half")
	recent := sim.write(filepath.Join(sim.check.Directory, "."+hex.EncodeToString(make([]byte, digestSize))+".lwr.fedcba9876543210.tmp"), "half")
	// A store's temporary file is as private as its entry, which is what eviction looks for.
	for _, temporary := range []string{crashed, recent} {
		if err := os.Chmod(temporary, privateFile); err != nil {
			t.Fatal(err)
		}
	}
	longAgo := time.Now().Add(-2 * abandonedAfter)
	if err := os.Chtimes(crashed, longAgo, longAgo); err != nil {
		t.Fatal(err)
	}
	checks := make([]simulation, 5)
	for index := range checks {
		checks[index] = *sim
		checks[index].check.Argv = []string{"check", "--only", "rule-" + strconv.Itoa(index)}
		checks[index].mustStore(read)
		// The order of use is kept in the files' times.
		time.Sleep(freshMargin)
	}
	for index := range checks {
		key, err := keyOf(checks[index].check)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := load(sim.check.Directory, key); (err == nil) != (index >= 2) {
			t.Errorf("the entry of check %d: %v, want only the three newest kept", index, err)
		}
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("a file that is not an entry was removed: %v", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Errorf("the temporary file of a store that may still run was removed: %v", err)
	}
	if _, err := os.Stat(crashed); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the temporary file of a crashed store is still there (%v)", err)
	}
}

func TestAReplayRenewsItsEntry(t *testing.T) {
	sim := newSimulation(t)
	t.Setenv(maxEntriesVariable, "2")
	read := func() {}
	first, second, third := *sim, *sim, *sim
	first.check.Argv = []string{"check", "--only", "first"}
	second.check.Argv = []string{"check", "--only", "second"}
	third.check.Argv = []string{"check", "--only", "third"}
	first.mustStore(read)
	time.Sleep(freshMargin)
	second.mustStore(read)
	time.Sleep(freshMargin)
	first.mustReplay(read)
	time.Sleep(freshMargin)
	third.mustStore(read)
	first.mustReplay(read)
	second.mustRun(read)
}

func TestTheEntryLimitFollowsTheScanCachesRule(t *testing.T) {
	cases := map[string]int{"": defaultMaxEntries, "5": 5, "0": defaultMaxEntries, "-3": defaultMaxEntries, "many": defaultMaxEntries,
		"1.5": defaultMaxEntries, " 5": defaultMaxEntries, "5000": maximumMaxEntries, "99999999999999999999": defaultMaxEntries}
	for configured, want := range cases {
		t.Setenv(maxEntriesVariable, configured)
		if got := maxEntries(); got != want {
			t.Errorf("%s=%q keeps %d entries, want %d", maxEntriesVariable, configured, got, want)
		}
	}
}

// Two checks of the same key may store at once, and a third may look the result up meanwhile: a reader gets a whole
// entry or none, never a mix, and a whole entry is left at the end.
func TestChecksStoringAtOnceLeaveOneWholeEntry(t *testing.T) {
	sim := newSimulation(t)
	if _, err := prepare(sim.check.Directory); err != nil {
		t.Fatal(err)
	}
	key, err := keyOf(sim.check)
	if err != nil {
		t.Fatal(err)
	}
	const writers, rounds = 4, 25
	contents := make([][]byte, writers)
	for writer := range contents {
		contents[writer] = (&entry{key: key, outcome: Outcome{Stdout: string(make([]byte, 1<<16)) + strconv.Itoa(writer)}}).encode()
	}
	var group sync.WaitGroup
	var saved, damaged sync.Map
	done := make(chan struct{})
	for writer := range writers {
		group.Go(func() {
			for range rounds {
				if save(sim.check.Directory, key, contents[writer]) == nil {
					saved.Store(writer, true)
				}
			}
		})
	}
	var readers sync.WaitGroup
	for range 2 {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				if _, err := load(sim.check.Directory, key); errors.Is(err, errCorrupt) {
					damaged.Store(err.Error(), true)
				}
			}
		})
	}
	group.Wait()
	close(done)
	readers.Wait()
	damaged.Range(func(reason, _ any) bool {
		t.Errorf("a reader saw a damaged entry: %v", reason)
		return true
	})
	count := 0
	saved.Range(func(_, _ any) bool {
		count++
		return true
	})
	if count == 0 {
		t.Error("no store succeeded")
	}
	if _, err := load(sim.check.Directory, key); err != nil {
		t.Errorf("the entry left behind cannot be read: %v", err)
	}
	evict(sim.check.Directory, entryFile(sim.check.Directory, key))
	if names := sim.entries(); len(names) != 1 {
		t.Errorf("the store holds %v, want the one entry and no temporary file of a finished store", names)
	}
}

// A store that dies between writing and renaming leaves a temporary file: the next check neither reads it nor
// trips over it.
func TestACrashWhileStoringLeavesNothingThatIsRead(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mustStore(read)
	content, err := os.ReadFile(sim.entryPath())
	if err != nil {
		t.Fatal(err)
	}
	sim.remove(sim.entryPath())
	key, err := keyOf(sim.check)
	if err != nil {
		t.Fatal(err)
	}
	half := filepath.Join(sim.check.Directory, "."+filepath.Base(entryFile(sim.check.Directory, key))+".0011223344556677.tmp")
	if err := os.WriteFile(half, content[:len(content)/3], privateFile); err != nil {
		t.Fatal(err)
	}
	if note := sim.mustRun(read); note != "" {
		t.Fatalf("the rerun was not stored: %s", note)
	}
	sim.mustReplay(read)
}

func TestDecodeLargeTextList(t *testing.T) {
	const count = 4096
	values := make([]string, count)
	values[count-1] = "last"
	encoded := encoder{file: make([]byte, count+32)}
	encoded.texts(values)
	input := decoder{rest: encoded.file[:encoded.size]}
	if got := input.texts(); input.failed || len(input.rest) != 0 || !slices.Equal(got, values) {
		t.Fatal("large text list did not round-trip")
	}

	input = decoder{rest: encoded.file[:encoded.size-1]}
	if got := input.texts(); !input.failed || got != nil {
		t.Fatal("truncated list returned partial values")
	}
}

func TestTheEntryFormatRoundTrips(t *testing.T) {
	original := &entry{
		key:     [digestSize]byte{1, 2, 3},
		created: time.Unix(1_800_000_000, 123_456_789),
		outcome: Outcome{Stdout: "out\n", Stderr: "err\n", Code: 1},
		manifest: manifest{
			directories: []directory{{path: "/project", depth: depthSwept, names: []string{"a", "b"}, digest: [32]byte{9}},
				{path: "/home", depth: depthNames, names: []string{}, absent: []string{"tsconfig.json"}, digest: [32]byte{8}}},
			parsed:  []parsedFile{{directory: "/project/.git", name: "index", digester: "git-index", option: "x", stamp: [32]byte{7}, content: [32]byte{6}}},
			queries: []observed.Query{{Runner: "plan/files", Directory: "/project", Args: []string{"rev-parse", "HEAD"}, Options: "o", Answer: [32]byte{5}}},
			effects: []observed.Effect{{Name: "editor-refresh", Argument: "/project"}},
		},
	}
	encoded := original.encode()
	decoded, err := decodeEntry(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded.encode()) != string(encoded) {
		t.Error("an entry does not decode to what was encoded")
	}
	for cut := range len(encoded) {
		if _, err := decodeEntry(encoded[:cut]); err == nil {
			t.Fatalf("an entry cut to %d bytes decodes", cut)
		}
	}
}

func TestOversizedReportSkipsManifestWork(t *testing.T) {
	half := strings.Repeat("x", maxEntryBytes/2)
	attempt := &Attempt{check: Check{Argv: []string{"check"}}, started: time.Now()}
	var steps string
	err := attempt.store(&observed.Record{}, nil, Outcome{Stdout: half, Stderr: half}, &steps)
	if err == nil || !strings.Contains(err.Error(), "larger than") || steps != "" {
		t.Fatalf("oversized report: got %v after %q", err, steps)
	}
}

func TestEntrySizeLimitIncludesTheManifest(t *testing.T) {
	const nameLength = 1024
	name := strings.Repeat("x", nameLength)
	names := make([]string, maxEntryBytes/nameLength)
	for index := range names {
		names[index] = name
	}
	stored := &entry{manifest: manifest{directories: []directory{{path: "/project", names: names}}}}
	if content := stored.encode(); content != nil {
		t.Fatalf("encoded an oversized manifest of %d bytes", len(content))
	}
	stored.manifest.directories[0].names = names[:1]
	decoded, err := decodeEntry(stored.encode())
	if err != nil || len(decoded.manifest.directories) != 1 || !slices.Equal(decoded.manifest.directories[0].names, names[:1]) {
		t.Fatalf("a small manifest did not round trip: %v", err)
	}
}

func BenchmarkReplayEntry(benchmark *testing.B) {
	const reportSize = 1 << 20
	const line = "finding\n"
	stored := &entry{
		created: time.Now(),
		outcome: Outcome{Stdout: strings.Repeat(line, reportSize/len(line)), Stderr: "coverage note\n"},
		manifest: manifest{directories: []directory{{
			path: "/project", names: []string{"index.ts", "tsconfig.json"}, depth: depthSwept,
		}}},
	}
	content := stored.encode()
	benchmark.Run("encode", func(benchmark *testing.B) {
		benchmark.ReportAllocs()
		for benchmark.Loop() {
			if len(stored.encode()) != len(content) {
				benchmark.Fatal("encoded length changed")
			}
		}
	})
	benchmark.Run("load", func(benchmark *testing.B) {
		directory, err := prepare(filepath.Join(benchmark.TempDir(), "store"))
		if err != nil {
			benchmark.Fatal(err)
		}
		if err := save(directory, stored.key, content); err != nil {
			benchmark.Fatal(err)
		}
		benchmark.ReportAllocs()
		for benchmark.Loop() {
			got, err := load(directory, stored.key)
			if err != nil || got.outcome != stored.outcome {
				benchmark.Fatalf("replay changed the outcome: %v", err)
			}
		}
	})
}

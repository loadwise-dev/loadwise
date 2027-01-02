package replay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// Use the check start that trustedBefore accepts directly. Advancing the
// process clock would leave real filesystem stamps and entry ages behind.
func TestTrustedBeforeBoundary(t *testing.T) {
	base := t.TempDir()
	if !trustedVolume(base) {
		t.Skip("unsupported volume")
	}
	for _, sample := range []struct {
		name   string
		stamp  time.Time
		margin time.Duration
	}{
		{"coarse", time.Unix(1000, 0), coarseMargin},
		{"fine", time.Unix(1000, 1), freshMargin},
	} {
		t.Run(sample.name, func(t *testing.T) {
			facts := newFacts()
			facts.time(base, 0, sample.stamp.UnixNano())
			boundary := sample.stamp.Add(sample.margin)
			if _, err := facts.trustedBefore(boundary); err == nil {
				t.Fatal("accepted a stamp at the freshness boundary")
			}
			if _, err := facts.trustedBefore(boundary.Add(time.Nanosecond)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// simulation stands in for `loadwise check` in these tests: a check is a function that reads through
// internal/observed, as the engine does, between Begin and Store. The tests then change the disk and ask whether the
// next check is answered from the store.
type simulation struct {
	t *testing.T
	// base holds everything; project is the checked folder and outside a folder beside it.
	base, project, outside string
	check                  Check
	stdout                 string
	facts                  []byte
	// reads counts the checks that really ran.
	reads int
}

const (
	storedOutput = "the stored result\n"
	// storeAttempts bounds the waiting for a quiet moment: a busy machine keeps touching the temporary folder.
	storeAttempts = 80
)

// newSimulation makes the folders and turns replay on. The tests of this package run one at a time: the record of a
// check and the environment are the process's.
func newSimulation(t *testing.T) *simulation {
	t.Helper()
	base := t.TempDir()
	if !trustedVolume(base) {
		t.Skipf("the time stamps of the volume of %s are not trusted", base)
	}
	t.Setenv(optInVariable, "1")
	t.Setenv(noCacheVariable, "")
	t.Setenv(ciVariable, "")
	for _, variable := range buildServerVariables {
		t.Setenv(variable, "")
	}
	sim := &simulation{t: t, base: base, project: filepath.Join(base, "home", "project"), outside: filepath.Join(base, "home", "outside")}
	sim.stdout = storedOutput
	sim.check = Check{
		Cwd:         sim.project,
		Argv:        []string{"check"},
		PackageRoot: filepath.Join(base, "package"),
		Directory:   filepath.Join(base, "cache", "check-replay"),
		Trusted:     func() bool { return true },
	}
	sim.mkdir(sim.project)
	sim.mkdir(sim.outside)
	return sim
}

func (sim *simulation) mkdir(path string) {
	sim.t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		sim.t.Fatal(err)
	}
}

// write puts content in the file below the project, or at an absolute path.
func (sim *simulation) write(name string, content string) string {
	sim.t.Helper()
	path := sim.path(name)
	sim.mkdir(filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		sim.t.Fatal(err)
	}
	return path
}

func (sim *simulation) path(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(sim.project, filepath.FromSlash(name))
}

func (sim *simulation) remove(name string) {
	sim.t.Helper()
	if err := os.RemoveAll(sim.path(name)); err != nil {
		sim.t.Fatal(err)
	}
}

func (sim *simulation) rename(from string, to string) {
	sim.t.Helper()
	if err := os.Rename(sim.path(from), sim.path(to)); err != nil {
		sim.t.Fatal(err)
	}
}

// run is one check: answered from the store, or run by reading and then stored. note is why it was not replayed
// or, having run, why it was not stored.
func (sim *simulation) run(read func()) (replayed *Stored, note string) {
	sim.t.Helper()
	attempt := Begin(sim.check)
	if attempt == nil {
		sim.t.Fatal("Begin returned nil: replay is off for this check")
	}
	if found := attempt.Stored(); found != nil {
		return found, ""
	}
	sim.reads++
	read()
	attempt.SetFacts(sim.facts)
	attempt.Store(Outcome{Stdout: sim.stdout, Code: 1})
	return nil, attempt.Note()
}

// mustStore runs the check until its result is stored: a result is refused while anything it read changed too
// shortly before the check for its time stamp to be trusted.
func (sim *simulation) mustStore(read func()) {
	sim.t.Helper()
	refusals := map[string]int{}
	givenUp := false
	for range storeAttempts {
		replayed, note := sim.run(read)
		if replayed != nil && givenUp {
			// On a busy machine an earlier attempt was given up and then finished storing by itself.
			return
		}
		if replayed != nil {
			sim.t.Fatal("the check was replayed, want it to run")
		}
		if note == "" {
			return
		}
		// Any refusal may pass: a virus scanner holding the new entry is one, as is a stamp still too fresh.
		refusals[note]++
		givenUp = givenUp || strings.Contains(note, overBudget) || strings.Contains(note, wouldExceedBudget)
		time.Sleep(freshMargin)
	}
	sim.t.Fatalf("the result was never stored: %v", refusals)
}

// settled checks until the result of what is on disk now is in the store. The check before it may have stored that
// result already, when the change it saw was old enough by then.
func (sim *simulation) settled(read func()) {
	sim.t.Helper()
	note := ""
	for range storeAttempts {
		var replayed *Stored
		if replayed, note = sim.run(read); replayed != nil || note == "" {
			return
		}
		time.Sleep(freshMargin)
	}
	sim.t.Fatalf("the result was never stored: %s", note)
}

// mustReplay asserts that the next check is answered from the store with the stored result.
func (sim *simulation) mustReplay(read func()) *Stored {
	sim.t.Helper()
	replayed, _ := sim.run(read)
	if replayed == nil {
		_, note := sim.run(read)
		sim.t.Fatalf("the check ran, want it replayed (a second try said: %q)", note)
	}
	if replayed.Stdout != sim.stdout || replayed.Code != 1 {
		sim.t.Fatalf("replayed %+v, want the stored result", replayed.Outcome)
	}
	return replayed
}

// mustRun asserts that the next check is not answered from the store, and returns why its result was not stored
// in turn ("" when it was).
func (sim *simulation) mustRun(read func()) string {
	sim.t.Helper()
	replayed, note := sim.run(read)
	if replayed != nil {
		sim.t.Fatal("the check was replayed, want it to run: a stale result would have been shown")
	}
	return note
}

// mustRefuse asserts that the check runs and that its result is not stored, for a reason holding the given words.
func (sim *simulation) mustRefuse(read func(), reason string) {
	sim.t.Helper()
	note := sim.mustRun(read)
	if !strings.Contains(note, "not stored") || !strings.Contains(note, reason) {
		sim.t.Fatalf("the note is %q, want a refusal that says %q", note, reason)
	}
	if entries := sim.entries(); len(entries) != 0 {
		sim.t.Fatalf("the store holds %v, want nothing", entries)
	}
}

// entries are the names of the files in the store.
func (sim *simulation) entries() []string {
	listed, err := os.ReadDir(sim.check.Directory)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(listed))
	for _, item := range listed {
		names = append(names, item.Name())
	}
	return names
}

// settle waits until what was just written is old enough for its time stamp to be trusted.
func settle() {
	time.Sleep(2 * freshMargin)
}

// slash is a path as the compiler's file system names it.
func slash(path string) string {
	return filepath.ToSlash(path)
}

// typicalCheck writes a project and returns a check that reads it the ways a real check does: file contents,
// listings inside and outside the project, existence probes that find nothing, and files above the project.
func (sim *simulation) typicalCheck() func() {
	sim.write("src/app.js", "export const answer = 1\n")
	sim.write("src/unread.js", "export const other = 2\n")
	sim.write("node_modules/known/package.json", `{"name":"known"}`)
	sim.write("node_modules/known/unread.js", "module.exports = 3\n")
	sim.write(filepath.Join(sim.outside, "settings.json"), `{"rule":true}`)
	sim.write(filepath.Join(sim.outside, "listed", "one.txt"), "one\n")
	settle()
	disk := observed.FS()
	return func() {
		observed.ReadFile(sim.path("src/app.js"))
		observed.ReadDir(sim.path("src"))
		observed.Stat(sim.path("missing.json"))
		disk.FileExists(slash(sim.path("src/app.ts")))
		disk.DirectoryExists(slash(sim.path("node_modules/absent")))
		disk.ReadFile(slash(sim.path("node_modules/known/package.json")))
		disk.ReadFile(slash(sim.path("deep/er/missing.json")))
		observed.ReadFile(filepath.Join(sim.outside, "settings.json"))
		observed.Stat(filepath.Join(sim.outside, "absent.json"))
		observed.ReadDir(filepath.Join(sim.outside, "listed"))
		observed.Stat(filepath.Join(filepath.Dir(sim.project), "tsconfig.json"))
		observed.Stat(filepath.Join(sim.base, "package.json"))
	}
}

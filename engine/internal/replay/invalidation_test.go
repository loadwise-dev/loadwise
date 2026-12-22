package replay

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func TestAnUnchangedCheckIsReplayed(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mustStore(read)
	ran := sim.reads
	sim.mustReplay(read)
	sim.mustReplay(read)
	if sim.reads != ran {
		t.Errorf("the check read the disk %d times after it was stored, want none", sim.reads-ran)
	}
}

// keepTimes rewrites a file with content of the same length and puts its modification time back, so that only the
// change time, which no program can set, tells the two versions apart.
func keepTimes(t *testing.T, path string, content string) {
	t.Helper()
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(content)) != before.Size() {
		t.Fatalf("the new content has %d bytes, the file %d", len(content), before.Size())
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func TestAChangeToWhatTheCheckReadIsNotReplayed(t *testing.T) {
	caseInsensitive := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	cases := []struct {
		name   string
		change func(sim *simulation)
		skip   bool
	}{
		{name: "a file it read is edited", change: func(sim *simulation) { sim.write("src/app.js", "export const answer = 12345\n") }},
		{name: "a file it read is rewritten with the same bytes", change: func(sim *simulation) { sim.write("src/app.js", "export const answer = 1\n") }},
		{name: "a file it read changes and keeps its size and modification time", change: func(sim *simulation) {
			keepTimes(sim.t, sim.path("src/app.js"), "export const answer = 2\n")
		}},
		{name: "a file it read is deleted", change: func(sim *simulation) { sim.remove("src/app.js") }},
		{name: "a file it read is renamed", change: func(sim *simulation) { sim.rename("src/app.js", "src/main.js") }},
		{name: "a file it read is renamed to another case", skip: !caseInsensitive, change: func(sim *simulation) {
			sim.rename("src/app.js", "src/App.js")
		}},
		{name: "a file it read is replaced by another file with older times", change: func(sim *simulation) {
			sim.rename("src/unread.js", "src/app.js")
		}},
		{name: "a file it read becomes a folder", change: func(sim *simulation) {
			sim.remove("src/app.js")
			sim.mkdir(sim.path("src/app.js"))
		}},
		{name: "a file it did not read in a project folder it listed is edited", change: func(sim *simulation) {
			sim.write("src/unread.js", "export const other = 22\n")
		}},
		{name: "a file appears in a project folder it listed", change: func(sim *simulation) { sim.write("src/new.js", "") }},
		{name: "a file is deleted from a project folder it listed", change: func(sim *simulation) { sim.remove("src/unread.js") }},
		{name: "a folder appears in a project folder it listed", change: func(sim *simulation) { sim.mkdir(sim.path("src/nested")) }},
		{name: "a file it looked up and did not find appears", change: func(sim *simulation) { sim.write("missing.json", "{}") }},
		{name: "a folder appears under the name of a file it did not find", change: func(sim *simulation) {
			sim.mkdir(sim.path("missing.json"))
		}},
		{name: "a file a resolver probed beside another appears", change: func(sim *simulation) { sim.write("src/app.ts", "") }},
		{name: "a package it did not find is installed", change: func(sim *simulation) {
			sim.write("node_modules/absent/package.json", "{}")
		}},
		{name: "a file below folders that did not exist appears", change: func(sim *simulation) {
			sim.write("deep/er/missing.json", "{}")
		}},
		{name: "a file it read in node_modules is edited", change: func(sim *simulation) {
			sim.write("node_modules/known/package.json", `{"name":"known","version":"2"}`)
		}},
		{name: "a file it read outside the project is edited", change: func(sim *simulation) {
			sim.write(filepath.Join(sim.outside, "settings.json"), `{"rule":false}`)
		}},
		{name: "a file it did not find outside the project appears", change: func(sim *simulation) {
			sim.write(filepath.Join(sim.outside, "absent.json"), "{}")
		}},
		{name: "a file appears in a folder it listed outside the project", change: func(sim *simulation) {
			sim.write(filepath.Join(sim.outside, "listed", "two.txt"), "two\n")
		}},
		{name: "a file becomes a folder in a folder it listed outside the project", change: func(sim *simulation) {
			sim.remove(filepath.Join(sim.outside, "listed", "one.txt"))
			sim.mkdir(filepath.Join(sim.outside, "listed", "one.txt"))
		}},
		{name: "a config file appears in the folder above the project", change: func(sim *simulation) {
			sim.write(filepath.Join(filepath.Dir(sim.project), "tsconfig.json"), "{}")
		}},
		{name: "a package.json appears far above the project", change: func(sim *simulation) {
			sim.write(filepath.Join(sim.base, "package.json"), "{}")
		}},
		{name: "a project folder is swapped for a copy", change: func(sim *simulation) {
			sim.write("copy/app.js", "export const answer = 1\n")
			sim.write("copy/unread.js", "export const other = 2\n")
			sim.rename("src", "old")
			sim.rename("copy", "src")
		}},
		{name: "the project is swapped for another folder", change: func(sim *simulation) {
			sim.rename(sim.project, sim.project+"-old")
			sim.mkdir(sim.project)
		}},
		{name: "a file it read loses a permission", skip: runtime.GOOS == "windows", change: func(sim *simulation) {
			if err := os.Chmod(sim.path("src/app.js"), 0o600); err != nil {
				sim.t.Fatal(err)
			}
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if test.skip {
				t.Skip("not on this system")
			}
			sim := newSimulation(t)
			read := sim.typicalCheck()
			sim.mustStore(read)
			sim.mustReplay(read)
			test.change(sim)
			sim.mustRun(read)
		})
	}
}

func TestAChangeTheCheckDidNotDependOnIsStillReplayed(t *testing.T) {
	cases := []struct {
		name   string
		change func(sim *simulation)
	}{
		{name: "a file it never read in node_modules is edited", change: func(sim *simulation) {
			sim.write("node_modules/known/unread.js", "module.exports = 4444\n")
		}},
		{name: "a file appears in a project folder it never listed", change: func(sim *simulation) { sim.write("docs/notes.md", "") }},
		{name: "a file appears beside the ones it named outside the project", change: func(sim *simulation) {
			sim.write(filepath.Join(sim.outside, "unrelated.txt"), "")
		}},
		{name: "a file it did not read in a folder it listed outside the project is edited", change: func(sim *simulation) {
			sim.write(filepath.Join(sim.outside, "listed", "one.txt"), "one, edited\n")
		}},
		{name: "a file appears far above the project under a name it did not ask for", change: func(sim *simulation) {
			sim.write(filepath.Join(sim.base, "unrelated.txt"), "")
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sim := newSimulation(t)
			read := sim.typicalCheck()
			sim.mustStore(read)
			test.change(sim)
			sim.mustReplay(read)
		})
	}
}

// An edit that lands in the same tick of the file system's clock as the stored stamp would be invisible. A result
// is stored only when every stamp is older than the check by more than a tick, so any later edit moves the change
// time: here many edits follow the store as fast as the disk takes them.
func TestEveryQuickEditAfterAStoreIsSeen(t *testing.T) {
	sim := newSimulation(t)
	file := sim.write("src/app.js", "0000\n")
	settle()
	read := func() { observed.ReadFile(file) }
	sim.mustStore(read)
	versions := []string{"1111\n", "2222\n", "3333\n", "4444\n"}
	for round := range 40 {
		keepTimes(t, file, versions[round%len(versions)])
		if note := sim.mustRun(read); note == "" {
			// The edit was long enough ago to store the new result: the next edit must be seen all the same.
			sim.mustReplay(read)
		}
	}
}

func TestAFileWrittenJustBeforeTheCheckIsNotStoredUntilItsStampCanBeTrusted(t *testing.T) {
	sim := newSimulation(t)
	file := sim.path("src/app.js")
	read := func() { observed.ReadFile(file) }
	// On a busy machine the check can start too long after the write to be "just before it": then it is written again.
	const attempts = 20
	note := ""
	for attempt := 0; note == "" && attempt < attempts; attempt++ {
		sim.write("src/app.js", fmt.Sprintf("export const attempt = %d\n", attempt))
		note = sim.mustRun(read)
	}
	if !strings.Contains(note, "just before it") {
		t.Errorf("the note is %q, want a refusal that says %q", note, "just before it")
	}
	time.Sleep(coarseMargin + freshMargin)
	sim.mustStore(read)
	sim.mustReplay(read)
}

func TestAChangeDuringTheCheckKeepsItsResultOutOfTheStore(t *testing.T) {
	cases := []struct {
		name   string
		during func(sim *simulation)
		reason string
	}{
		{name: "a file is edited after the check read it", reason: "just before it", during: func(sim *simulation) {
			sim.write("src/app.js", "export const answer = 3\n")
		}},
		{name: "a file is edited after the check read it, keeping its size and modification time", reason: "just before it",
			during: func(sim *simulation) { keepTimes(sim.t, sim.path("src/app.js"), "export const answer = 4\n") }},
		{name: "a file is created and deleted in a listed project folder", reason: "just before it", during: func(sim *simulation) {
			sim.write("src/brief.js", "")
			sim.remove("src/brief.js")
		}},
		{name: "a file the check read is deleted", reason: "no longer what the check found", during: func(sim *simulation) {
			sim.remove("src/app.js")
		}},
		{name: "a file the check did not find appears", reason: "no longer what the check found", during: func(sim *simulation) {
			sim.write("missing.json", "{}")
		}},
		{name: "a file the check did not find outside the project appears", reason: "no longer what the check found",
			during: func(sim *simulation) { sim.write(filepath.Join(sim.outside, "absent.json"), "{}") }},
		{name: "a file the check read outside the project is deleted", reason: "no longer what the check found",
			during: func(sim *simulation) { sim.remove(filepath.Join(sim.outside, "settings.json")) }},
		{name: "a file the check read outside the project is replaced by an older file", reason: "just before it",
			during: func(sim *simulation) {
				sim.rename(filepath.Join(sim.outside, "listed", "one.txt"), filepath.Join(sim.outside, "settings.json"))
			}},
		{name: "a folder the check found missing in node_modules appears", reason: "no longer what the check found",
			during: func(sim *simulation) { sim.mkdir(sim.path("node_modules/absent")) }},
		{name: "a probed file appears and goes again in the project", reason: "just before it", during: func(sim *simulation) {
			sim.write("missing.json", "{}")
			sim.remove("missing.json")
		}},
		{name: "a project folder is swapped for a copy and back", reason: "just before it", during: func(sim *simulation) {
			sim.write("copy/app.js", "export const answer = 5\n")
			sim.rename("src", "old")
			sim.rename("copy", "src")
			sim.rename("src", "copy")
			sim.rename("old", "src")
		}},
		{name: "the project is swapped for another folder and back", reason: "just before it", during: func(sim *simulation) {
			sim.rename(sim.project, sim.project+"-away")
			sim.mkdir(sim.project)
			sim.remove(sim.project)
			sim.rename(sim.project+"-away", sim.project)
		}},
		{name: "the folder above the project is swapped and back", reason: "just before it", during: func(sim *simulation) {
			home := filepath.Dir(sim.project)
			sim.rename(home, home+"-away")
			sim.mkdir(home)
			sim.remove(home)
			sim.rename(home+"-away", home)
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sim := newSimulation(t)
			read := sim.typicalCheck()
			sim.mustRefuse(func() {
				read()
				test.during(sim)
			}, test.reason)
		})
	}
}

// A question whose answer the recorder did not see may have found the file: if the file is gone when the result is
// stored, only the folder's own change time can tell, so that folder must not have changed.
func TestAQuestionWithoutAnAnswerNeedsAQuietFolder(t *testing.T) {
	sim := newSimulation(t)
	file := sim.write(filepath.Join(sim.outside, "settings.json"), "{}")
	time.Sleep(coarseMargin + freshMargin)
	sim.mustRefuse(func() {
		observed.Read(file)
		sim.remove(file)
	}, "just before it")
	time.Sleep(coarseMargin + freshMargin)
	read := func() { observed.Read(file) }
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(file, "{}")
	sim.mustRun(read)
}

// The rule that lets a busy folder above the project be (unsettledDirectory) stands on this: renaming a folder
// moves its own change time, on every file system whose stamps are trusted.
func TestRenamingAFolderMovesItsOwnChangeTime(t *testing.T) {
	sim := newSimulation(t)
	folder := filepath.Join(sim.outside, "folder")
	sim.mkdir(folder)
	time.Sleep(coarseMargin + freshMargin)
	before, _, err := newDisk().ownChange(folder)
	if err != nil {
		t.Fatal(err)
	}
	renamed := folder + "-renamed"
	sim.rename(folder, renamed)
	after, _, err := newDisk().ownChange(renamed)
	if err != nil {
		t.Fatal(err)
	}
	if after <= before {
		t.Errorf("the change time went from %d to %d, want it to move forward", before, after)
	}
}

// A folder that other programs keep writing to, such as the home or the temporary folder, must not keep results of
// the projects below it from being stored: the check used only names in it.
func TestABusyFolderAboveTheProjectDoesNotPreventStoring(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	busy := filepath.Dir(sim.project)
	stored := false
	for attempt := 0; attempt < storeAttempts && !stored; attempt++ {
		_, note := sim.run(func() {
			read()
			sim.write(filepath.Join(busy, "noise.txt"), time.Now().String())
			sim.remove(filepath.Join(busy, "noise.txt"))
		})
		stored = note == ""
	}
	if !stored {
		t.Fatal("the result was never stored while the folder above the project kept changing")
	}
	sim.mustReplay(read)
}

func TestTheSpellingOfAPathDoesNotHideAChange(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("names differ by case on this system")
	}
	sim := newSimulation(t)
	file := sim.write("src/app.js", "export {}\n")
	settle()
	read := func() {
		observed.ReadFile(filepath.Join(sim.project, "SRC", "APP.JS"))
		observed.Stat(filepath.Join(sim.project, "SRC", "MISSING.JS"))
	}
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(file, "export { changed }\n")
	sim.mustRun(read)
	sim.settled(read)
	sim.write("src/missing.js", "")
	sim.mustRun(read)
}

func TestARelativePathIsReadFromTheWorkingDirectory(t *testing.T) {
	sim := newSimulation(t)
	sim.write("src/app.js", "export {}\n")
	settle()
	t.Chdir(sim.project)
	read := func() {
		observed.ReadFile(filepath.Join("src", "app.js"))
		observed.Stat("absent.js")
	}
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write("absent.js", "")
	sim.mustRun(read)
}

func TestAFolderGivenToAChildProcessIsCoveredWhole(t *testing.T) {
	sim := newSimulation(t)
	rules := filepath.Join(sim.check.PackageRoot, "polyglot")
	sim.write(filepath.Join(rules, "config.yml"), "ruleDirs: [rules]\n")
	deep := sim.write(filepath.Join(rules, "rules", "nested", "rule.yml"), "id: one\n")
	settle()
	read := func() { observed.Subtree(rules) }
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(deep, "id: two\n")
	sim.mustRun(read)
	sim.settled(read)
	sim.write(filepath.Join(rules, "rules", "nested", "deeper", "new.yml"), "id: three\n")
	sim.mustRun(read)
}

// A check looks for a module such as node:fs as a file beside the importing one. Windows reads such a name as a
// stream of the entry before the colon; everywhere else it is the name of a file.
func TestAModuleNameWithAColonIsWatched(t *testing.T) {
	sim := newSimulation(t)
	sim.write(filepath.Join(sim.outside, "app.js"), "import 'node:fs'\n")
	settle()
	read := func() {
		observed.ReadFile(filepath.Join(sim.outside, "app.js"))
		observed.Stat(filepath.Join(sim.outside, "node:fs.ts"))
	}
	sim.mustStore(read)
	sim.mustReplay(read)
	if runtime.GOOS != "windows" {
		sim.write(filepath.Join(sim.outside, "node:fs.ts"), "export {}\n")
		sim.mustRun(read)
		return
	}
	// With a file under the name before the colon, the looked-up name is a stream of it: one appears without a
	// trace in the folder, so a result that depends on it is not stored.
	sim.write(filepath.Join(sim.outside, "node"), "")
	sim.write(filepath.Join(sim.outside, "node:fs.ts"), "export {}\n")
	if note := sim.mustRun(read); !strings.Contains(note, "cannot be observed") {
		t.Errorf("the note is %q, want the result refused: the name leads to a stream of a file", note)
	}
}

// A name beside entries with characters outside ASCII is looked up by Windows itself, which may fold such
// characters differently than this package does.
func TestANameIsMissingOnlyWhenTheSystemAgrees(t *testing.T) {
	sim := newSimulation(t)
	sim.write(filepath.Join(sim.outside, "ünïcode.txt"), "one\n")
	settle()
	read := func() { observed.Stat(filepath.Join(sim.outside, "absent.txt")) }
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(filepath.Join(sim.outside, "absent.txt"), "two\n")
	sim.mustRun(read)
}

// A Windows directory entry keeps the size and the times of a file's old content for as long as the handle that
// wrote the new content stays open, and for good when that handle was opened by another name of the file. The two
// tests below pass only when a stamp comes from the file itself.
func TestAChangeThroughAnotherNameOfTheFileIsSeen(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	alias := filepath.Join(sim.outside, "alias.js")
	if err := os.Link(sim.path("src/app.js"), alias); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	settle()
	sim.mustStore(read)
	sim.mustReplay(read)
	// Written in place, which keeps both names on the one file.
	sim.write(alias, "export const answer = 12345\n")
	sim.mustRun(read)
}

func TestAChangeByAProgramThatKeepsTheFileOpenIsSeen(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mustStore(read)
	sim.mustReplay(read)
	writer, err := os.OpenFile(sim.path("src/app.js"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.WriteAt([]byte("export const answer = 2\n"), 0); err != nil {
		t.Fatal(err)
	}
	sim.mustRun(read)
}

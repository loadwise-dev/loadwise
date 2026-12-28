package replay

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// A ".." after a link leads to the parent of the link's target, not of the folder holding the link. Windows drops
// such a pair by name before it follows anything.
func TestAParentStepAfterALinkIsWatchedWhereItLeads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows resolves a parent step by name")
	}
	sim := newSimulation(t)
	sim.write("actual/inner/keep.js", "")
	target := sim.write("actual/value.js", "module.exports = 1\n")
	// The file the same target would name if ".." were dropped by name.
	sim.write("value.js", "module.exports = 0\n")
	link(t, sim.path("actual/inner"), sim.path("hop"))
	linked := sim.path("linked.js")
	link(t, filepath.FromSlash("hop/../value.js"), linked)
	settle()
	read := func() { observed.ReadFile(linked) }
	sim.mustStore(read)
	sim.mustReplay(read)
	sim.write(target, "module.exports = 22\n")
	sim.mustRun(read)
}

func TestALinkPointedElsewhereDuringTheCheckKeepsItsResultOutOfTheStore(t *testing.T) {
	cases := []struct {
		name string
		// hardLinked: both folders hold one and the same file, so only the link itself tells them apart.
		hardLinked bool
	}{
		{name: "to a folder with another file"},
		{name: "to a folder with the same file under another name", hardLinked: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sim := newSimulation(t)
			first := sim.write(filepath.Join(sim.outside, "first", "util.js"), "module.exports = 1\n")
			second := filepath.Join(sim.outside, "second", "util.js")
			sim.mkdir(filepath.Dir(second))
			if test.hardLinked {
				if err := os.Link(first, second); err != nil {
					t.Skipf("no hard links here: %v", err)
				}
			} else {
				sim.write(second, "module.exports = 2\n")
			}
			alias := sim.path("alias")
			linkFolder(t, filepath.Dir(first), alias)
			settle()
			sim.mustRefuse(func() {
				observed.ReadFile(filepath.Join(alias, "util.js"))
				sim.remove(alias)
				linkFolder(t, filepath.Dir(second), alias)
			}, "just before it")
		})
	}
}

// linkFolder makes the link a package manager makes to a folder: a junction on Windows.
func linkFolder(t *testing.T, target string, name string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		junction(t, target, name)
		return
	}
	link(t, target, name)
}

// The check goes on without a folder it may not list; its result is not kept, since nothing stands for what is in it.
func TestAFolderThatCannotBeListedKeepsTheResultOutOfTheStore(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("permissions do not keep this user from listing a folder here")
	}
	sim := newSimulation(t)
	blocked := filepath.Dir(sim.write("blocked/inside.js", ""))
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })
	settle()
	sim.mustRefuse(func() { observed.ReadDir(blocked) }, "not stored")
}

package replay

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
	"time"
)

// usersGroup is the built-in group every ordinary account of the machine is in.
const usersGroup = "*S-1-5-32-545"

// letUsersChange grants that group the right to modify a file or a folder, as a profile does that is shared with
// the account of a sandbox. inherited is how the right passes to what a folder holds, "" for a file.
func letUsersChange(t *testing.T, path string, inherited string) {
	t.Helper()
	if output, err := exec.Command("icacls", path, "/grant", usersGroup+":"+inherited+"(M)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, output)
	}
}

func TestAnEntryAnotherAccountCanWriteIsNotReplayed(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mustStore(read)
	letUsersChange(t, sim.entryPath(), "")
	sim.mustRun(read)
}

// Whoever can write in the store's folder could put a result there that hides every finding. Such a folder is
// left as it is, and the results go to a private one beside it.
func TestAStoreAnotherAccountCanWriteIsLeftAlone(t *testing.T) {
	sim := newSimulation(t)
	read := sim.typicalCheck()
	sim.mkdir(sim.check.Directory)
	letUsersChange(t, sim.check.Directory, "(OI)(CI)")
	key, err := keyOf(sim.check)
	if err != nil {
		t.Fatal(err)
	}
	forged := (&entry{key: key, created: time.Now(), outcome: Outcome{Stdout: "nothing found\n"}}).encode()
	planted := entryFile(sim.check.Directory, key)
	if err := os.WriteFile(planted, forged, privateFile); err != nil {
		t.Fatal(err)
	}
	sim.mustStore(read)
	sim.mustReplay(read)
	if content, err := os.ReadFile(planted); err != nil || !bytes.Equal(content, forged) {
		t.Errorf("the file in the folder that was there was touched (%v)", err)
	}
	if names := sim.entries(); len(names) != 1 {
		t.Errorf("the folder that was there now holds %v", names)
	}
}

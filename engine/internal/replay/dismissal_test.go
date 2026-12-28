package replay

import (
	"runtime"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

func TestDismissalChangesInvalidateReplay(t *testing.T) {
	sim := newSimulation(t)
	sim.mkdir(sim.path("src"))
	env := &finish.Env{Cwd: sim.project, Path: nodepath.Posix}
	if runtime.GOOS == "windows" {
		env.Path = nodepath.Win32
	}
	read := func() {
		store := finish.NewDismissals(env, sim.project)
		store.LoadDirectory(sim.path("src"))
	}
	sim.mustStore(read)
	sim.mustReplay(read)
	for _, name := range []string{".loadwise/dismissed.json", "src/.loadwise/dismissed.json"} {
		sim.write(name, `[{"file":"app.ts","ruleId":"first"}]`)
		sim.mustStore(read)
		sim.mustReplay(read)
		sim.write(name, `[{"file":"app.ts","ruleId":"other"}]`)
		sim.mustStore(read)
		sim.mustReplay(read)
		sim.remove(name)
		sim.mustStore(read)
		sim.mustReplay(read)
	}
}

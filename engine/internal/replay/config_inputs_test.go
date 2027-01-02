package replay

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
)

func TestReplayConfigInputsFollowInheritedOptionsAndRenames(t *testing.T) {
	sim := newSimulation(t)
	root := filepath.ToSlash(sim.project)
	config := sim.write("tsconfig.json", `{"extends":"./config/base.json","include":["src/**/*"]}`)
	// The generated base is outside the source walk. Only the intermediate config names it.
	sim.write("config/base.json", `{"extends":"./.nuxt/tsconfig.json"}`)
	sim.write("src/main.ts", "")
	sim.write("src/client.js", "")
	sim.write("src/old/helper.js", "")
	sim.mkdir(sim.path("src/new"))

	inputs := func(host tsconfig.Host) string {
		parsed, err := tsconfig.Parse(filepath.ToSlash(config), host)
		if err != nil {
			return err.Error()
		}
		var names []string
		for _, file := range parsed.FileNames {
			name, err := filepath.Rel(sim.project, file)
			if err != nil {
				return err.Error()
			}
			names = append(names, filepath.ToSlash(name))
		}
		slices.Sort(names)
		return strings.Join(names, " ")
	}
	check := func(want string) {
		t.Helper()
		read := func() {
			host := tsconfig.NewSharedParses(root, files.NewDirectories(), nil).Host()
			sim.stdout = inputs(host)
		}
		sim.mustStore(read)
		got := sim.mustReplay(read).Stdout
		fresh := inputs(tsconfig.OSHost(root))
		if got != fresh || fresh != want {
			t.Fatalf("replay %q, fresh %q, want %q", got, fresh, want)
		}
	}
	check("src/main.ts")
	sim.write("config/.nuxt/tsconfig.json", `{"compilerOptions":{"allowJs":true}}`)
	check("src/client.js src/main.ts src/old/helper.js")
	sim.rename("src/old/helper.js", "src/new/helper.js")
	check("src/client.js src/main.ts src/new/helper.js")
	sim.remove("src/new/helper.js")
	check("src/client.js src/main.ts")
	sim.write("config/base.json", `{"extends":"./.nuxt/tsconfig.json","compilerOptions":{"allowJs":false}}`)
	check("src/main.ts")
}

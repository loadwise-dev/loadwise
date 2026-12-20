package scanservice

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/modulespecifiers"
)

type specifierProbeHost struct {
	modulespecifiers.ModuleSpecifierGenerationHost
	probes []string
}

func (*specifierProbeHost) GetCurrentDirectory() string { return "/work/repo" }

func (host *specifierProbeHost) FileExists(file string) bool {
	host.probes = append(host.probes, file)
	return true
}

// The compiler formats imports relative to the source file. Resolving that text against
// the launch directory would let an unrelated file outside the repository change the result.
func TestModuleSpecifierIndexProbes(test *testing.T) {
	const source = "/work/repo/packages/app/src/main.ts"
	const target = "/work/repo/packages/shared/src/constants/index.ts"
	const relative = "../../shared/src/constants"
	file := parseForTest(source, "export {};")
	program := New("").isolatedProgram(file)
	for _, scenario := range []struct {
		name          string
		rootDirs      []string
		pathsBase     string
		pattern       string
		wantSpecifier string
		wantProbes    []string
	}{
		{name: "relative", wantSpecifier: relative},
		{name: "rootDirs", rootDirs: []string{"/work/repo/packages"}, wantSpecifier: relative},
		{name: "unmatched paths", pathsBase: "/work/repo/packages/app/src", pattern: "./local/*", wantSpecifier: relative},
		{
			name:          "matched path still checks for a shadowing file",
			pathsBase:     "/work/repo",
			pattern:       "./packages/shared/src/*",
			wantSpecifier: "@shared/constants/index",
			wantProbes:    []string{"/work/repo/packages/shared/src/constants.ts"},
		},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			host := &specifierProbeHost{ModuleSpecifierGenerationHost: program}
			options := isolatedOptions()
			options.RootDirs = scenario.rootDirs
			if scenario.pattern != "" {
				options.PathsBasePath = scenario.pathsBase
				options.Paths = new(collections.OrderedMap[string, []string])
				options.Paths.Set("@shared/*", []string{scenario.pattern})
			}
			specifier := modulespecifiers.GetModuleSpecifier(options, host, file, source, "", target, modulespecifiers.ModuleSpecifierOptions{})
			if specifier != scenario.wantSpecifier || !slices.Equal(host.probes, scenario.wantProbes) {
				test.Fatalf("got %q with probes %v, want %q with probes %v", specifier, host.probes, scenario.wantSpecifier, scenario.wantProbes)
			}
		})
	}
}

package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMetroUsesSiblingsOnlyForImplicitPlatforms(t *testing.T) {
	files := projectFiles{jsFiles: []string{"index.ts", "Menu.ts", "Menu.windows.ts", "Menu.macos.ts", "Panel.native/index.ts", "Panel.native/index.windows.ts"}}
	files.inventory = append([]string{"package.json"}, files.jsFiles...)
	sources := map[string]string{
		"/repo/package.json":  `{"dependencies":{"react-native":"1"}}`,
		"/repo/tsconfig.json": `{"compilerOptions":{"moduleSuffixes":[".windows",""]}}`,
		"/repo/Picker.vue":    "<script>export * from './Menu.windows'</script>",
	}
	for _, file := range files.jsFiles {
		sources["/repo/"+file] = "export const Menu = 1"
	}
	fileSystem := vfstest.FromMap(sources, true)
	resolve := maintinputs.CreateResolver(fileSystem, "/repo", files.jsFiles, []string{"Picker.vue"}, nil)
	project := scannedProject{root: "/repo", fileSystem: fileSystem, host: ScanHost{CreateResolver: func(string, []string, []string) model.ModuleResolver { return resolve }}}
	for _, example := range []struct {
		code string
		want []string
	}{
		{"import './Menu.windows'", []string{"Menu.macos.ts", "Menu.ts"}},
		{"require('./Menu.macos.ts')", []string{"Menu.ts", "Menu.windows.ts"}},
		{"export * from './Menu.windows'", []string{"Menu.macos.ts", "Menu.ts"}},
		{"export * as desktop from './Menu.windows'", []string{"Menu.macos.ts", "Menu.ts"}},
		{"export { Menu } from './Menu.macos'", []string{"Menu.ts", "Menu.windows.ts"}},
		{"import './Menu'", nil},
		{"export * from './Menu'", nil},
	} {
		input := rootunused.UnusedModulesInput{Files: files.jsFiles, IsEntryPoint: func(file string) bool { return file == "index.ts" }, IsToolingFile: func(string) bool { return false }}
		for _, file := range files.jsFiles {
			code := sources["/repo/"+file]
			if file == "index.ts" {
				// A suffix on a folder leaves its index free to vary by platform.
				code = "import './Panel.native'; " + example.code
			}
			input.Usages = append(input.Usages, collectModuleUsage(createSourceFile("/repo/"+file, code), file, resolve))
		}
		addPlatformImports(project, files, nil, &input)
		var unused []string
		for _, finding := range rootunused.CheckUnusedModules(input) {
			if finding.RuleID() == "unreferenced-file" {
				unused = append(unused, finding.String("file"))
			}
		}
		slices.Sort(unused)
		if !slices.Equal(unused, example.want) {
			t.Errorf("%s: unreferenced %q, want %q", example.code, unused, example.want)
		}
	}
	var input rootunused.UnusedModulesInput
	readNamedComponents(project, files, []string{"Picker.vue"}, nil).addTo(&input)
	addPlatformImports(project, files, nil, &input)
	if len(input.ImporterUsages) != 1 || len(input.ImporterUsages[0].Imports) != 1 || input.ImporterUsages[0].Imports[0].To != "Menu.windows.ts" {
		t.Errorf("component reexport: %+v", input.ImporterUsages)
	}
}

func TestWindowsAndMacosPlatformVariantsShareTheirImport(t *testing.T) {
	groups := groupPlatformVariants([]string{"src/Provider.tsx", "src/Provider.windows.tsx", "src/Provider.macos.tsx", "src/Provider.desktop.tsx"})
	others := groups.of("src/Provider.tsx")
	slices.Sort(others)
	if want := []string{"src/Provider.macos.tsx", "src/Provider.windows.tsx"}; !slices.Equal(others, want) {
		t.Errorf("got %q, want %q", others, want)
	}
}

func TestDesktopVariantsNeedAReactNativePackage(t *testing.T) {
	packages := map[string]bool{".": false, "app": true}
	for file, want := range map[string]bool{"app/src/Menu.windows.tsx": true, "scripts/shell.windows.ts": false} {
		if got := nearestPackageIsNative(packages, file); got != want {
			t.Errorf("%s: got %v, want %v", file, got, want)
		}
	}
}

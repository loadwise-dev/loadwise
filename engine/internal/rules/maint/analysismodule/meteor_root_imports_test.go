package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Meteor resolves `/imports/...` from the application root, so such an import uses its target there and nowhere else.
func TestMeteorRootImportsCountAsUse(t *testing.T) {
	sources := map[string]string{
		"/repo/package.json":            `{}`,
		"/repo/client/main.js":          "import { Notify } from '/imports';\nimport '/imports/view';\nNotify.show();",
		"/repo/imports/index.js":        "export { default as Notify } from './notify/index';",
		"/repo/imports/notify/index.js": "export default { show() {} };",
		"/repo/imports/view.js":         "document.title = 'view';",
	}
	jsFiles := []string{"client/main.js", "imports/index.js", "imports/notify/index.js", "imports/view.js"}
	for _, example := range []struct {
		name   string
		marker string
		want   []string
	}{
		{"meteor app", "/repo/.meteor/release", nil},
		{"plain project", "", []string{"unreferenced-file imports/index.js", "unreferenced-file imports/view.js", "unused-export imports/notify/index.js"}},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := map[string]string{}
			for name, text := range sources {
				files[name] = text
			}
			if example.marker != "" {
				files[example.marker] = "METEOR@3.0"
			}
			fs := vfstest.FromMap(files, true)
			resolve := maintinputs.CreateResolver(fs, "/repo", jsFiles, nil, nil)
			project := scannedProject{root: "/repo", fileSystem: fs, host: ScanHost{CreateResolver: func(string, []string, []string) model.ModuleResolver { return resolve }}}
			input := rootunused.UnusedModulesInput{Files: jsFiles, IsEntryPoint: func(file string) bool { return file == "client/main.js" }, IsToolingFile: func(string) bool { return false }}
			for _, file := range jsFiles {
				input.Usages = append(input.Usages, collectModuleUsage(createSourceFile("/repo/"+file, files["/repo/"+file]), file, resolve))
			}
			got := []string{}
			for _, finding := range checkUnusedModules(project, projectFiles{inventory: jsFiles, jsFiles: jsFiles}, model.ScanOptions{}, func() componentImports { return componentImports{} }, input) {
				got = append(got, finding.RuleID()+" "+finding.File())
			}
			slices.Sort(got)
			if !slices.Equal(got, example.want) {
				t.Errorf("findings %v, want %v", got, example.want)
			}
		})
	}
}

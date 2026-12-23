package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestChromeContentImports(t *testing.T) {
	const manifest = "content desktop ui/\nresource desktop lib/"
	const loader = `const paths = {'views/':'chrome://desktop/content/widgets/'}
new Loader({paths})`
	for _, example := range []struct {
		name, manifest, loader string
		want                   int
	}{
		{"registered", manifest, loader, 1},
		{"wrong package", strings.Replace(manifest, "content desktop", "content other", 1), loader, 2},
		{"unused paths", manifest, strings.Replace(loader, "{paths}", "{}", 1), 2},
		{"wrong namespace", manifest, strings.Replace(loader, "chrome://desktop", "chrome://other", 1), 2},
		{"multiple loaders", manifest, loader + "; new Loader({paths})", 2},
		{"dynamic replacement", manifest, strings.Replace(loader, "{paths}", "{paths, ...extra}", 1), 2},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := projectFiles{jsFiles: []string{"lib/require.js", "ui/main.js", "ui/widgets/icons.jsx"}}
			files.inventory = append([]string{"chrome.manifest"}, files.jsFiles...)
			sources := map[string]string{
				"/repo/chrome.manifest":      example.manifest,
				"/repo/lib/require.js":       example.loader,
				"/repo/ui/main.js":           `const { render } = require('views/icons'); render(); const { init } = require('./widgets/icons'); init()`,
				"/repo/ui/widgets/icons.jsx": `module.exports.init = () => 0; module.exports.render = () => 1; module.exports.spare = () => 2`,
			}
			fs := vfstest.FromMap(sources, true)
			resolve := maintinputs.CreateResolver(fs, "/repo", files.jsFiles, nil, nil)
			project := scannedProject{root: "/repo", fileSystem: fs, host: ScanHost{CreateResolver: func(string, []string, []string) model.ModuleResolver { return resolve }}}
			input := rootunused.UnusedModulesInput{Files: files.jsFiles, IsEntryPoint: func(file string) bool { return file != "ui/widgets/icons.jsx" }, IsToolingFile: func(string) bool { return false }}
			for _, file := range files.jsFiles {
				source := createSourceFile("/repo/"+file, sources["/repo/"+file])
				input.Usages = append(input.Usages, collectModuleUsage(source, file, resolve))
			}
			got := checkUnusedModules(project, files, model.ScanOptions{}, func() componentImports { return componentImports{} }, input)
			if len(got) != example.want || example.want == 1 && !strings.Contains(got[0].String("message"), "spare") {
				for _, finding := range got {
					t.Log(finding.String("message"))
				}
				t.Fatalf("expected %d findings, got %d", example.want, len(got))
			}
		})
	}
}

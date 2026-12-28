package analysismodule

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestWebpackDirectoryAliasImports(t *testing.T) {
	const config = `const path = require('node:path')
const root = path.resolve(__dirname, 'client')
const src = path.resolve(root, 'source')
module.exports = { resolve: { alias: { ui: path.resolve(src, 'ui'), 'tools$': path.resolve(src, 'tools') }, extensions: ['.js', '.jsx'] } }`
	files := projectFiles{jsFiles: []string{
		"webpack.config.js", "client/source/main.js", "client/source/ui/Label.jsx", "client/source/ui/unused.jsx",
		"client/source/tools/item.js", "client/source/ui/Label.ts", "alternative/Label.jsx",
	}}
	files.inventory = append([]string{"package.json"}, files.jsFiles...)
	sources := map[string]string{
		"/repo/package.json":          `{"devDependencies":{"webpack":"5"}}`,
		"/repo/webpack.config.js":     config,
		"/repo/client/source/main.js": `import Label from 'ui/Label'; import item from 'tools/item'; Label(item)`,
	}
	for _, file := range files.jsFiles[2:] {
		sources["/repo/"+file] = "export default function Component() {}"
	}
	fs := vfstest.FromMap(sources, true)
	resolve := maintinputs.CreateResolver(fs, "/repo", files.jsFiles, nil, nil)
	project := scannedProject{root: "/repo", fileSystem: fs, host: ScanHost{CreateResolver: func(string, []string, []string) model.ModuleResolver { return resolve }}}
	input := rootunused.UnusedModulesInput{
		Files: files.jsFiles, IsEntryPoint: func(file string) bool { return slices.Contains(files.jsFiles[:2], file) },
		IsToolingFile: func(string) bool { return false },
	}
	for _, file := range files.jsFiles {
		source := createSourceFile("/repo/"+file, sources["/repo/"+file])
		input.Usages = append(input.Usages, collectModuleUsage(source, file, resolve))
	}
	check := func(want []string) {
		t.Helper()
		findings := checkUnusedModules(project, files, model.ScanOptions{}, func() componentImports { return componentImports{} }, input)
		var unused []string
		for _, finding := range findings {
			unused = append(unused, finding.String("file"))
		}
		if !slices.Equal(unused, want) {
			t.Fatalf("unused modules %v, want %v", unused, want)
		}
	}
	check(files.jsFiles[3:])
	for _, change := range []string{
		"module.exports.resolve.alias.ui = path.resolve(__dirname, 'alternative')",
		"if (local) module.exports['resolve'].alias = {}",
		"delete module.exports.resolve.alias.ui",
		"Object.assign(module.exports, {resolve: {}})",
		"Object.assign(module.exports.resolve.alias, {ui: path.resolve(__dirname, 'alternative')})",
	} {
		sources["/repo/webpack.config.js"] = config + "\n" + change
		project.fileSystem = vfstest.FromMap(sources, true)
		check(files.jsFiles[2:])
	}
	sources["/repo/webpack.config.js"] = strings.Replace(config, "module.exports =", "const build =", 1) +
		"\nmodule.exports = build\nbuild.resolve.alias.ui = path.resolve(__dirname, 'alternative')"
	project.fileSystem = vfstest.FromMap(sources, true)
	check(files.jsFiles[2:])
	sources["/repo/webpack.config.js"] = config + "\nmodule.exports.mode = 'production'"
	project.fileSystem = vfstest.FromMap(sources, true)
	check(files.jsFiles[3:])
	files.inventory = append(files.inventory, "client/package.json")
	check(files.jsFiles[2:])
}

func TestWebpackAssignEntry(t *testing.T) {
	const source = `const path = require('path');
const root = path.resolve(__dirname, 'src');
const config = {entry: path.join(root, 'app.js')};
module.exports = config;`
	for _, sample := range []struct {
		change string
		keep   bool
	}{
		{"Object.assign(module.exports, {mode: 'production'}, {entry: './other'})", false},
		{"Object.assign(config, overrides)", false},
		{"Object.assign(config, {mode: 'production'})", true},
		{"Object.assign({}, module.exports, {entry: './other'})", true},
		{"helper.assign(config, {entry: './other'})", true},
	} {
		config := createSourceFile("/repo/webpack.config.js", source+"\n"+sample.change)
		if got := webpackSourcePaths(config); slices.Contains(got, "src/app.js") != sample.keep {
			t.Errorf("%s: got %v, want original entry retained=%v", sample.change, got, sample.keep)
		}
	}
}

func TestWebpackDirectoryHopLimit(t *testing.T) {
	var source strings.Builder
	source.WriteString("const path = require('node:path');\n")
	base := "__dirname"
	for depth := 1; depth <= maxWebpackPathCalls+1; depth++ {
		fmt.Fprintf(&source, "const dir%d = path.resolve(%s, 'part');\n", depth, base)
		base = fmt.Sprintf("dir%d", depth)
		if depth < maxWebpackPathCalls {
			continue
		}
		config := createSourceFile("/repo/webpack.config.js", source.String()+"module.exports = {entry: "+base+"};")
		if got := webpackSourcePaths(config); (len(got) > 0) != (depth == maxWebpackPathCalls) {
			t.Errorf("depth %d: got %v", depth, got)
		}
	}
}

func TestWebpackAliasIndexImports(t *testing.T) {
	const config = `const path = require('path')
module.exports = { resolve: { alias: { ui: path.resolve(__dirname, 'src/ui') }, extensions: ['.js', '.jsx'] } }`
	files := projectFiles{jsFiles: []string{
		"webpack.config.js", "main.js", "src/ui/index.js", "src/ui/modal/index.jsx",
		"src/ui/list.js", "src/ui/list/index.js",
	}}
	files.inventory = append([]string{"package.json"}, files.jsFiles...)
	sources := map[string]string{
		"/repo/package.json":      `{"devDependencies":{"webpack":"5"}}`,
		"/repo/webpack.config.js": config,
		"/repo/main.js": `import { render as draw } from 'ui'; import { start } from 'ui/index'
import * as modal from 'ui/modal'; import list from 'ui/list'; start(); draw(modal, list)`,
		"/repo/src/ui/index.js":        "export const render = 1, start = 2, spare = 3",
		"/repo/src/ui/modal/index.jsx": "export const open = 1, close = 2",
		"/repo/src/ui/list.js":         "export default 1",
		"/repo/src/ui/list/index.js":   "export default 2",
	}
	fs := vfstest.FromMap(sources, true)
	resolve := maintinputs.CreateResolver(fs, "/repo", files.jsFiles, nil, nil)
	project := scannedProject{root: "/repo", fileSystem: fs}
	input := rootunused.UnusedModulesInput{
		Files: files.jsFiles, IsEntryPoint: func(file string) bool { return slices.Contains(files.jsFiles[:2], file) },
		IsToolingFile: func(string) bool { return false },
	}
	for _, file := range files.jsFiles {
		source := createSourceFile("/repo/"+file, sources["/repo/"+file])
		input.Usages = append(input.Usages, collectModuleUsage(source, file, resolve))
	}
	input.SiblingUsages = webpackImports(project, files, input)
	findings := rootunused.CheckUnusedModules(input)
	if len(findings) != 2 || !strings.Contains(findings[0].String("message"), "spare") ||
		findings[1].String("file") != "src/ui/list/index.js" {
		for _, finding := range findings {
			t.Log(finding.String("file"), finding.String("message"))
		}
		t.Fatal("expected only the spare export and shadowed list index")
	}
	sources["/repo/webpack.config.js"] = strings.Replace(config, "extensions:", "mainFiles: ['entry'], extensions:", 1)
	project.fileSystem = vfstest.FromMap(sources, true)
	if imports := webpackImports(project, files, input); len(imports) != 2 {
		t.Fatalf("only direct file imports should resolve with custom mainFiles, got %v", imports)
	}
	files.inventory = append(files.inventory, "src/ui/package.json")
	if imports := webpackImports(project, files, input); len(imports) != 0 {
		t.Fatalf("unexpected imports across package boundaries %v", imports)
	}
}

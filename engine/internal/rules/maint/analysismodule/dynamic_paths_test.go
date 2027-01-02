package analysismodule

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPathsOfDynamicLoads(t *testing.T) {
	resolver := maintinputs.CreateResolver(vfstest.FromMap(map[string]string{"/repo/src/load.js": ""}, true), "/repo", []string{"src/load.js"}, nil, nil)
	const createRequire = "import { createRequire } from 'node:module'\nconst load = createRequire(folder)\n"
	for text, want := range map[string][]string{
		"import(name)":                                               {"*"},
		"import(/* webpackIgnore: true */ name)":                     {"*"},
		"import(/* webpackChunkName: 'x' */ name)":                   {"*"},
		"require(name)":                                              {"*"},
		"require.resolve(`${name}/package.json`)":                    {"*/package.json"},
		"require.resolve(`./loaders/${name}`)":                       {"./src/loaders/*"},
		"require(require.resolve(name))":                             {"*"},
		"window.require = function (id) { return require(id + '') }": {},
		"window.required = 1\nrequire(name)":                         {"*"},
		createRequire + "load('typescript')":                         {},
		createRequire + "load('./job.js')":                           {"*/job"},
	} {
		source := createSourceFile("/repo/src/load.js", text)
		usage := collectModuleUsage(source, "src/load.js", resolver)
		if sites := usage.DynamicUnresolved; len(sites) == 0 || sites[0].Paths == nil || !slices.Equal(sites[0].Paths, want) {
			t.Errorf("%s: sites = %+v, want %q", text, sites, want)
		}
	}
}

func TestLoaderOfTheProject(t *testing.T) {
	resolver := maintinputs.CreateResolver(vfstest.FromMap(map[string]string{"/repo/src/load.js": ""}, true), "/repo", []string{"src/load.js"}, nil, nil)
	for text, want := range map[string][]string{
		"app.loader.require(name, View => show(View))":            {"*"},
		"app.loader.require(`views/${name}`, function (View) {})": {"views/*"},
		"editor.require(['editor/main'], function () {})":         nil,
		"registry.require(element, Tour)":                         nil,
		"app.loader.request(name, View => show(View))":            nil,
	} {
		var paths []string
		for _, site := range collectModuleUsage(createSourceFile("/repo/src/load.js", text), "src/load.js", resolver).NamedLoads {
			paths = append(paths, site.Paths...)
		}
		if !slices.Equal(paths, want) {
			t.Errorf("%s: paths = %q, want %q", text, paths, want)
		}
	}
}

func TestOnlyDeclaredTypesAreTypeOnly(t *testing.T) {
	source := createSourceFile("/repo/a.ts", "export interface Row {}\nexport type Id = 1\nexport enum Kind { A }\nexport class Table {}\nexport const rows = 1")
	for _, exported := range collectModuleUsage(source, "a.ts", model.ModuleResolver{}).Exports {
		if want := exported.Name == "Row" || exported.Name == "Id"; exported.TypeOnly != want {
			t.Errorf("%s: type only = %v", exported.Name, exported.TypeOnly)
		}
	}
}

func TestPatternsForScripts(t *testing.T) {
	source := createSourceFile("/repo/a.ts", `use("server/entity/**/*.ts", "./entity/*{.ts,.js}", "**/*.ts", "docs/*.md", "a * b/c.ts", "server/entity/order.ts", __dirname + "/../**/*.worker{.ts,.js}", `+"`${__dirname}/jobs/*.js`"+`, "*.worker.js")
import.meta.glob("./views/*.ts")
import.meta.glob(["./views/*.ts", "!./views/old*.ts"])`)
	var patterns []string
	for _, found := range collectModuleUsage(source, "a.ts", model.ModuleResolver{}).FilePatterns {
		patterns = append(patterns, found.Pattern)
	}
	if want := []string{"server/entity/**/*.ts", "./entity/*{.ts,.js}", "/../**/*.worker{.ts,.js}", "/jobs/*.js", "*.worker.js"}; !slices.Equal(patterns, want) {
		t.Errorf("patterns = %q, want %q", patterns, want)
	}
}

func TestLibraryGlobsUseIndexFilenameDuringScan(t *testing.T) {
	const entity = "server/entity/order.entity/index.ts"
	const indexPattern = "server/entity/**/index.js"
	for source, wantReason := range map[string]string{
		"register({ entities: ['" + indexPattern + "'] });":      "The pattern `" + indexPattern + "` in server/data.ts:1",
		"register({ entities: ['server/entity/*.entity.ts'] });": "",
		"register({ entities: ['server/other/**/index.js'] });":  "",
		"import './other/missing.js';":                           "",
	} {
		inputs := map[string]string{
			"/repo/package.json":   `{"name":"app","private":true,"main":"server/data.ts"}`,
			"/repo/server/data.ts": source,
			"/repo/" + entity:      "export class PurchaseOrderRecord {}",
		}
		result := scanSourceFixture(t, inputs, 1, ScanHost{})
		if len(result.SkippedFiles) != 0 || len(result.Defects) != 0 {
			t.Fatalf("%s: skipped %v, defects %v", source, result.SkippedFiles, result.Defects)
		}
		var reasons []string
		for _, finding := range result.Findings {
			if finding.RuleID() == "unreferenced-file" && finding.File() == entity {
				reasons = append(reasons, finding.String("contextualReason"))
			}
		}
		if len(reasons) != 1 || (wantReason == "") != (reasons[0] == "") || !strings.HasPrefix(reasons[0], wantReason) {
			t.Errorf("%s: expected one unreferenced file with reason prefix %q, got %q", source, wantReason, reasons)
		}
	}
}

func TestSequelizeImportLoadsModelFiles(t *testing.T) {
	resolver := maintinputs.CreateResolver(vfstest.FromMap(map[string]string{"/repo/db/index.js": ""}, true), "/repo", []string{"db/index.js"}, nil, nil)
	const folder = "const Sequelize = require('sequelize');\nconst sequelize = new Sequelize();\n"
	const loads = "fs.readdirSync(__dirname).forEach(file => { sequelize['import'](path.join(__dirname, file)) })"
	usage := collectModuleUsage(createSourceFile("/repo/db/index.js", folder+loads), "db/index.js", resolver)
	if len(usage.DynamicUnresolved) != 1 || !slices.Equal(usage.DynamicUnresolved[0].Paths, []string{"./db/*"}) {
		t.Errorf("sequelize: %+v", usage.DynamicUnresolved)
	}
	other := collectModuleUsage(createSourceFile("/repo/db/index.js", "registry.import(path.join(__dirname, name))"), "db/index.js", resolver)
	if len(other.DynamicUnresolved) != 0 {
		t.Errorf("another import method: %+v", other.DynamicUnresolved)
	}
	beside := collectModuleUsage(createSourceFile("/repo/db/index.js", folder+"importer.import(path.join(__dirname, name))"), "db/index.js", resolver)
	if len(beside.DynamicUnresolved) != 0 {
		t.Errorf("an import method of another object: %+v", beside.DynamicUnresolved)
	}
}

func TestSequelizeLoaderNeedsARuntimeImport(t *testing.T) {
	const file = "db/index.ts"
	const load = "\nsequelize.import(path.join(__dirname, name))"
	resolve := maintinputs.CreateResolver(vfstest.FromMap(map[string]string{"/repo/" + file: ""}, true), "/repo", []string{file}, nil, nil)
	for statement, want := range map[string]bool{
		"// const Sequelize = require('sequelize')":                        false,
		`const hint = "import Sequelize from 'sequelize'"`:                 false,
		"import type { Sequelize } from 'sequelize'":                       false,
		"import Sequelize from 'sequelize'":                                true,
		"import { Sequelize } from 'sequelize'":                            true,
		"import { default as Sequelize } from 'sequelize'":                 true,
		"const require = id => id; const Sequelize = require('sequelize')": false,
		"const Sequelize = require('sequelize')":                           true,
	} {
		source := createSourceFile("/repo/"+file, statement+load)
		if usage := collectModuleUsage(source, file, resolve); (len(usage.DynamicUnresolved) == 1) != want {
			t.Errorf("%s: dynamic loads %+v, want Sequelize loader %v", statement, usage.DynamicUnresolved, want)
		}
	}
}

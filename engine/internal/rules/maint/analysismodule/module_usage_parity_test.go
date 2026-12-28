package analysismodule

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestWorkerSiblingURL(t *testing.T) {
	const worker = "new Worker(new URL('job.ts', import.meta.url), {type:'module'})"
	resolver := model.ModuleResolver{Resolve: func(specifier string, _ string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		if specifier == "./job.ts" {
			return "src/job.ts", true
		}
		return "", false
	}}
	for _, code := range []string{
		worker, "new Worker(new URL('https://example.org/job.ts', import.meta.url))",
		"new Worker(new URL('job.ts', customBase))", "new Worker('job.ts')", "import 'job.ts'",
		"function run(URL) { " + worker + " }", "function run(Worker) { " + worker + " }",
	} {
		usage := collectModuleUsage(createSourceFile("/repo/src/index.ts", code), "src/index.ts", resolver)
		if code == worker {
			if len(usage.Imports) != 1 || usage.Imports[0].To != "src/job.ts" || usage.Imports[0].Names.All {
				t.Errorf("expected only a runtime reference to the adjacent worker, got %#v", usage.Imports)
			}
		} else if len(usage.Imports) != 0 {
			t.Errorf("unexpected worker reference for %s", code)
		}
	}
}

func TestNodeShebangPrefilterMatchesExpression(test *testing.T) {
	for _, text := range []string{
		"", "#!/usr/bin/node", "#! /usr/bin/env -S node --flag\r\n", "#!\t/bin/node\n",
		"#!/usr/bin/env nodejs", "\n#!/usr/bin/node", "// #!/usr/bin/node", "#!/opt/日本/node",
		"\uFEFF#!/usr/bin/node", "#!\u00A0/usr/bin/node", "const prefix = '#!/bin/node'",
	} {
		source := createSourceFile("/repo/entry.js", text)
		usage := collectModuleUsage(source, "entry.js", model.ModuleResolver{})
		if usage.Executable != nodeShebang.Test(source.Text()) {
			test.Errorf("executable classification differs for %q", text)
		}
	}
}

// testdata/module_usage_expected.json holds the recorded module usage for testdata/module_usage_sources.json under
// Node, with `absolute: false` and `runtime: false` dropped (a Go bool cannot tell them from absent) and a file match
// reduced to true.

func importedNamesValue(names model.ImportedNames) any {
	if names.All {
		return "all"
	}
	if names.Names == nil {
		return []string{}
	}
	return names.Names
}

func usageValue(usage model.ModuleUsage) map[string]any {
	exports := []any{}
	for _, exported := range usage.Exports {
		entry := map[string]any{"name": exported.Name, "line": exported.Line, "column": exported.Column}
		if exported.ExposedBy != nil {
			entry["exposedBy"] = exported.ExposedBy
		}
		if exported.MakePrivate != nil {
			entry["makePrivate"] = map[string]any{
				"file": exported.MakePrivate.File, "line": exported.MakePrivate.Line,
				"before": exported.MakePrivate.Before, "after": exported.MakePrivate.After,
			}
		}
		for key, enabled := range map[string]bool{
			"runtime": exported.Runtime, "needsCompiler": exported.NeedsCompiler,
			"forwardsImportedType": exported.ForwardsImportedType, "usedInModule": exported.UsedInModule,
		} {
			if enabled {
				entry[key] = true
			}
		}
		exports = append(exports, entry)
	}
	imports := []any{}
	for _, moduleImport := range usage.Imports {
		imports = append(imports, map[string]any{"to": moduleImport.To, "names": importedNamesValue(moduleImport.Names)})
	}
	reexports := []any{}
	for _, reexport := range usage.Reexports {
		entry := map[string]any{"to": reexport.To}
		if reexport.Star {
			entry["star"] = true
		}
		if reexport.Namespace != "" {
			entry["namespace"] = reexport.Namespace
		}
		if reexport.Pairs != nil {
			pairs := []any{}
			for _, pair := range reexport.Pairs {
				pairs = append(pairs, map[string]any{"exported": pair.Exported, "local": pair.Local})
			}
			entry["pairs"] = pairs
		}
		reexports = append(reexports, entry)
	}
	dynamic := []any{}
	for _, site := range usage.DynamicUnresolved {
		entry := map[string]any{"line": site.Line, "column": site.Column}
		if site.Directory != nil {
			entry["directory"] = *site.Directory
		}
		if site.Absolute {
			entry["absolute"] = true
		}
		if site.FileMatch != nil {
			entry["fileMatch"] = true
		}
		dynamic = append(dynamic, entry)
	}
	unresolved := []any{}
	for _, item := range usage.Unresolved {
		unresolved = append(unresolved, map[string]any{"specifier": item.Specifier, "names": importedNamesValue(item.Names)})
	}
	uncertainTypes := []any{}
	for _, item := range usage.UncertainTypeImports {
		uncertainTypes = append(uncertainTypes, map[string]any{"specifier": item.Specifier, "names": importedNamesValue(item.Names)})
	}
	uncertainRuntime := []any{}
	for _, specifier := range usage.UncertainRuntimeImports {
		uncertainRuntime = append(uncertainRuntime, specifier)
	}
	return map[string]any{
		"executable": usage.Executable, "reportsCliFailure": usage.ReportsCliFailure, "exportEquals": usage.ExportEquals,
		"thenReadsModule": usage.ThenReadsModule, "exports": exports, "imports": imports, "reexports": reexports,
		"dynamicUnresolved": dynamic, "unresolved": unresolved, "uncertainTypeImports": uncertainTypes,
		"uncertainRuntimeImports": uncertainRuntime,
	}
}

func TestCollectModuleUsageMatchesNode(test *testing.T) {
	var sources []struct {
		File string `json:"file"`
		Text string `json:"text"`
	}
	sourcesJSON, err := os.ReadFile("testdata/module_usage_sources.json")
	if err != nil {
		test.Fatal(err)
	}
	if err := json.Unmarshal(sourcesJSON, &sources); err != nil {
		test.Fatal(err)
	}
	expectedJSON, err := os.ReadFile("testdata/module_usage_expected.json")
	if err != nil {
		test.Fatal(err)
	}
	var expected map[string]any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		test.Fatal(err)
	}
	known := map[string]bool{
		"src/b.ts": true, "src/c.ts": true, "src/d.ts": true, "src/side.ts": true, "src/e.ts": true, "src/n.ts": true,
		"src/t.ts": true, "src/w.ts": true, "src/dir/x.ts": true, "src/x/y.ts": true,
	}
	resolver := model.ModuleResolver{Resolve: func(specifier string, _ string, _ *ast.Node, onUnscanned func(model.UnscannedLocation)) (string, bool) {
		if strings.HasPrefix(specifier, "./") {
			withoutQuery, _, _ := strings.Cut(specifier[2:], "?")
			target := "src/" + withoutQuery + ".ts"
			if known[target] {
				return target, true
			}
			onUnscanned(model.UnscannedLocationProject)
			return "", false
		}
		if specifier == "left-pad" {
			onUnscanned(model.UnscannedLocationPackage)
		}
		return "", false
	}}
	for _, source := range sources {
		if expected[source.File] == nil {
			test.Fatalf("no expected usage for %s", source.File)
		}
		usage := collectModuleUsage(createSourceFile("C:/proj/"+source.File, source.Text), source.File, resolver)
		encoded, err := json.Marshal(usageValue(usage))
		if err != nil {
			test.Fatal(err)
		}
		var actual any
		if err := json.Unmarshal(encoded, &actual); err != nil {
			test.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected[source.File]) {
			expectedEncoded, _ := json.MarshalIndent(expected[source.File], "", " ")
			actualEncoded, _ := json.MarshalIndent(actual, "", " ")
			test.Errorf("%s differs\nwant %s\ngot  %s", source.File, expectedEncoded, actualEncoded)
		}
	}
}

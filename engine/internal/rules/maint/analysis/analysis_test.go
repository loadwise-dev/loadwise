package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const cycleTail = ". Modules in a cycle cannot be loaded, tested or changed independently. Move the code both sides need into a new module that imports neither, or pass the value in as a parameter instead of importing it. A lazy `require()` only hides the cycle."

// The expected JSON is what lib/maintainability/architecture/graph.ts prints for the same input.
func TestCheckGraphMatchesTypeScript(t *testing.T) {
	findings := CheckGraph(GraphInput{
		Files: []string{"b.ts", "a.ts", "c.ts", "src/x.ts", "lib/y.ts", "d.ts", "d.ts"},
		Edges: []model.ModuleEdge{
			{From: "a.ts", To: "b.ts", Line: 1, Column: 1},
			{From: "b.ts", To: "c.ts", Line: 2, Column: 3},
			{From: "c.ts", To: "a.ts", Line: 4, Column: 5},
			{From: "d.ts", To: "d.ts", Line: 1, Column: 2},
			{From: "src/x.ts", To: "lib/y.ts", Line: 7, Column: 8},
			{From: "a.ts", To: "d.ts", Line: 9, Column: 9, Kind: model.ImportKindDeferred},
		},
		Boundaries: []model.FolderBoundary{{From: "src/", Disallow: []string{"lib"}}},
	})
	boundaryMessage := "Declared folder boundary prohibits this dependency on lib/y.ts. Importing across the boundary couples the layers the policy keeps apart. Remove the import and let a layer allowed to use both call them, passing the result in as an argument."
	expected := []string{
		`{"file":"a.ts","line":1,"column":1,"ruleId":"dependency-cycle","message":"Dependency cycle: a.ts → b.ts → c.ts → a.ts` + cycleTail + `","related":[{"file":"b.ts","line":2,"column":3},{"file":"c.ts","line":4,"column":5}]}`,
		`{"file":"d.ts","line":1,"column":2,"ruleId":"dependency-cycle","message":"Dependency cycle: d.ts → d.ts` + cycleTail + `","related":[]}`,
		`{"file":"src/x.ts","line":7,"column":8,"ruleId":"folder-boundary","message":"` + boundaryMessage + `"}`,
	}
	if len(findings) != len(expected) {
		t.Fatalf("got %d findings, want %d", len(findings), len(expected))
	}
	for index, finding := range findings {
		encoded, err := finding.MarshalJSON()
		if err != nil || string(encoded) != expected[index] {
			t.Errorf("finding %d:\n got %s\nwant %s", index, encoded, expected[index])
		}
	}
}

func TestDirectoryAndWithin(t *testing.T) {
	for input, want := range map[string]string{"src/": "src", "./": ".", "": ".", "/": "/", "a\\b\\": "a/b", "a//b/../c": "a/c", "..": ".."} {
		if got := directory(input); got != want {
			t.Errorf("directory(%q) = %q, want %q", input, got, want)
		}
	}
	if !within("src/a.ts", "src") || within("srcx/a.ts", "src") || !within("anything", ".") {
		t.Error("within mismatch")
	}
}

func TestFactsKeyIsStableAndSensitive(t *testing.T) {
	options := model.AnalysisOptions{DeclarativeRules: []model.DeclarativeImportRule{{RuleID: "r", Module: "m", Message: "x", Level: "warn"}}}
	disk := model.DiskFacts{Size: 3, UTF16: false}
	first := FactsKey("env", "abc", disk, options)
	if first != FactsKey("env", "abc", disk, options) || len(first) != 64 {
		t.Fatal("key not stable")
	}
	for _, changed := range []string{FactsKey("env2", "abc", disk, options), FactsKey("env", "abd", disk, options), FactsKey("env", "abc", model.DiskFacts{Size: 3, UTF16: true}, options), FactsKey("env", "abc", disk, model.AnalysisOptions{})} {
		if changed == first {
			t.Fatal("key ignores an input")
		}
	}
}

func TestResolveImportTarget(t *testing.T) {
	missing := func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) { return "", false }
	if target := ResolveImportTarget(missing, "node:test", "a.ts", nil); !target.External || !target.IsMissing {
		t.Errorf("builtin: %+v", target)
	}
	if target := ResolveImportTarget(missing, "./x", "a.ts", nil); !target.IsMissing || target.External {
		t.Errorf("relative: %+v", target)
	}
	if !isBuiltin("fs/promises") || isBuiltin("test") || !isBuiltin("node:test") || isBuiltin("node:nope") {
		t.Error("isBuiltin mismatch")
	}
	for specifier, want := range map[string]bool{"./a": true, "../a": true, "@/a": true, "~/a": true, "#a": true, "@scope/a": false, "pkg": false} {
		if projectSpecifierHead(specifier) != want {
			t.Errorf("projectSpecifierHead(%q) != %v", specifier, want)
		}
	}
}

func TestCompareLocations(t *testing.T) {
	locations := []model.SourceLocation{{File: "b", Line: 1}, {File: "a", Line: 2, Column: 1}, {File: "a", Line: 2}}
	jskit.SortStable(locations, compareLocations)
	var names []string
	for _, location := range locations {
		names = append(names, location.File)
	}
	if strings.Join(names, "") != "aab" || locations[0].Column != 0 {
		t.Errorf("got %v", locations)
	}
}

// The expected digests are what lib/maintainability/analysis/file-facts-cache.ts computes for the same input.
func TestFactsKeyMatchesTypeScript(t *testing.T) {
	maxClassLines, maxDepth, minDuplicateNodes := 7, 3, 40
	options := model.AnalysisOptions{
		Limits: &model.AnalysisLimits{
			SizeLimits:            model.SizeLimits{LargeModuleLines: 600, LargeClassMembers: 30, LongParameterCount: 5},
			MaxClassLines:         &maxClassLines,
			MaxDepth:              &maxDepth,
			AllowedConsoleMethods: []string{"warn", "error"},
			MinDuplicateNodes:     &minDuplicateNodes,
		},
		DeclarativeRules: []model.DeclarativeImportRule{{RuleID: "project-x--a", Module: "lodash", Message: `No "lodash" é`, Level: "warn"}},
	}
	if got := FactsKey("env", "text é", model.DiskFacts{Size: 12, UTF16: true}, options); got != "cb694d25579a130248c55b04c9d90122d040bd8ee856df490fbd193c099cd6a8" {
		t.Errorf("limits and rules: %s", got)
	}
	if got := FactsKey("env", "", model.DiskFacts{Size: 12}, model.AnalysisOptions{}); got != "1e145b5bb5e8e620e471037391dc8e50374e4dbea1a4e36979e5feee50d62f1d" {
		t.Errorf("no options: %s", got)
	}
}

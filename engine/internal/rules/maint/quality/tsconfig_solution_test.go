package quality

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func assertStrictSolutionFindings(test *testing.T, configs map[string]string, scope string, want []string) {
	test.Helper()
	const root = "/repo/"
	files := map[string]string{root + ".git/HEAD": ""}
	var inventory []string
	for file, contents := range configs {
		files[root+file] = contents
		if relative, ok := strings.CutPrefix(file, scope); ok {
			inventory = append(inventory, relative)
		}
	}
	var got []string
	for _, finding := range CheckTsconfigStrictness(vfstest.FromMap(files, true), root+scope, inventory) {
		got = append(got, finding.File()+":"+strconv.Itoa(finding.Line()))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		test.Errorf("strictness findings under %q = %v, want %v", root+scope, got, want)
	}
}

func TestStrictSolutionInheritsReportedOptOut(test *testing.T) {
	configs := map[string]string{
		"tsconfig.base.json": `{"compilerOptions":{"strict":false,"strictNullChecks":true,"noImplicitAny":false}}`,
		"app/tsconfig.json":  `{"extends":"../tsconfig.base.json","files":[],"include":[],"compilerOptions":{"module":"preserve"}}`,
		"app/tsconfig.lib.json": `{
 "extends":"./tsconfig.json","include":["src"]}`,
		"app/tsconfig.shared.json": `{"extends":"./tsconfig.json","files":[]}`,
		"app/tsconfig.build.json":  `{"extends":"./tsconfig.shared.json","include":["build"]}`,
		"app/tsconfig.local.json": `{"extends":"./tsconfig.json",
 "compilerOptions":{"strict":false}}`,
	}
	assertStrictSolutionFindings(test, configs, "", []string{"app/tsconfig.local.json:2", "tsconfig.base.json:1"})
	assertStrictSolutionFindings(test, configs, "app/", []string{"tsconfig.build.json:1", "tsconfig.lib.json:2", "tsconfig.local.json:2"})
}

func TestStrictSolutionKeepsLocalAndAmbiguousOptOuts(test *testing.T) {
	configs := map[string]string{
		"tsconfig.base.json":     `{"compilerOptions":{"strict":false}}`,
		"tsconfig.solution.json": `{"extends":"./tsconfig.base.json","files":[]}`,
		"tsconfig.override.json": `{"extends":"./tsconfig.base.json","files":[],"compilerOptions":{"strict":false}}`,
		"tsconfig.guarded.json":  `{"extends":"./tsconfig.override.json"}`,
		"tsconfig.changed.json":  `{"extends":"./tsconfig.solution.json","compilerOptions":{"strictNullChecks":true}}`,
		"tsconfig.multiple.json": `{"extends":["./tsconfig.solution.json","./tsconfig.override.json"]}`,
		"tsconfig.cycle-a.json":  `{"extends":"./tsconfig.cycle-b.json","files":[]}`,
		"tsconfig.cycle-b.json":  `{"extends":"./tsconfig.cycle-a.json","files":[],"compilerOptions":{"strict":false}}`,
		"tsconfig.circular.json": `{"extends":"./tsconfig.cycle-a.json"}`,
	}
	assertStrictSolutionFindings(test, configs, "", []string{
		"tsconfig.base.json:1",
		"tsconfig.changed.json:1",
		"tsconfig.circular.json:1",
		"tsconfig.guarded.json:1",
		"tsconfig.multiple.json:1",
	})
}

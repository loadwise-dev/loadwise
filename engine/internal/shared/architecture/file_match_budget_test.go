package architecture

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of test/maintainability/unused/file-match-budget.test.ts.

func contextCallLoad(t *testing.T, pattern string) FileMatchLoadResult {
	t.Helper()
	file := parse(t, "require.context('./', true, "+pattern+");")
	return FileMatchLoad(findNode(file, ast.IsCallExpression), "src/index.ts", nil)
}

func TestContextPatternsAgainstTheBacktrackingBudget(t *testing.T) {
	var branches []string
	for index := range 16 {
		branches = append(branches, "a"+strconv.Itoa(index))
	}
	sixteen := "(" + strings.Join(branches, "|") + ")"
	// A pattern outside the budget is not run; its call stays a site scoped to its directory.
	for notRun, patterns := range map[bool][]string{
		false: {
			`/\.stories\.(js|jsx|ts|tsx|mdx)$/`, `/^\.\/.*\.vue$/`, `/\.(test|spec)\.[jt]sx?$/`, `/.*\.vue$/`,
			`/components\/.*\/index\.js$/`, `/\.(?:js|ts)x?$/`, `/^\.\/[a-z]{2}\.json$/`, `/^[\][*+?()|]+$/`,
			`/^\.\/.{0,30}.{0,30}x$/`, `/^\.\/.*.*x?y?z?$/`, `/^(js|jsx|ts|tsx|mdx)$/`, `/^.*.*x?/`,
			`/^(?:a|b)(?<name>c)x*?y+?$/`, `/^[a-z]{2}[0-9]{1,1}a{0,1}$/`, `/^a{2}b{3}c{4}d{5}$/`,
		},
		true: {
			`/^\[a*b*c*$/`, `/^[ab]a*b*c*$/`, `/^[z-a]$/`, `/^\.\/.{0,30}.{0,30}.{0,30}!$/`,
			`/^\.\/(a|b)?(a|b)?(a|b)?(a|b)?.*.*!$/`, `/^a?a?a?a?$/`, `/^x*?y+?z*$/`, `/.*.*.?.?.?Z/`, `/a.*|^b.*c.*/`,
			"/^.*.*" + sixteen + sixteen + sixteen + "x?y?z?!$/",
		},
	} {
		for _, pattern := range patterns {
			load := contextCallLoad(t, pattern)
			if load.Unmatched != nil != notRun || load.FileMatch != nil == notRun {
				t.Errorf("%s: %+v", pattern, load)
			}
		}
	}
}

func importTargets(files []string, sites map[string][]model.DynamicLoadSite) []string {
	usages := make([]model.ModuleUsage, len(files))
	for index, file := range files {
		usages[index].DynamicUnresolved = sites[file]
	}
	targets := []string{}
	for _, item := range FileMatchImports(files, usages, nil) {
		targets = append(targets, item.To)
	}
	return targets
}

func TestBoundedTermsFinishOnAVeryLongPath(t *testing.T) {
	load := contextCallLoad(t, `/^\.\/`+strings.Repeat(".{0,30}", 2)+`x$/`)
	if load.FileMatch == nil {
		t.Fatalf("%+v", load)
	}
	files := []string{"src/index.ts", "src/" + strings.Repeat("a", 20_000) + ".ts"}
	started := time.Now()
	importTargets(files, map[string][]model.DynamicLoadSite{
		"src/index.ts": {fileMatchSite(Position{Line: 1, Column: 1}, "src/index.ts", *load.FileMatch)},
	})
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("took %v", elapsed)
	}
}

func TestOverlappingAndRepeatedPatternsImportAFileOnce(t *testing.T) {
	glob := FileMatch{Kind: model.FileMatchKindGlob, Include: []string{"src/views/*.ts"}, Exclude: []string{"src/views/detail.ts"}}
	context := FileMatch{Kind: model.FileMatchKindContext, Directory: "src/views"}
	files := []string{"src/index.ts", "src/views/home.ts", "src/views/detail.ts", "src/other.ts"}
	got := importTargets(files, map[string][]model.DynamicLoadSite{"src/index.ts": {
		fileMatchSite(Position{Line: 1, Column: 1}, "src/index.ts", glob),
		fileMatchSite(Position{Line: 2, Column: 1}, "src/index.ts", context),
	}})
	if want := []string{"src/views/home.ts", "src/views/detail.ts"}; !reflect.DeepEqual(got, want) {
		t.Errorf("imports %v", got)
	}

	everything := FileMatch{Kind: model.FileMatchKindGlob, Include: []string{"src/**/*.ts"}, Exclude: []string{}}
	callSites := func(file string) []model.DynamicLoadSite {
		return []model.DynamicLoadSite{
			fileMatchSite(Position{Line: 1, Column: 1}, file, everything),
			fileMatchSite(Position{Line: 2, Column: 1}, file, everything),
		}
	}
	callers := []string{}
	sites := map[string][]model.DynamicLoadSite{}
	for index := range 50 {
		caller := "src/caller" + strconv.Itoa(index) + ".ts"
		callers = append(callers, caller)
		sites[caller] = callSites(caller)
	}
	got = importTargets(append(slices.Clone(callers), "src/view.ts", "other/outside.ts"), sites)
	want := append(slices.Clone(callers), "src/view.ts")
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("imports %v", got)
	}
	lone := importTargets([]string{"src/caller0.ts", "src/view.ts"},
		map[string][]model.DynamicLoadSite{"src/caller0.ts": callSites("src/caller0.ts")})
	if !slices.Equal(lone, []string{"src/view.ts"}) {
		t.Errorf("a lone call loads %v", lone)
	}
}

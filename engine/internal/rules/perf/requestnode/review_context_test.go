package requestnode

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func reviewSource(text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/review.ts", Path: "/review.ts"}, text, core.ScriptKindTS)
}

func TestReviewedReason(t *testing.T) {
	for _, test := range []struct {
		text         string
		line         int
		ruleID, want string
	}{
		// TypeScript treats a comment after U+2028 as a trailing comment, so it is not a directive.
		{"const x = '😀'\u2028\t// loadwise-reviewed ab-c -- valid 😀\u00a0\r\nwork()", 2, "ab-c", ""},
		{"const x = '😀'\n\t// loadwise-reviewed ab-c -- valid 😀\u00a0\r\nwork()", 2, "ab-c", "Reviewed in source: valid 😀"},
		{"// loadwise-reviewed ab-c -- valid\nwork()", 0, "ab-c", ""},
		{"// loadwise-reviewed ab-c -- valid\nwork()", 1, "ab-d", ""},
		{"// loadwise-reviewed pg-transaction-on-pool -- valid\nwork()", 1, "pg-transaction-on-pool", ""},
		{"/*\n// loadwise-reviewed ab-c -- valid\n*/\nwork()", 2, "ab-c", ""},
		{"const msg = `\n// loadwise-reviewed ab-c -- valid\n`", 2, "ab-c", ""},
		{"// loadwise-reviewed ab-c -- \u00a0invalid\nwork()", 1, "ab-c", ""},
	} {
		if got := ReviewedReason(reviewSource(test.text), test.line, test.ruleID); got != test.want {
			t.Errorf("%q got %q, want %q", test.text, got, test.want)
		}
	}
}

func TestReviewPaths(t *testing.T) {
	files := vfstest.FromMap(map[string]string{"/seeds/root/package.json": "{}", "/seeds/root/src/tsconfig.json": "{}"}, true)
	if got := RelativeToProject(files, "/seeds/root/src/a.ts", false); got != "a.ts" {
		t.Errorf("nearest marker got %q", got)
	}
	if IsSeedSource(files, "/seeds/root/src/a.ts") || !IsSeedSource(files, "/seeds/root/src/DEMO-DATA/a.ts") || !IsSeedSource(files, "/seeds/root/src/a.seed.mts") {
		t.Error("seed classification crossed a root or missed a seed")
	}
	if !IsPredefinedMigrationSource(files, "/seeds/root/src/predefined_migrations/v10-v22/a.ts") {
		t.Error("missed versioned migration")
	}
	if got := WithReviewPaths(func() string { return WithReviewPaths(func() string { return "nested" }) }); got != "nested" {
		t.Errorf("nested scan got %q", got)
	}
	relativize := createProjectRelativizer(files, "/unmarked")
	const file = "/unmarked/src/a.ts"
	if relativize(file, false) != "a.ts" || relativize(file, true) != "src/a.ts" || relativize("/unmarked-other/src/a.ts", true) != "a.ts" {
		t.Error("markerless cwd fallback crossed a boundary or reused an incompatible cache entry")
	}
}

func TestReviewTestWrites(t *testing.T) {
	files := vfstest.FromMap(map[string]string{"/tests/app/package.json": "{}"}, true)
	classify := createTestWriteClassifier(files)
	const expected = "Write in a test source. Verify fixture setup or cleanup semantics."
	if classify("/tests/app/src/write.spec.ts", "prisma-dependent-writes") != expected ||
		classify("/tests/app/src/write.ts", "prisma-dependent-writes") != "" ||
		classify("/tests/app/src/write.spec.ts", "other-rule") != "" {
		t.Error("test writes must match both the project-relative source and the rule")
	}
}

func TestReviewHooks(t *testing.T) {
	for _, test := range []struct {
		text string
		want bool
	}{
		{"import 'vue'; export const useView = (()=>0) as any; work()", true},
		{"import 'react'; useMemo(()=>work())", true},
		{"import 'react'; export const first = 0, useView = ()=>0; work()", false},
		{"import 'react'; usememo(()=>work())", false},
		{"export function useView(){work()}", false},
	} {
		source := reviewSource(test.text)
		context := rule.NewContext(&rule.Scan{}, nil, source, "perf")
		var work *ast.Node
		for _, node := range tsx.Preorder(source) {
			if ast.IsIdentifier(node) && node.Text() == "work" {
				work = node
				break
			}
		}
		if got := ClientHookContext(context, work, source) != ""; got != test.want {
			t.Errorf("hook context for %q got %v", test.text, got)
		}
	}
}

func TestReviewToolingPatterns(t *testing.T) {
	for file, want := range map[string]bool{
		"migrate-users.ts": true, "migrate-users.controller.ts": false, "migrate-routes.ts": true,
		"src/user.migration.mts": true, "migrate-items-router.cjs": false,
	} {
		if migrationScriptPattern.Test(file) != want {
			t.Errorf("migration pattern for %q should be %v", file, want)
		}
	}
	for text, want := range map[string]bool{"module.exports.tool = main": true, "exports.tool = main": true, "module.other.tool = main": false, "module.exports == main": false} {
		source := reviewSource(text)
		if exportsFromModule(rule.NewContext(&rule.Scan{}, nil, source, "perf"), source) != want {
			t.Errorf("export for %q should be %v", text, want)
		}
	}
}

func TestReviewLoopShapes(t *testing.T) {
	for values, want := range map[string]bool{
		"[{},{},{},{},{},{},{},{}] as const": true,
		"[{},{},{},{},{},{},{},{},{}]":       false,
		"[{},1]":                             false,
	} {
		source := reviewSource("for(const value of " + values + "){}")
		if got := smallCatalogue(nil, source.Statements.Nodes[0]); got != want {
			t.Errorf("catalogue %s got %v", values, got)
		}
	}
	for timer, want := range map[string]bool{
		"resolve => setTimeout(resolve, 100)": true,
		"resolve => setTimeout(other, 100)":   false,
		"resolve => setTimeout(resolve)":      false,
	} {
		source := reviewSource("async function poll(){for(let i=0;i<5;i++){await new Promise(" + timer + ")}}")
		loop := tsx.Statements(source.Statements.Nodes[0].Body())[0]
		if got := waitsBetweenPolls(loop); got != want {
			t.Errorf("timer %s got %v", timer, got)
		}
	}
}

package reportcontext

import (
	"reflect"
	"testing"
)

func TestTestPathKind(t *testing.T) {
	cases := []struct {
		file string
		want string
	}{
		{"src/app/page.ts", ""},
		{"src/app/page.spec.ts", "test-file"},
		{"src/app/page.int-spec.tsx", "test-file"},
		{"src/app/page-test.mjs", "test-file"},
		{"src/__tests__/page.ts", "test-directory"},
		{"packages/web/tests/helpers.ts", "test-directory"},
		{"src/fixtures/user.ts", "fixture"},
		{"src/__mocks__/db.ts", "fixture"},
		{"src/e2e/login.ts", "e2e"},
		{"src/login.e2e-spec.ts", "e2e"},
		{"src/test-utils/render.ts", "helper"},
		{"src/jest.setup.ts", "helper"},
		{"src/test-helpers.ts", "helper"},
		{"src/contest.ts", ""},
		{`src\__tests__\page.ts`, "test-directory"},
	}
	for _, testCase := range cases {
		if got := testPathKind(testCase.file); got != testCase.want {
			t.Errorf("testPathKind(%q) = %q, want %q", testCase.file, got, testCase.want)
		}
	}
}

func TestIsVendoredMinified(t *testing.T) {
	cases := map[string]bool{
		"src/vendor/lib.js":   true,
		"vendor/lib.js":       true,
		"src/lib.min.js":      true,
		"src/lib-min.mjs":     true,
		"src/vendors/lib.js":  false,
		"src/lib.minify.js":   false,
		`src\vendor\lib.js`:   true,
		"src/app/service.tsx": false,
	}
	for file, want := range cases {
		if got := IsVendoredMinified(file); got != want {
			t.Errorf("IsVendoredMinified(%q) = %v, want %v", file, got, want)
		}
	}
}

func TestIsMigrationScript(t *testing.T) {
	cases := map[string]bool{
		"scripts/migrate-users.ts":        true,
		"migrate_users.js":                true,
		"src/users.migration.ts":          true,
		"src/users.migrations.mts":        true,
		"src/migrate-users.controller.ts": false,
		// The separator after `migrate` is consumed before the lookahead, as in the TypeScript pattern.
		"src/migrate-routes.ts":                   true,
		"src/migrate-users-service.ts":            false,
		"src/migration.service.ts":                false,
		"src/migrate-users.json":                  false,
		`src\migrate-users.ts`:                    true,
		"src/remigrate-users.ts":                  false,
		"src/migrate-user-handlers.ts":            false,
		"src/migrate-orders.resolver.ts":          false,
		"src/migrate-orders.resolvers-helper.cts": true,
	}
	for file, want := range cases {
		if got := isMigrationScript(file); got != want {
			t.Errorf("isMigrationScript(%q) = %v, want %v", file, got, want)
		}
	}
}

func TestDirectivePattern(t *testing.T) {
	cases := []struct {
		line    string
		rule    string
		matches bool
	}{
		{"// loadwise-reviewed array-repeated-membership -- bounded list", "array-repeated-membership", true},
		{"\t// loadwise-reviewed some-rule -- reason with  spaces", "some-rule", true},
		{"// loadwise-reviewed some-rule -- ", "", false},
		{"// loadwise-reviewed Some-Rule -- reason", "", false},
		{"/* loadwise-reviewed some-rule -- reason */", "", false},
		{"//loadwise-reviewed some-rule -- reason", "", false},
		{"const x = 1; // loadwise-reviewed some-rule -- reason", "", false},
		{"// loadwise-reviewed some-rule -- \u00a0", "", false},
	}
	for _, testCase := range cases {
		match := directive.FindStringSubmatch(trimEnd(testCase.line))
		if (match != nil) != testCase.matches {
			t.Errorf("directive on %q: matched %v, want %v", testCase.line, match != nil, testCase.matches)
			continue
		}
		if match != nil && match[1] != testCase.rule {
			t.Errorf("directive on %q: rule %q, want %q", testCase.line, match[1], testCase.rule)
		}
	}
}

func TestHasReviewMarkers(t *testing.T) {
	if !HasReviewMarkers("x\n// loadwise-reviewed a -- b\n") {
		t.Error("marker not found")
	}
	if HasReviewMarkers("// loadwise reviewed") {
		t.Error("marker found in text without it")
	}
}

func TestTrimEnd(t *testing.T) {
	cases := map[string]string{
		"a \t\r\n":       "a",
		"a\u00a0\u2028":  "a",
		" a":             " a",
		"a\u200bb  ":     "a\u200bb",
		"":               "",
		"\ufeff\u3000":   "",
		"// x -- why\r":  "// x -- why",
		"keep inner  \n": "keep inner",
	}
	for text, want := range cases {
		if got := trimEnd(text); got != want {
			t.Errorf("trimEnd(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestCallNames(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"save(x); load<T>(y); run?.(z)", []string{"save", "load", "run"}},
		{"a.b.c(1)", []string{"c"}},
		{"12abc(1)", []string{"abc"}},
		{"x12abc(1)", []string{"x12abc"}},
		{"name (1)", []string{"name"}},
		{"name\u00a0\n(1)", []string{"name"}},
		{"plain + other", nil},
		{"$dollar_(1) _under(2)", []string{"$dollar_", "_under"}},
		{"if (x) {}", []string{"if"}},
		{"value?.prop", nil},
		{"fn?. (1)", []string{"fn"}},
	}
	for _, testCase := range cases {
		got := callNames(testCase.text)
		want := map[string]bool{}
		for _, name := range testCase.want {
			want[name] = true
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("callNames(%q) = %v, want %v", testCase.text, got, want)
		}
	}
}

func TestIsLoopRule(t *testing.T) {
	cases := map[string]bool{
		"prisma-query-in-loop":    true,
		"orm-query-in-loop":       true,
		"service-query-in-loop":   false,
		"sequential-http-in-loop": true,
		"array-repeated-find":     false,
		"query-in-loop":           false,
	}
	for ruleID, want := range cases {
		if got := IsLoopRule(ruleID); got != want {
			t.Errorf("IsLoopRule(%q) = %v, want %v", ruleID, got, want)
		}
	}
}

func TestPathHelpers(t *testing.T) {
	parents := map[string]string{
		"C:/a/b":   "C:/a",
		"C:/a":     "C:/",
		"C:/":      "C:/",
		"/a/b":     "/a",
		"/a":       "/",
		"/":        "/",
		"relative": "relative",
	}
	for directory, want := range parents {
		if got := parentDirectory(directory); got != want {
			t.Errorf("parentDirectory(%q) = %q, want %q", directory, got, want)
		}
	}
	resolved := map[[2]string]string{
		{"C:/repo", "./bin/cli.js"}:      "C:/repo/bin/cli.js",
		{"C:/repo", "bin\\cli.js"}:       "C:/repo/bin/cli.js",
		{"C:/repo/pkg", "../tools/x.js"}: "C:/repo/tools/x.js",
		{"/repo", "/abs/file.js"}:        "/abs/file.js",
		{"C:/repo", "D:/other/file.js"}:  "D:/other/file.js",
	}
	for input, want := range resolved {
		if got := resolvePath(input[0], input[1]); got != want {
			t.Errorf("resolvePath(%q, %q) = %q, want %q", input[0], input[1], got, want)
		}
	}
	if !isAbsolutePath("C:/x") || !isAbsolutePath("/x") || isAbsolutePath("x/y") || isAbsolutePath("C:x") {
		t.Error("isAbsolutePath classifies a path wrongly")
	}
	if !isOutsideRelative("../x") || !isOutsideRelative("..foo") || isOutsideRelative("a/../b") {
		t.Error("isOutsideRelative classifies a path wrongly")
	}
}

func TestContextPatterns(t *testing.T) {
	cases := []struct {
		name    string
		matches func(string) bool
		text    string
		want    bool
	}{
		{"seed folder", seedSourcePattern.MatchString, "prisma/seeds/users.ts", true},
		{"seed file", seedSourcePattern.MatchString, "prisma/seed.ts", true},
		{"data folder", seedSourcePattern.MatchString, "src/data/users.ts", false},
		{"benchmark file", benchmarkSourcePattern.MatchString, "src/sort.bench.ts", true},
		{"benchmark folder", benchmarkSourcePattern.MatchString, "benchmarks/sort.ts", true},
		{"benchmarked word", benchmarkSourcePattern.MatchString, "src/benchmarked.ts", false},
		{"tooling folder", toolingDirectoryPattern.MatchString, "packages/scripts/run.ts", true},
		{"database script", databaseScriptPattern.MatchString, "database/run-backfill.ts", true},
		{"database cli", databaseScriptPattern.MatchString, "database/jobs/seed.cli.ts", true},
		{"database app code", databaseScriptPattern.MatchString, "database/models/user.ts", false},
		{"blocking tooling", blockingToolingDirectoryPattern.MatchString, "docker/entry.ts", true},
		{"blocking test support", blockingToolingDirectoryPattern.MatchString, "test-support/db.ts", true},
		{"build config", buildConfigPattern.MatchString, "vite.config.mts", true},
		{"client source", clientSourcePattern.MatchString, "src/App.tsx", true},
		{"server source", clientSourcePattern.MatchString, "src/app.ts", false},
		{"background path", backgroundPathPattern.MatchString, "src/jobs/send.ts", true},
		{"background file", backgroundPathPattern.MatchString, "src/send.worker.ts", true},
		{"script path", scriptPathPattern.MatchString, "src/scripts/send.ts", true},
		{"hook name", hookNamePattern.MatchString, "useThing", true},
		{"not a hook name", hookNamePattern.MatchString, "user", false},
	}
	for _, testCase := range cases {
		if got := testCase.matches(testCase.text); got != testCase.want {
			t.Errorf("%s: %q matched %v, want %v", testCase.name, testCase.text, got, testCase.want)
		}
	}
}

func TestRequestHandlerParameterPatterns(t *testing.T) {
	for _, name := range []string{"req", "_req", "request"} {
		if !requestParameterPattern.MatchString(name) {
			t.Errorf("%q should be a request parameter", name)
		}
	}
	for _, name := range []string{"required", "rq", "requests"} {
		if requestParameterPattern.MatchString(name) {
			t.Errorf("%q should not be a request parameter", name)
		}
	}
	for _, name := range []string{"res", "_response", "reply", "h"} {
		if !responseParameterPattern.MatchString(name) {
			t.Errorf("%q should be a response parameter", name)
		}
	}
	if !nextRouteFilePattern.MatchString("C:/repo/app/api/users/route.ts") || nextRouteFilePattern.MatchString("C:/repo/app/api/users/routes.ts") {
		t.Error("nextRouteFilePattern classifies a path wrongly")
	}
	if !nextPagesAPIFilePattern.MatchString("C:/repo/pages/api/users.ts") || nextPagesAPIFilePattern.MatchString("C:/repo/pages/users.ts") {
		t.Error("nextPagesAPIFilePattern classifies a path wrongly")
	}
}

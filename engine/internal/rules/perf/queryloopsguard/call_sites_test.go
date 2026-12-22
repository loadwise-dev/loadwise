package queryloopsguard

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// The text of every call of the first function written in a file, sorted.
func callsOfFirstFunction(t *testing.T, project *testprogram.Project, name string) []string {
	t.Helper()
	fn := testprogram.Find(project.File(t, name), ast.IsFunctionLikeDeclaration)
	if fn == nil {
		t.Fatalf("no function in %s", name)
	}
	calls := []string{}
	for _, call := range CreateSummaries(project.Program).CallSites(fn) {
		calls = append(calls, testprogram.Text(ast.GetSourceFileOfNode(call), call))
	}
	slices.Sort(calls)
	return calls
}

// Cases of test/security/taint-summaries.test.ts.
func TestCallSitesFollowTheSpellingsOfAFunction(t *testing.T) {
	const consume = "export function consume(value: string) { return value; }"
	for _, test := range []struct {
		name, function string
		files          map[string]string
		want           []string
	}{
		{"import alias", "consume.ts", map[string]string{
			"consume.ts": consume,
			"main.ts":    "import { consume as run } from './consume.js';\nrun('first');",
		}, []string{"run('first')"}},
		{"alias imported by two files", "consume.ts", map[string]string{
			"consume.ts": consume,
			"main.ts":    "import { consume as run } from './consume.js';\nrun('first');",
			"other.ts":   "import { consume as run } from './consume.js';\nrun('second');",
		}, []string{"run('first')", "run('second')"}},
		{"re-exported default and local call", "docs.ts", map[string]string{
			"docs.ts":  "export default function read(value: string) { return value; } read('local');",
			"index.ts": "export { default as loadDoc } from './docs.js';",
			"main.ts":  "import { loadDoc as lookup } from './index.js'; lookup('external');",
		}, []string{"lookup('external')", "read('local')"}},
		{"anonymous default export", "docs.ts", map[string]string{
			"docs.ts": "export default function (name: string) { return name; }",
			"main.ts": "import loadDoc from './docs.js';\nloadDoc('first');",
		}, []string{"loadDoc('first')"}},
		{"default exported arrow", "arrow.ts", map[string]string{
			"arrow.ts": "export default (name: string) => name;",
			"main.ts":  "import loadArrow from './arrow.js';\nloadArrow('first');",
		}, []string{"loadArrow('first')"}},
		{"module.exports", "read.js", map[string]string{
			"read.js":  "module.exports = function (name) { return name; };",
			"route.js": "const read = require('./read');\nread('first');",
		}, []string{"read('first')"}},
		{"local alias", "main.ts", map[string]string{
			"main.ts": "function findRenamed(value: string) { return value; }\nconst lookup = findRenamed;\nlookup('second');",
		}, []string{"lookup('second')"}},
	} {
		project := testprogram.New(t, test.files, func(options *core.CompilerOptions) { options.AllowJs = core.TSTrue })
		if got := callsOfFirstFunction(t, project, test.function); !slices.Equal(got, test.want) {
			t.Errorf("%s: calls %q, want %q", test.name, got, test.want)
		}
	}
}

func TestCallSitesKeepSourceOrderInEachFile(t *testing.T) {
	const source = "export function record(value: string) { return value; }\nrecord('first');\nrecord('second');"
	project := testprogram.New(t, map[string]string{"main.ts": source, "separate.ts": source})
	summaries := CreateSummaries(project.Program)
	for _, name := range []string{"main.ts", "separate.ts"} {
		file := project.File(t, name)
		var calls []string
		for _, call := range summaries.CallSites(testprogram.Find(file, ast.IsFunctionDeclaration)) {
			calls = append(calls, testprogram.Text(file, call))
		}
		if want := []string{"record('first')", "record('second')"}; !slices.Equal(calls, want) {
			t.Errorf("%s: calls %q", name, calls)
		}
	}
}

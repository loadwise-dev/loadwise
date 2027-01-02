package requestsequelize

import (
	"maps"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func deferredQueryFile(body string) *ast.SourceFile {
	const name = "/deferred.ts"
	source := "async function load() { const pending = db('users');\n" + body + "\n}"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
}

func TestDeferredAwaitNames(t *testing.T) {
	for _, sample := range []struct {
		body, name string
	}{
		{"return pending;", ""},
		{"pending.then(read);", ""},
		{"// await pending\nlog('await pending');", ""},
		{"await pending.first();", ""},
		{"await db.pending;", ""},
		{"await /* keep */ ((pending!) as unknown);", "pending"},
		{"const alias = pending; await alias;", "alias"},
		{"return async () => await pending;", "pending"},
		{`await pend\u0069ng;`, "pending"},
		{`\u0061wait pending;`, "pending"},
		{`aw\u{61}it pending;`, "pending"},
	} {
		file := deferredQueryFile(sample.body)
		got := deferredAwaitNames(file)
		want := map[string]bool{}
		if sample.name != "" {
			want[sample.name] = true
		}
		if !maps.Equal(got, want) || !maps.Equal(got, collectAwaitedIdentifiers(file)) {
			t.Errorf("%q: got %v, want %v", sample.body, got, want)
		}
	}
}

// Measure the first per-file index build, excluding parsing and cache hits.
func BenchmarkDeferredAwaitNames(b *testing.B) {
	body := strings.Repeat("if (ready) { const job = queue.next(); consume(job); }\n", 256)
	for _, sample := range []struct{ name, source string }{
		{"absent", body},
		{"early", "await pending;\n" + body},
		{"late", body + "await pending;"},
		{"member", body + "await pending.first();"},
		{"escaped", body + `\u0061wait pending;`},
	} {
		file := deferredQueryFile(sample.source)
		want := collectAwaitedIdentifiers(file)
		for _, mode := range []struct {
			name    string
			collect func(*ast.SourceFile) map[string]bool
		}{{"walk", collectAwaitedIdentifiers}, {"guard", deferredAwaitNames}} {
			b.Run(sample.name+"/"+mode.name, func(b *testing.B) {
				b.ReportAllocs()
				var got map[string]bool
				for b.Loop() {
					got = mode.collect(file)
				}
				if !maps.Equal(got, want) {
					b.Fatalf("got %v, want %v", got, want)
				}
			})
		}
	}
}

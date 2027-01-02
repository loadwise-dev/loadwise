package coresuspicious

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSwallowedCacheRechecksHandlerTypes(t *testing.T) {
	const file = "service.ts"
	const custom = "export type Job = { catch(callback: () => void): void };"
	const pending = "export type Job = Promise<void>;"
	var source strings.Builder
	source.WriteString("import type { Job } from './job';\nPromise.reject(1).catch(() => {});\n")
	for _, example := range []struct{ name, body string }{
		{"plain", "return 1;"},
		{"ambiguous", "return 'catch';"},
		{"fulfilled", "Promise.resolve(1).then(() => {});"},
		{"typed", "job.catch(() => {});"},
		{"nested", `function run() { Promise.reject(1)["th\x65n"](undefined, () => {}); }`},
		{"escaped", `Promise.reject(1).ca\u0074ch(() => {});`},
		{"caught", "try { task(); } catch {}"},
	} {
		source.WriteString("export function " + example.name + "(job: Job) {\n")
		source.WriteString(strings.Repeat("  Math.max(1, 2);\n", 20))
		source.WriteString(example.body + "\n}\n")
	}
	source.WriteString("Promise.reject(2).catch(() => {});\n")
	run := func(text, job string, index *functioncache.Index, want int) ([]byte, *ast.SourceFile) {
		t.Helper()
		project := testprogram.New(t, map[string]string{file: text, "job.ts": job})
		parsed := project.File(t, file)
		project.Engine.Scan.Functions = index
		context := rule.NewContext(project.Engine.Scan, project.Engine, parsed, "rel")
		found := CheckSwallowedErrors(context, file, nil)
		if len(found) != want {
			t.Errorf("expected %d findings, got %d", want, len(found))
		}
		result, err := json.Marshal(found)
		if err != nil {
			t.Fatal(err)
		}
		return result, parsed
	}
	index := functioncache.New(nil)
	_, parsed := run(source.String(), custom, index, 5)
	saved := index.Encode()
	previous := functioncache.New(saved)
	tsx.ForEachChild(parsed.AsNode(), func(node *ast.Node) {
		if ast.IsFunctionDeclaration(node) {
			name := node.Name().Text()
			want := name == "ambiguous" || name == "fulfilled"
			if got := previous.Unchanged(parsed, node, functioncache.NoRejectionHandlers); got != want {
				t.Errorf("%s cached = %v, want %v", name, got, want)
			}
		}
	})
	for _, example := range []struct {
		text string
		want int
	}{
		{source.String(), 6},
		{strings.Replace(source.String(), "return 'catch';", "job.catch(() => {});", 1), 7},
	} {
		warm, _ := run(example.text, pending, functioncache.New(saved), example.want)
		cold, _ := run(example.text, pending, nil, example.want)
		if !bytes.Equal(warm, cold) {
			t.Errorf("cached findings %s differ from uncached %s", warm, cold)
		}
	}
}

func BenchmarkSwallowedCache(b *testing.B) {
	const file = "service.ts"
	for _, sample := range []struct{ name, tail string }{
		{"plain", "return 1;"},
		{"ambiguous", "return 'catch';"},
		{"handler", "job.catch(() => {});"},
	} {
		source := "export function run(job: unknown) {\n" + strings.Repeat("Math.max(1, 2);\n", 500) +
			sample.tail + "\n}\nconst marker = 'then';"
		project := testprogram.New(b, map[string]string{file: source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(b, file), "rel")
		context.Scan.Functions = functioncache.New(nil)
		CheckSwallowedErrors(context, file, nil)
		saved := context.Scan.Functions.Encode()
		for _, mode := range []struct {
			name  string
			index *functioncache.Index
		}{
			{"off", nil},
			{"miss", functioncache.New(nil)},
			{"warm", functioncache.New(saved)},
		} {
			b.Run(sample.name+"/"+mode.name, func(b *testing.B) {
				context.Scan.Functions = mode.index
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if found := CheckSwallowedErrors(context, file, nil); len(found) != 0 {
						b.Fatalf("got %d unexpected findings", len(found))
					}
				}
			})
		}
	}
}

package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const redisRaceCalls = `
	const count = Number(await redis.get(key));
	await redis.SET(key, count + 1);
	await redis.SET(key, 10);
	await redis.SET(key);
`

func backendRaceCalls(t testing.TB, body string) (*rule.Context, []*ast.Node) {
	t.Helper()
	project := testprogram.New(t, map[string]string{
		"node_modules/ioredis/index.d.ts": `export default class Redis {
			get(key: string): Promise<string | null>;
			SET(key: string, value?: number): Promise<void>;
		}`,
		"catalog.ts": `import Redis from "ioredis";
			declare const redis: Redis;
			export async function catalog(key: string, store: Map<string, string>) {
				` + body + `
			}`,
	})
	file := project.File(t, "catalog.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var calls []*ast.Node
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	}
	return context, calls
}

func TestBackendRacePreservesRedisWrites(t *testing.T) {
	context, calls := backendRaceCalls(t, redisRaceCalls)
	var reports []string
	context.Reporter = func(context *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(report.Node))
	}
	for _, call := range calls {
		checkCheckThenUpdateRace(call, context)
	}
	if !slices.Equal(reports, []string{"redis.SET(key, count + 1)"}) {
		t.Fatalf("unexpected race reports %q", reports)
	}
}

func BenchmarkBackendRaceDispatch(b *testing.B) {
	for _, sample := range []struct{ name, body string }{
		{"unrelated", `store.has(key); store.get(key); key.trim().toLowerCase(); key.startsWith("x", 1);`},
		{"mixed", `store.set(key, key.trim()); const value = store.get(key); return value?.toLowerCase();`},
		{"redis", redisRaceCalls},
	} {
		for _, dispatch := range []struct {
			name  string
			check func(*ast.Node, *rule.Context)
		}{
			{"race", checkCheckThenUpdateRace},
			{"backend", CheckBackendMasteryCall},
		} {
			b.Run(sample.name+"/"+dispatch.name, func(b *testing.B) {
				context, calls := backendRaceCalls(b, sample.body)
				context.Reporter = func(*rule.Context, rule.Report) {}
				b.ReportAllocs()
				for b.Loop() {
					for _, call := range calls {
						dispatch.check(call, context)
					}
				}
			})
		}
	}
}

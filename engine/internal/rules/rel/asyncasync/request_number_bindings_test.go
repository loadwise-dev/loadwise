package asyncasync

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRequestNumberBindingIdentity(t *testing.T) {
	checkAsyncReports(t, CheckRequestNumber, `
declare const rows: string[];
function shadowedSink(req: any, res: any) {
  const size = Number(req.query.limit);
  { const size = 1; res.json(rows.slice(0, size)) }
}
function shadowedGuard(req: any, res: any) {
  const size = Number(req.query.limit);
  { const size = 1; if (!Number.isFinite(size)) return }
  res.json(rows.slice(0, size));
}
function nestedGuard(req: any, res: any) {
  const size = Number(req.query.limit);
  function check(size: number) { return Number.isFinite(size) }
  res.json(rows.slice(0, size));
}
function unusedGuard(req: any, res: any) {
  const size = Number(req.query.limit);
  function check() { return Number.isFinite(size) }
  res.json(rows.slice(0, size));
}
function lengthCheck(req: any, res: any) {
  const size = Number(req.query.limit);
  if (rows.slice(0, size).length > 0) res.json(true);
}
function direct(req: any, res: any) {
  const limit = Number(req.query.limit);
  res.json(rows.slice(0, limit));
}
function checked(req: any, res: any) {
  const limit = Number(req.query.limit);
  if (!Number.isInteger(limit)) return;
  res.json(rows.slice(0, limit));
}
function shorthand(req: any, res: any) {
  const limit = Number(req.query.limit);
  return { limit };
}
function checkedInCallback(req: any, res: any) {
  const limit = Number(req.query.limit);
  rows.forEach(() => { if (limit < 1) return; res.json(rows.slice(0, limit)) });
}
function checkedBeforeCallback(req: any, res: any) {
  const limit = Number(req.query.limit);
  if (!(limit as number)) return;
  rows.forEach(() => res.json(rows.slice(0, limit)));
}
`, []string{"shadowedGuard", "nestedGuard", "unusedGuard", "lengthCheck", "direct", "shorthand"})
}

func BenchmarkRequestNumberBindings(b *testing.B) {
	for _, count := range []int{1, 16, 128} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			var source strings.Builder
			source.WriteString("function load(req: any, res: any) { const rows = [] as string[];\n")
			for i := range count {
				fmt.Fprintf(&source, "const size%d = Number(req.query.limit); rows.slice(0, size%d);\n", i, i)
			}
			source.WriteString("res.json(rows) }")
			project := testprogram.New(b, map[string]string{"routes.ts": source.String()})
			file := project.File(b, "routes.ts")
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
				reports := 0
				context.Reporter = func(_ *rule.Context, _ rule.Report) { reports++ }
				for _, node := range tsx.Preorder(file) {
					if ast.IsCallExpression(node) {
						CheckRequestNumber(node, context)
					}
				}
				if reports != count {
					b.Fatalf("got %d reports, want %d", reports, count)
				}
			}
		})
	}
}

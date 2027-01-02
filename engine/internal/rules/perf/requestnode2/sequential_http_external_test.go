package requestnode2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSequentialHTTPExternalList(t *testing.T) {
	const source = `
 export async function read(token: string) {
  const { data: { groups } } = await (await fetch("https://example.org/groups?archived=false", { method:"GET", headers: { "x-api-key": token } })).json();
  const results = [];
  for (const group of groups) {
   const { data: { items } } = await (await fetch(` + "`https://example.org/groups/${group.id}/items`" + `, { method: "GET", headers: { accept: "application/json", "x-api-key": token } })).json();
   results.push(...items);
  }
  return results;
 }`
	cases := []struct {
		file, old, replacement string
		want                   int
	}{
		{"read.ts", "", "", 1},
		{"port.ts", "example.org", "api.example.org:8443", 1},
		{"remote-ip.ts", "example.org", "203.0.113.10", 1},
		{"localhost.ts", "example.org", "LOCALHOST:8443", 0},
		{"subdomain.ts", "example.org", "api.localhost.", 0},
		{"loopback.ts", "example.org", "127.0.0.1", 0},
		{"short.ts", "example.org", "127.1", 0},
		{"hex.ts", "example.org", "0x7f000001", 0},
		{"ipv6.ts", "example.org", "[::1]", 0},
		{"mapped.ts", "example.org", "[::ffff:127.0.0.1]", 0},
		{"implicit.ts", `method: "GET",`, "", 1},
		{"paged.ts", "archived=false", "limit=3", 0},
		{"range.ts", `"x-api-key": token`, `Range: "items=0-1"`, 0},
		{"fragment.ts", "groups/${group.id}", "groups/#${group.id}", 0},
		{"slice.ts", "of groups", "of groups.slice(0,3)", 0},
		{"fixed.ts", "of groups", "of [{id:1}]", 0},
		{"write.ts", `method: "GET"`, `method: "PUT"`, 0},
		{"post.ts", `method:"GET"`, `method:"POST"`, 0},
		{"dynamic.ts", `method: "GET"`, `...options`, 0},
		{"dependent.ts", "group.id", "results.length", 0},
		{"cursor.ts", `accept: "application/json"`, `cursor: results.at(-1).cursor`, 0},
		{"mutating.ts", "results.push", "group.done = true; results.push", 0},
		{"pause.ts", "results.push", "await delay(500); results.push", 0},
		{"computed.ts", "items } } = await", "items = reset() } } = await", 0},
		{"other.ts", "results.push(...items)", "results.push(group)", 0},
		{"shadow.ts", "token: string", "token: string, fetch: any", 0},
		{"local.ts", "https://example.org/groups?", "/groups?", 0},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		// Host cases must change both URLs so the same-origin check still passes.
		if sample.old == "example.org" {
			files[sample.file] = strings.ReplaceAll(source, sample.old, sample.replacement)
		} else {
			files[sample.file] = strings.Replace(source, sample.old, sample.replacement, 1)
		}
		if sample.old != "" && files[sample.file] == source {
			t.Fatalf("unused substitution for %s", sample.file)
		}
	}
	project := testprogram.New(t, files)
	for _, sample := range cases {
		file := project.File(t, sample.file)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		confirmed := 0
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == "sequential-http-in-loop" && report.ContextualReason == "" && report.Details != nil &&
				report.Details.String("confidence") == "confirmed" && report.Details.String("confidenceReason") == evidence.ExternalListReads {
				confirmed++
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				checkSequentialHttp(node, context)
			}
		}
		if confirmed != sample.want {
			t.Errorf("%s: confirmed %d, want %d", sample.file, confirmed, sample.want)
		}
	}
}

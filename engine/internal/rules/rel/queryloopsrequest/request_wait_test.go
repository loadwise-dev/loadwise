package queryloopsrequest

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestHoldsUserRequest(t *testing.T) {
	const route = "export async function GET() { return fetch('https://example.com'); }\n"
	project := testprogram.New(t, map[string]string{
		"package.json":                        `{"name":"app","private":true,"dependencies":{"next":"15.0.0"}}`,
		"app/api/orders/route.ts":             route,
		"app/api/icon/route.ts":               route + "export const dynamic = 'force-static';\n",
		"app/api/text/route.ts":               route + "export const prerender = true;\n",
		"packages/bank-mock/app/api/route.ts": route,
		"src/load.ts":                         "export const load = () => fetch('https://example.com');\n",
	})
	project.Engine.FS = scannedFiles{project.FS, project.Engine.Scan}
	for name, want := range map[string]bool{
		"app/api/orders/route.ts": true, "app/api/icon/route.ts": false, "app/api/text/route.ts": false,
		"packages/bank-mock/app/api/route.ts": false, "src/load.ts": false,
	} {
		file := project.File(t, name)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		fetch := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && tsx.Text(file, node.Expression()) == "fetch"
		})
		if got := holdsUserRequest(fetch, model.HttpLibraryFetch, context); got != want {
			t.Errorf("%s holds a user request = %t, want %t", name, got, want)
		}
	}
}

// heldCalls lists the path of every reported call that carries the evidence that a visitor waits for it.
func heldCalls(t *testing.T, source string, extra map[string]string) []string {
	t.Helper()
	files := map[string]string{"package.json": `{"name":"app","private":true}`, "src/routes.ts": source}
	maps.Copy(files, extra)
	project := testprogram.New(t, files)
	project.Engine.FS = scannedFiles{project.FS, project.Engine.Scan}
	file := project.File(t, "src/routes.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var held []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details != nil {
			held = append(held, strings.TrimPrefix(firstUrlText(report.Node), "https://example.com/"))
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			HttpTimeoutsCheck(node, context)
		}
	}
	return held
}

func TestVisitorWaitsForCall(t *testing.T) {
	got := heldCalls(t, `declare const app: any, after: any, withTimeout: any, platform: any, log: any, limit: any, upload: any, ids: string[];
app.get("/", async (req: any, res: any) => { const answer = await fetch("https://example.com/awaited"); res.json(answer) });
app.get("/", async (req: any, res: any) => { const pending = fetch("https://example.com/variable"); await pending; res.end() });
app.get("/", (req: any, res: any) => { fetch("https://example.com/chained").then((answer) => res.send(answer)) });
app.get("/", async (req: any, res: any) => { await Promise.all(ids.map(async () => { await fetch("https://example.com/mapped") })); res.end() });
app.get("/", (req: any, res: any) => { upload(req, res, async () => { await fetch("https://example.com/callback"); res.end() }) });
app.get("/", (req: any, res: any) => { fetch("https://example.com/forgotten").catch(log); res.end() });
app.get("/", (req: any, res: any) => { after(() => fetch("https://example.com/after")); res.end() });
app.get("/", (req: any, res: any) => { platform.waitUntil(fetch("https://example.com/background")); res.end() });
app.get("/", (req: any, res: any) => { setInterval(async () => { await fetch("https://example.com/timer") }, 5); res.end() });
app.get("/", async (req: any, res: any) => { await withTimeout(fetch("https://example.com/limited"), 5); res.end() });
app.get("/", async (req: any, res: any) => { await Promise.race([fetch("https://example.com/raced"), limit()]); res.end() });
app.get("/", async (req: any, res: any) => { res.status(202).end(); await fetch("https://example.com/answered") });
app.get("/", async (req: any, res: any) => { const upstream = await fetch("https://example.com/stream"); (upstream.body as any).pipe(res) });
`, nil)
	if want := []string{"awaited", "variable", "chained", "mapped", "callback"}; !slices.Equal(got, want) {
		t.Errorf("held calls = %q, want %q", got, want)
	}
}

func TestProjectWideLimitIsNoProof(t *testing.T) {
	const source = `import "./setup"; import axios from "axios"; declare const app: any;
app.get("/", async (req: any, res: any) => { await axios.get("https://example.com/axios"); await fetch("https://example.com/fetch"); res.end() });
`
	axios := map[string]string{
		"node_modules/axios/package.json": `{"name":"axios","types":"index.d.ts"}`,
		"node_modules/axios/index.d.ts":   "declare const axios: any; export default axios;",
	}
	for setup, want := range map[string][]string{
		"export {};": {"axios", "fetch"},
		"import axios from 'axios'; axios.defaults.timeout = 5000;":                      {"fetch"},
		"declare const setGlobalDispatcher: any, agent: any; setGlobalDispatcher(agent)": {"axios"},
	} {
		files := maps.Clone(axios)
		files["src/setup.ts"] = setup
		if got := heldCalls(t, source, files); !slices.Equal(got, want) {
			t.Errorf("held calls beside %q = %q, want %q", setup, got, want)
		}
	}
}

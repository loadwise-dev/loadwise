package queryloopsrequest

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestAwaitedRemoteRequestEvidence(t *testing.T) {
	source := `declare const app: any, host: string, item: string;
app.get("/", async (req: any, res: any) => {
  const fixed = "https://api.example.org/fixed";
  await fetch(fixed);
  await fetch("https://api.example.org/remote", {method: "HEAD"});
  await fetch("http://localhost:8000/local");
  await fetch("http://service.local/status");
  await fetch("https://api.example.org/cancelled", {signal: AbortSignal.timeout(100)});
  await fetch("https://api.example.org/options", {...{}});
  fetch("https://api.example.org/background");
  await fetch(` + "`https://api.example.org/${item}`" + `);
  await fetch(` + "`https://api.example.org${host}`" + `);
  res.end();
  await fetch("https://api.example.org/after");
});`
	if got, want := confirmedURLs(t, source), []string{"", "https://api.example.org/remote", "https://api.example.org/"}; !slices.Equal(got, want) {
		t.Errorf("awaited remote requests = %q, want %q", got, want)
	}
}

func TestAwaitedRemoteRequestEvidenceRequiresServer(t *testing.T) {
	const source = `export async function load() { return await fetch("https://api.example.org/data") }`
	for _, prefix := range []string{"", "'use client';", "import 'node:fs'; setGlobalDispatcher(dispatcher);"} {
		if got := confirmedURLs(t, prefix+source); len(got) != 0 {
			t.Errorf("unexpected confirmation with %q: %q", prefix, got)
		}
	}
	if got := confirmedURLs(t, "import 'node:fs';"+source); !slices.Equal(got, []string{"https://api.example.org/data"}) {
		t.Errorf("missing server confirmation, got %q", got)
	}
}

func TestDeadlineProofOnlyMatchesVisibleRequests(t *testing.T) {
	source := `import "server-only";
declare const user: string;
const api = "https://api.example.org";
let mutable = "https://api.example.org";
export async function load() {
  await fetch("https://api.example.org/direct");
  await fetch(api as string);
  await fetch("/local");
  await fetch(new URL("https://api.example.org/other"));
  await (fetch(` + "`${api}/items/${user}`" + `) as Promise<Response>);
  await fetch(` + "`${api}${user}/items`" + `);
  await fetch(` + "`${mutable}/items`" + `);
  fetch("https://api.example.org/background");
  await fetch("https://api.example.org/limited", {signal: AbortSignal.timeout(10)});
}`
	for _, proofOnly := range []bool{false, true} {
		if got := confirmedURLsForMode(t, source, proofOnly); !slices.Equal(got, []string{"https://api.example.org/direct", "", ""}) {
			t.Errorf("proofOnly=%v: expected only the fixed hosts, got %q", proofOnly, got)
		}
	}
}

func TestDeadlineProofRejectsUnrelatedCallsBeforeResolvingImports(t *testing.T) {
	const source = `async function work() {
		await read();
		await write({ key: "value" });
		await query("SELECT 1");
		await axios.get("/local");
		await fetch("https://api.example.org/data", { ...options });
	}`
	project := testprogram.New(t, map[string]string{"src/work.ts": source})
	file := project.File(t, "src/work.ts")
	// A syntax-only rejection needs neither a checker nor a program.
	context := &rule.Context{Scan: &rule.Scan{ProofOnlyRules: map[string]bool{httpTimeoutsRule: true}}}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			HttpTimeoutsCheck(node, context)
		}
	}
}

func confirmedURLs(t *testing.T, source string) []string {
	t.Helper()
	return confirmedURLsForMode(t, source, false)
}

func confirmedURLsForMode(t *testing.T, source string, proofOnly bool) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"package.json": `{"name":"app","private":true}`, "src/routes.ts": source})
	project.Engine.Scan.ProofOnlyRules = map[string]bool{httpTimeoutsRule: proofOnly}
	project.Engine.FS = scannedFiles{project.FS, project.Engine.Scan}
	file := project.File(t, "src/routes.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var confirmed []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details != nil && report.Details.String("confidenceReason") == evidence.NoDeadline {
			confirmed = append(confirmed, firstUrlText(report.Node))
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			HttpTimeoutsCheck(node, context)
		}
	}
	return confirmed
}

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

func TestStandaloneLimitsUseCurrentSource(t *testing.T) {
	for _, program := range []*rule.Program{nil, {}} {
		context := &rule.Context{Program: program, Text: "axios.defaults.timeout = 5000"}
		if !projectSetsLimit(model.HttpLibraryAxios, context) || projectSetsLimit(model.HttpLibraryFetch, context) {
			t.Error("expected a local Axios limit only")
		}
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

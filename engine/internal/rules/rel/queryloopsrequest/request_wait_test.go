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
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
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
	const source = `export async function load() { return (await fetch("https://api.example.org/data")).json() }`
	for _, prefix := range []string{"", "'use client';", "import 'node:fs'; setGlobalDispatcher(dispatcher);"} {
		if got := confirmedURLs(t, prefix+source); len(got) != 0 {
			t.Errorf("unexpected confirmation with %q: %q", prefix, got)
		}
	}
	if got := confirmedURLs(t, "import 'node:fs';"+source); !slices.Equal(got, []string{"https://api.example.org/data"}) {
		t.Errorf("missing server confirmation, got %q", got)
	}
}

func TestWorkerFetchEntrypointShowsServerCode(t *testing.T) {
	const entry = `export default {
  async fetch(request: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
    return discover(env.issuer);
  }
};`
	const helper = `
async function discover(issuer: string) {
  const response = await fetch(` + "`${issuer}/metadata`" + `);
  await fetch("https://api.example.org/timed", { signal: AbortSignal.timeout(1000) });
  return Response.json(await response.json());
}`
	worker := func(options *core.CompilerOptions) { options.Types = []string{"@cloudflare/workers-types"} }
	const manifest = `{
		// The package lives below a root tsconfig without Worker types.
		"name": "metadata",
		"compatibility_date": "2025-04-01",
		"main": "./src/routes.ts",
	}`
	for _, proofOnly := range []bool{false, true} {
		if got := confirmedURLsWithFiles(t, entry+helper, proofOnly, nil, worker); !slices.Equal(got, []string{""}) {
			t.Errorf("proofOnly=%v: missing worker request, got %q", proofOnly, got)
		}
		if got := confirmedURLsForMode(t, entry+helper, proofOnly); len(got) != 0 {
			t.Errorf("confirmed a lookalike without worker types: %q", got)
		}
		wrangler := map[string]string{"wrangler.jsonc": manifest}
		if got := confirmedURLsWithFiles(t, entry+helper, proofOnly, wrangler); !slices.Equal(got, []string{""}) {
			t.Errorf("proofOnly=%v: missing Wrangler entry request, got %q", proofOnly, got)
		}
		for _, files := range []map[string]string{
			{"wrangler.jsonc": strings.Replace(manifest, "routes.ts", "worker.ts", 1)},
			{"wrangler.jsonc": strings.Replace(manifest, "./src", "other/../src", 1)},
			{"wrangler.jsonc": strings.TrimSuffix(manifest, "}")},
			{"wrangler.jsonc": manifest, "wrangler.toml": "main = 'other.ts'"},
			{"wrangler.jsonc": manifest, "src/package.json": `{"name":"nested"}`},
		} {
			if got := confirmedURLsWithFiles(t, entry+helper, proofOnly, files); len(got) != 0 {
				t.Errorf("proofOnly=%v: confirmed unrelated Wrangler config %v", proofOnly, files)
			}
		}
		for _, prefix := range []string{
			"", "'use client';" + entry, "setGlobalDispatcher(agent);" + entry,
			"interface Request {}\n" + entry,
			strings.Replace(entry, "fetch(", "scheduled(", 1),
			strings.Replace(entry, "};", "...customHandlers };", 1),
			strings.Replace(entry, "export default", "const other =", 1),
		} {
			if got := confirmedURLsWithFiles(t, prefix+helper, proofOnly, nil, worker); len(got) != 0 {
				t.Errorf("proofOnly=%v: unexpected confirmation %q for %q", proofOnly, got, prefix)
			}
			if got := confirmedURLsWithFiles(t, prefix+helper, proofOnly, wrangler); len(got) != 0 {
				t.Errorf("proofOnly=%v: unexpected Wrangler confirmation %q for %q", proofOnly, got, prefix)
			}
		}
	}
}

func TestDeadlineProofRecognizesTopLevelCoreRequires(t *testing.T) {
	const source = `
async function exchange({ url, authorization }) {
  const response = await fetch(url, { method: "POST", headers: { Authorization: authorization } });
  return response.text();
}
async function bounded() {
  await fetch("https://example.com/timed", {signal: AbortSignal.timeout(500)});
  await fetch("https://example.com/upload", {method: "POST", body: stream, duplex: "half"});
}
async function passthrough() { return fetch("https://example.com/raw"); }`
	const core = `const crypto = require("node:crypto");`
	for _, prefix := range []string{core, `const { readFile } = require("fs/promises");`, `require("node:tls");`} {
		for _, proofOnly := range []bool{false, true} {
			if got := confirmedURLsForMode(t, prefix+source, proofOnly); !slices.Equal(got, []string{""}) {
				t.Errorf("prefix %q, proofOnly=%v: expected only the configured URL, got %q", prefix, proofOnly, got)
			}
		}
	}
	for _, prefix := range []string{
		`const require = (name) => ({}); ` + core,
		`const crypto = require("./node:crypto");`,
		`const fs = require("./fs");`,
		`const fs = require("@types/fs");`,
		`const crypto = require("crypto");`,
		`function optional() { require("node:fs"); }`,
		`"use client"; ` + core,
		core + `globalThis.fetch = wrappedFetch;`,
	} {
		if got := confirmedURLs(t, prefix+source); len(got) != 0 {
			t.Errorf("unexpected confirmation with %q: %q", prefix, got)
		}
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

func TestDeadlineProofFollowsAwaitedPromises(t *testing.T) {
	source := `import "server-only";
export async function load() {
  await fetch("https://api.example.org/chain").then(res => res.json()).catch(report);
  await Promise.all([fetch("https://api.example.org/batch"), fetch("https://api.example.org/limited", {signal: AbortSignal.timeout(10)})]);
  await Promise.allSettled([fetch("https://api.example.org/settled").finally(cleanup)]);
  await Promise.race([fetch("https://api.example.org/raced"), limit()]);
  fetch("https://api.example.org/background").then(report);
  await Promise.all([], [fetch("https://api.example.org/ignored")]);
}
async function shadow(Promise: any) {
  await Promise.all([fetch("https://api.example.org/shadowed")]);
}`
	want := []string{"https://api.example.org/chain", "https://api.example.org/batch", "https://api.example.org/settled"}
	for _, proofOnly := range []bool{false, true} {
		if got := confirmedURLsForMode(t, source, proofOnly); !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: got %q, want %q", proofOnly, got, want)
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
	return confirmedURLsWithFiles(t, source, proofOnly, nil)
}

func confirmedURLsWithFiles(t *testing.T, source string, proofOnly bool, extra map[string]string, adjust ...func(*core.CompilerOptions)) []string {
	t.Helper()
	files := map[string]string{"package.json": `{"name":"app","private":true}`, "src/routes.ts": source}
	maps.Copy(files, extra)
	project := testprogram.New(t, files, adjust...)
	project.Engine.Scan.ProofOnlyRules = map[string]bool{httpTimeoutsRule: proofOnly}
	project.Engine.FS = scannedFiles{project.FS, project.Engine.Scan}
	file := project.File(t, "src/routes.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var confirmed []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details != nil && report.Details.String("confidenceReason") == evidence.NoDeadline {
			address := firstUrlText(report.Node)
			if url := axiosLiteralURL(tsx.Arguments(report.Node)[0]); url != nil {
				address = url.Text()
			}
			confirmed = append(confirmed, address)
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
		"src/clients.ts":                  "export { default as axios } from 'axios';",
		"node_modules/axios/package.json": `{"name":"axios","types":"index.d.ts"}`,
		"node_modules/axios/index.d.ts":   "declare const axios: any; export default axios;",
	}
	for setup, want := range map[string][]string{
		"import * as clients from './clients'; clients.axios.defaults.timeout = 5000;":   {"fetch"},
		"const help = 'axios.defaults.timeout = 5000';":                                  {"axios", "fetch"},
		"/* setGlobalDispatcher(agent) */":                                               {"axios", "fetch"},
		"export {};":                                                                     {"axios", "fetch"},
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

func TestDeadlineProofCoversConfiguredAddressesInServerCode(t *testing.T) {
	source := `import { readFile } from "node:fs";
declare const config: { baseUrl: string }, webhook: { url: string }, path: string, region: string;
export async function load(apiHost: string) {
  await fetch(` + "`${config.baseUrl}/token`" + `);
  await fetch(webhook.url);
  await fetch(new URL(` + "`${apiHost}/fonts`" + `));
  await fetch(` + "`https://accounts.example.${region}/info`" + `);
  await fetch(` + "`${path}/local`" + `);
  return fetch("https://api.example.org/returned").then((answer) => answer.json());
}`
	want := []string{"", "", "", "https://accounts.example.", "https://api.example.org/returned"}
	for _, proofOnly := range []bool{false, true} {
		if got := confirmedURLsForMode(t, source, proofOnly); !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: got %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDeadlineProofReadsPrivateVariablesAsServerCode(t *testing.T) {
	const call = `export async function load() { await fetch("https://api.example.org/v", {headers: {key: process.env.%s}}) }`
	for name, want := range map[string]int{"API_KEY": 1, "NEXT_PUBLIC_KEY": 0} {
		if got := confirmedURLs(t, strings.Replace(call, "%s", name, 1)); len(got) != want {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestDeadlineProofRequiresRuntimeUseOfServerOnlyImport(t *testing.T) {
	const source = `import { key as credential } from "./settings";
import type { Settings } from "./settings";
export async function load() {
  await fetch("https://api.example.org/server", {headers: {"api-key": credential}});
  await fetch("https://api.example.org/unused");
  await fetch("https://api.example.org/type", {} as Settings);
  await fetch("https://api.example.org/limited", {headers: {"api-key": credential}, signal: AbortSignal.timeout(100)});
}
export async function other(credential: string) {
  await fetch("https://api.example.org/shadow", {headers: {"api-key": credential}});
}`
	const settings = `export const key = "example"; export type Settings = RequestInit;`
	for _, proofOnly := range []bool{false, true} {
		for _, marker := range []string{"", "import 'server-only';"} {
			files := map[string]string{"src/settings.ts": marker + settings}
			got := confirmedURLsWithFiles(t, source, proofOnly, files)
			var want []string
			if marker != "" {
				want = []string{"https://api.example.org/server"}
			}
			if !slices.Equal(got, want) {
				t.Errorf("proofOnly=%v marker=%q: got %q, want %q", proofOnly, marker, got, want)
			}
		}
	}
}

func TestDeadlineProofDistinguishesServerSettingsFromServerActions(t *testing.T) {
	const source = `import { key } from "./settings";
import { getKey } from "./actions";
import { getInlineKey } from "./inline";
export async function load() {
  await fetch("https://api.example.org/settings", {headers: {key}});
  await fetch("https://api.example.org/action", {headers: {key: await getKey()}});
  await fetch("https://api.example.org/inline", {headers: {key: await getInlineKey()}});
}`
	files := map[string]string{
		"src/settings.ts": `import "server-only"; export const key = process.env.API_KEY;`,
		"src/actions.ts":  `"use strict"; "use server"; import "server-only"; export async function getKey() { return "example" }`,
		"src/inline.ts":   `import "server-only"; export const getInlineKey = async () => { "use server"; return "example" };`,
	}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedURLsWithFiles(t, source, proofOnly, files)
		if want := []string{"https://api.example.org/settings"}; !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: got %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDeadlineProofLeavesStreamedResponses(t *testing.T) {
	source := `import "server-only";
declare const agent: any;
export async function one() { const { body } = await fetch("https://files.example.com/1"); return new Response(body) }
export async function two() { return new Response((await fetch("https://files.example.com/2")).body) }
export async function three() {
  const stream = await fetch("https://files.example.com/3").then((answer) => answer.body);
  return new Response(stream);
}
export async function four() { const [answer] = await Promise.all([fetch("https://files.example.com/4")]); return new Response(answer.body) }
export async function five() { const all = await Promise.all([fetch("https://files.example.com/5")]); return new Response(all[0].body) }
export async function six() {
  const answer = await fetch("https://files.example.com/6").then((result) => { check(result); return result });
  return new Response(answer.body);
}
export async function seven() { let answer; answer = await fetch("https://files.example.com/7"); return new Response(answer.body) }
export async function eight() { return fetch("https://api.example.org/dispatched", {dispatcher: agent} as any) }
export async function nine() { return await fetch("https://api.example.org/spread", {...{dispatcher: agent}}) }
export async function read() {
  const answer = await fetch("https://api.example.org/read");
  const [other] = await Promise.all([fetch("https://api.example.org/listed")]);
  await fetch("https://api.example.org/chained").then((result) => result.json());
  return [await answer.json(), await other.json()];
}`
	want := []string{"https://api.example.org/read", "https://api.example.org/listed", "https://api.example.org/chained"}
	for _, proofOnly := range []bool{false, true} {
		if got := confirmedURLsForMode(t, source, proofOnly); !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: got %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDeadlineProofLeavesResponsesReturnedToACaller(t *testing.T) {
	source := `import "server-only";
import axios from "axios";
export async function opened() { return fetch("https://files.example.com/opened") }
export async function awaited() { return await fetch("https://files.example.com/awaited") }
export const arrow = async () => await fetch("https://files.example.com/arrow");
export async function stored() { const answer = await fetch("https://files.example.com/stored"); check(answer); return answer }
export async function chained() { return fetch("https://files.example.com/chained").then((answer) => { check(answer); return answer }) }
export async function parsed() { return (await fetch("https://api.example.org/parsed")).json() }
export async function text() { const answer = await fetch("https://api.example.org/text"); return answer.text() }
export async function buffered() { return axios.get("https://api.example.org/buffered") }
export async function caller() { return new Response((await opened()).body) }`
	want := []string{"https://api.example.org/parsed", "https://api.example.org/text", "https://api.example.org/buffered"}
	for _, proofOnly := range []bool{false, true} {
		if got := confirmedURLsForMode(t, source, proofOnly); !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: got %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDeadlineProofForPlainAxiosConfigURLs(t *testing.T) {
	const source = `import "server-only";
import axios from "axios";
declare const options: any, host: string;
export async function load() {
  await axios({url: "https://api.example.org/one", method: "GET"});
  await axios.request({url: "https://localhost.example.org/two", headers: {}});
  await axios({url: "http://localhost:8080/test"});
  await axios({url: "/relative"});
  await axios({url: host});
  await axios({url: "https://api.example.org/first", url: "https://api.example.org/second"});
  await axios({url: "https://api.example.org/spread", ...options});
  await axios({url: "https://api.example.org/limited", timeout: 500});
  await axios({url: "https://api.example.org/cancelled", signal: options.signal});
  await axios({url: "https://api.example.org/adapter", adapter: options.adapter});
  await axios({url: "https://api.example.org/stream", responseType: "stream"});
  axios({url: "https://api.example.org/background"});
}`
	for _, proofOnly := range []bool{false, true} {
		want := []string{"https://api.example.org/one", "https://localhost.example.org/two"}
		if got := confirmedURLsForMode(t, source, proofOnly); !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: got %q, want %q", proofOnly, got, want)
		}
	}
}

func TestDeadlineProofLeavesAxiosRequestsWithTheirOwnLimit(t *testing.T) {
	source := `import "server-only";
import axios from "axios";
import instance from "./client";
declare const agent: any, token: any;
export async function load() {
  await axios.get("https://api.example.org/agent", {httpsAgent: agent});
  await axios.get("https://api.example.org/plainAgent", {httpAgent: agent});
  await axios.get("https://api.example.org/token", {cancelToken: token});
  await axios.post("https://api.example.org/signal", {}, {signal: token});
  const options = {httpsAgent: agent};
  await axios.get("https://api.example.org/const", options);
  await instance.get("https://api.example.org/instance");
  await fetch("https://api.example.org/upload", {method: "POST", body: agent, duplex: "half"} as any);
  await axios.get("https://api.example.org/plain", {headers: {}});
}`
	client := `import base from "axios"; const instance = base.create({timeout: 5000}); export default instance;`
	for _, proofOnly := range []bool{false, true} {
		got := confirmedURLsWithFiles(t, source, proofOnly, map[string]string{"src/client.ts": client})
		if want := []string{"https://api.example.org/plain"}; !slices.Equal(got, want) {
			t.Errorf("proofOnly=%v: got %q, want %q", proofOnly, got, want)
		}
	}
}

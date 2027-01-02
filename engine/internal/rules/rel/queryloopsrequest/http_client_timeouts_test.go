package queryloopsrequest

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type clientTestFS struct {
	vfs.FS
	program *rule.Program
}

func (files clientTestFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }
func (files clientTestFS) LoadwiseProgram() *rule.Program { return files.program }

func TestClientTimeoutsWithLocalInstances(t *testing.T) {
	const source = `
import axios from 'axios';
import {ofetch as read} from 'ofetch';
declare const options: any, signal: any, addTimeout: Function;
const api = axios.create({ baseURL: 'https://example.test' });
api.get('/one');
api.post('/two', {});
const plain = axios.create();
plain.get('/unbounded');
const bounded = axios.create({ timeout: 500 });
bounded.get('/three');
const disabled = axios.create({ timeout: 0 });
disabled.get('/without-limit');
const perRequest = axios.create({ timeout: 0, baseURL: '/catalog' });
perRequest.get('/items', { timeout: 500 });
const withSignal = axios.create({ timeout: 0, signal });
withSignal.get('/orders');
const omitted = axios.create(undefined);
omitted.get('/no-options', undefined);
const aborted = axios.create({ signal });
aborted.get('/four');
const dynamic = axios.create({ ...options });
dynamic.get('/five');
const spread = axios.create({ ...{ baseURL: 'https://example.test' } });
spread.get('/spread');
const unknown = axios.create({});
unknown.get('/dynamic', options);
const intercepted = axios.create({});
intercepted.interceptors.request.use(addTimeout);
intercepted.get('/configured');
const inherited = axios.create({});
inherited.defaults.timeout = 500;
inherited.get('/six');
const explicit = axios.create({});
explicit.get('/seven', {signal});
explicit.post('/eight', {}, {timeout: 500});
const unused = axios.create({});
export const shared = axios.create({});
shared.get('/nine');
const local = { create: (opts: {}) => ({get(url: string) {}}) };
const other = local.create({});
other.get('/ten');
class Service {
  private api = axios.create({ baseURL: '/private' });
  private bounded = axios.create({ baseURL: '/bounded' });
  private escaped = axios.create({ baseURL: '/escaped' });
  private unused = axios.create({ baseURL: '/outer' });
  load() {
    class Nested {
      unused = local.create({});
      load() { this.unused.get('/local'); }
    }
    this.api.get('/orders');
    this.bounded.get('/orders', { timeout: 500 });
    this.escaped.get('/orders');
    return this.escaped;
  }
}
read('https://example.test');
read('https://example.test', {timeout: 500});
read('https://example.test', {signal});
read('https://example.test', options);
read('https://example.test/optional', undefined);
fetch('https://example.test/rates', void 0);
axios.get('https://example.test/stock', undefined);
function shadowed(undefined: object) {
  read('https://example.test/optional', undefined);
  fetch('https://example.test/rates', undefined);
  axios.get('https://example.test/stock', undefined);
}
function ofetch(url: string) {}
ofetch('https://example.test');
axios.defaults.timeout = 500;
const inheritedGlobal = axios.create({});
inheritedGlobal.get('/eleven');`
	project := testprogram.New(t, map[string]string{
		"orders.ts": source,
		"node_modules/axios/index.d.ts": `
			export interface AxiosInstance {
				get(url: string, opts?: object): Promise<void>;
				post(url: string, body: object, opts?: object): Promise<void>;
				defaults: { timeout: number };
				interceptors: { request: { use(handler: Function): void } };
			}
			export interface AxiosStatic extends AxiosInstance { create(options?: object): AxiosInstance; }
			declare const axios: AxiosStatic; export default axios;`,
		"node_modules/ofetch/index.d.ts": "export declare function ofetch(url: string, options?: object): Promise<void>",
	})
	file := project.File(t, "orders.ts")
	project.Engine.FS = clientTestFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		got = append(got, testprogram.Text(file, report.Node))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			HttpTimeoutsCheck(node, context)
			Check(node, context)
		}
	}
	want := []string{
		"axios.create({ baseURL: 'https://example.test' })", "axios.create()",
		"axios.create({ timeout: 0 })", "axios.create(undefined)",
		"axios.create({ baseURL: '/private' })",
		"read('https://example.test')", "read('https://example.test/optional', undefined)",
		"fetch('https://example.test/rates', void 0)", "axios.get('https://example.test/stock', undefined)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTimeoutTestSupportPaths(t *testing.T) {
	const source = `export async function read() { await fetch("https://example.test/remote") }`
	files := map[string]string{
		"package.json":                       `{"private":true,"workspaces":["packages/*"]}`,
		"packages/test-helpers/package.json": `{"name":"@suite/test-helpers","private":true}`,
	}
	cases := map[string]bool{
		"packages/test-helpers/src/mail.ts": false,
		"tools/network.bench.ts":            false,
		"tools/network.bench.js":            false,
		"src/test-helpers-app/service.ts":   true,
		"tools/network.bench.service.ts":    true,
		"src/benchmark.ts":                  true,
		"src/latest-helpers/mail.ts":        true,
		"packages/service/src/mail.ts":      true,
	}
	for file := range cases {
		files[file] = source
	}
	project := testprogram.New(t, files)
	project.Engine.FS = clientTestFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	for name, want := range cases {
		file := project.File(t, name)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		reported := false
		context.Reporter = func(*rule.Context, rule.Report) { reported = true }
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				HttpTimeoutsCheck(node, context)
			}
		}
		if reported != want {
			t.Errorf("%s: reported %t, want %t", name, reported, want)
		}
	}
}

func TestGlobalFetchTimeouts(t *testing.T) {
	project := testprogram.New(t, map[string]string{"orders.ts": `export {};
globalThis.fetch("https://example.test/one");
globalThis["fetch"]("https://example.test/two");
globalThis["fetch"]("https://example.test/limited", { signal: AbortSignal.timeout(1000) });
globalThis.fetch("/relative");
function shadowed(globalThis: any) { globalThis["fetch"]("https://example.test/local") }
function method(client: any) { client.fetch("https://example.test/client") }
function dynamic(key: any) { globalThis[key]("https://example.test/dynamic") }
function unrelated(fetch: any) { fetch("https://example.test/shadowed") }
function localFetch(fetch: any) { globalThis.fetch("https://example.test/three") }
function browserCallbacks() {
  Array.prototype.forEach.call(document.querySelectorAll("button"), function (element) {
    function submit() { return fetch("https://example.test/session").then(() => fetch("https://example.test/update")) }
    element.addEventListener("click", submit)
  })
  document.querySelectorAll("form").forEach(() => fetch("https://example.test/form"))
  window["addEventListener"]("load", () => fetch("https://example.test/load"))
  fetch("https://example.test/sibling")
}
function localBindings(document: any, window: any) {
  document.querySelectorAll("row").forEach(() => fetch("https://example.test/local-query"))
  window.addEventListener("change", () => fetch("https://example.test/local-event"))
}
function list(rows: any[]) { Array.prototype.forEach.call(rows, () => fetch("https://example.test/rows")) }
`})
	file := project.File(t, "orders.ts")
	project.Engine.FS = clientTestFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var reported []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reported = append(reported, testprogram.Text(file, report.Node))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			HttpTimeoutsCheck(node, context)
		}
	}
	want := []string{
		`globalThis.fetch("https://example.test/one")`,
		`globalThis["fetch"]("https://example.test/two")`,
		`globalThis.fetch("https://example.test/three")`,
		`fetch("https://example.test/sibling")`,
		`fetch("https://example.test/local-query")`,
		`fetch("https://example.test/local-event")`,
		`fetch("https://example.test/rows")`,
	}
	if !slices.Equal(reported, want) {
		t.Errorf("reported calls = %q, want %q", reported, want)
	}
}

func parseClientSource(source string) *ast.SourceFile {
	const name = "/client.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
}

func TestClientNodeHttpOptionalConfig(t *testing.T) {
	const source = `
		http.request("https://example.test", undefined);
		http.request("https://example.test", void 0, callback);
		http.request("https://example.test", {signal});
		http.request({url: "https://example.test", signal}, undefined);
		function run(undefined: object) {
			http.request("https://example.test", undefined);
		}
	`
	project := testprogram.New(t, map[string]string{"request.ts": source})
	target := &model.HttpCallDescription{LimitKeys: []string{"signal"}}
	var unbounded []bool
	for _, node := range tsx.Preorder(project.File(t, "request.ts")) {
		if ast.IsCallExpression(node) {
			unbounded = append(unbounded, nodeHttpLacksLimit(node, target, project.Checker))
		}
	}
	if !slices.Equal(unbounded, []bool{true, true, false, false, false}) {
		t.Fatalf("unexpected Node HTTP timeout classifications %v", unbounded)
	}
}

func TestClientDispatcherSyntax(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"// setGlobalDispatcher(agent)", false},
		{"log('setGlobalDispatcher(agent)')", false},
		{"undici.setGlobalDispatcher\u00a0(agent)", true},
		{"undici['setGlobalDispatcher'](agent)", false},
		{"setGlobalDispatcher(agent)", true},
		{"setGlobalDispatcher /* setup */ (agent)", true},
	} {
		if got := callsGlobalDispatcher(parseClientSource(test.source)); got != test.want {
			t.Errorf("%s: got %v", test.source, got)
		}
	}
}

func TestClientTimeoutAborts(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"req.on('timeout', () => log('timeout'))", false},
		{"req.once('timeout', function () { req.abort() })", true},
		{"req.setTimeout(ms, () => req.destroy())", true},
		{"req.setTimeout(ms)", false},
		{"req.on('timeout', handler)", true},
		{"req.on('error', handler)", false},
	} {
		if got := isTimeoutCall(parseClientSource(test.source).Statements.Nodes[0].Expression()); got != test.want {
			t.Errorf("%s: got %v", test.source, got)
		}
	}
}

func TestClientChainOrder(t *testing.T) {
	file := parseClientSource("((agent.get(url)).set(k, v).timeout(ms)).then(done);")
	outer := file.Statements.Nodes[0].Expression()
	var root *ast.Node
	tsx.ForEachDescendant(outer, func(node *ast.Node) {
		if ast.IsCallExpression(node) && ChainedName(node) == "get" {
			root = node
		}
	})
	if root == nil {
		t.Fatal("missing get()")
	}
	chain := ChainedCalls(root)
	var names []string
	for _, member := range chain.Calls {
		names = append(names, ChainedName(member))
	}
	if chain.Outer != outer || !slices.Equal(names, []string{"set", "timeout", "then"}) {
		t.Fatalf("wrong chain order or outer node: %v", names)
	}
}

func TestClientSuperagentConsumption(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"agent.get(url).set(k, v)", false},
		{"await agent.get(url).set(k, v)", true},
		{"agent.get(url).end(done)", true},
		{"agent.get(url).then(done).timeout(ms)", false},
	} {
		file := parseClientSource("async function run() { " + test.source + " }")
		var request *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) && ChainedName(node) == "get" {
				request = node
			}
		})
		if request == nil || superagentLacksLimit(request) != test.want {
			t.Errorf("wrong consumption result for %s", test.source)
		}
	}
}

func TestDescribeClientCall(t *testing.T) {
	for _, test := range []struct {
		source, module, exported string
		library                  model.HttpLibrary
		index                    int
		keys                     []string
	}{
		{"got(({url}))", "got", "got", "got", 0, []string{"timeout", "signal"}},
		{"got.get({url})", "got", "default", "got", 1, []string{"timeout", "signal"}},
		{"client['request'](url)", "undici", "*", "undici", 1, []string{"signal", "dispatcher", "headersTimeout", "bodyTimeout"}},
		{"fetch(url)", "undici", "fetch", "undici", 1, []string{"signal", "dispatcher"}},
		{"fetch(url)", "node-fetch", "default", "node-fetch", 1, []string{"signal", "timeout"}},
		{"client.get(url)", "https", "*", "http", -1, []string{"timeout", "signal", "agent"}},
		{"agent.del(url)", "superagent", "default", "superagent", -1, []string{"timeout"}},
		{"agent.del(url)", "got", "got", "", 0, nil},
		{"client.fetch(url)", "undici", "request", "", 0, nil},
	} {
		call := parseClientSource(test.source).Statements.Nodes[0].Expression()
		description := DescribeTimeoutCall(call, func(identifier *ast.Node) *model.ModuleBinding {
			return &model.ModuleBinding{Module: test.module, Exported: &test.exported}
		})
		if test.library == "" {
			if description != nil {
				t.Errorf("%s should not match %s", test.source, test.module)
			}
			continue
		}
		if description == nil || description.Library != test.library || description.OptionsIndex != test.index || !slices.Equal(description.LimitKeys, test.keys) {
			t.Errorf("%s: got %+v", test.source, description)
		}
	}
}

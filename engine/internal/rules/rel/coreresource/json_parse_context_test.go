package coreresource

import (
	"maps"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type jsonReaderFS struct {
	vfs.FS
	scan *rule.Scan
}

func (files jsonReaderFS) LoadwiseScan() *rule.Scan { return files.scan }

func jsonParseReports(t *testing.T, source string) map[int]bool {
	t.Helper()
	project := testprogram.New(t, map[string]string{"reader.ts": source})
	project.Engine.FS = jsonReaderFS{project.FS, project.Engine.Scan}
	project.Engine.Scan.FS = project.Engine.FS
	file := project.File(t, "reader.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	contextual := map[int]bool{}
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		line, _ := tsx.ECMALineAndCharacter(file, context.Start(report.Node))
		contextual[line+1] = report.ContextualReason != ""
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			checkJsonParse(node, context)
		}
	}
	return contextual
}

func TestJSONParseBindingsAndWrappers(t *testing.T) {
	const source = `import { readFileSync } from "node:fs";
export function read(path: string, schema: any) {
  { const data = readFileSync("package.json", "utf8"); }
  const data = readFileSync(path, "utf8");
  const parsed = JSON.parse(data);
  { const parsed = {}; schema.parse(parsed); }
  const checked = JSON.parse(data) as unknown;
  schema.parse(checked satisfies unknown);
  schema.parse(JSON.parse(data) as unknown);
}
export async function run(path: string, work: any) {
  try { await (work((() => JSON.parse(readFileSync(path, "utf8"))) as Function) as Promise<void>); } catch {}
}
app.get("/", async (req: any, res: any) => {
  { const data = readFileSync("package.json", "utf8"); }
  const data = req.body.raw;
  JSON.parse(data);
});`
	want := map[int]bool{5: false, 7: true, 9: true, 12: true, 17: false}
	if got := jsonParseReports(t, source); !maps.Equal(got, want) {
		t.Errorf("contextual by line = %v, want %v", got, want)
	}
}

func TestJSONParseInSWRFetchers(t *testing.T) {
	const source = `import loadData from "swr";
import {useCallback as memo} from "react";
declare const response: Response;
export function usePage() {
  const load = memo(async () => { const text = await response.text(); return JSON.parse(text) }, []);
  loadData("/page", load);
  loadData("/page", async () => JSON.parse(await response.text()));
  const exposed = async () => JSON.parse(await response.text());
  loadData("/page", exposed); return {exposed};
}
function local(loadData: any) { loadData("/page", async () => JSON.parse(await response.text())) }
loadData(async () => JSON.parse(await response.text()), other);
export const shared = async () => JSON.parse(await response.text());
loadData("/page", shared);
const leaked = async () => JSON.parse(await response.text());
loadData("/page", leaked);
export { leaked };
function fake(memo: any) {
  const load = memo(async () => JSON.parse(await response.text()), []);
  loadData("/page", load);
}`
	want := map[int]bool{8: false, 11: false, 12: false, 13: false, 15: false, 19: false}
	if got := jsonParseReports(t, source); !maps.Equal(got, want) {
		t.Errorf("SWR fetcher reports by line = %v, want %v", got, want)
	}
}

func TestJSONParseInDeferredGenerator(t *testing.T) {
	got := jsonParseReports(t, `import { readFileSync } from "node:fs";
function* deferred(path: string) { yield JSON.parse(readFileSync(path, "utf8")) }
function* handled(path: string) { yield JSON.parse(readFileSync(path, "utf8")) }
function* iterated(path: string) { yield JSON.parse(readFileSync(path, "utf8")) }
export function run(path: string) {
  let items;
  try { items = deferred(path); handled(path).next(); for (const row of iterated(path)) show(row) } catch { return }
  return items.next();
}
`)
	if want := map[int]bool{2: false}; !maps.Equal(got, want) {
		t.Errorf("contextual by line = %v, want %v", got, want)
	}
}

func TestJSONParseRequiresAnAwaitForAsyncHelpers(t *testing.T) {
	got := jsonParseReports(t, `import { readFileSync } from "node:fs";
async function escapes(path: string) { return JSON.parse(readFileSync(path, "utf8")) }
async function handled(path: string) { return JSON.parse(readFileSync(path, "utf8")) }
function sync(path: string) { return JSON.parse(readFileSync(path, "utf8")) }
function exposed(path: string) { return JSON.parse(readFileSync(path, "utf8")) }
export function send(path: string) { try { return escapes(path) } catch {} }
export async function run(path: string) { try { await (handled(path)); (sync)(path); exposed(path) } catch {} }
export function shadow(handled: any, sync: any) { handled(); sync() }
export { exposed };
`)
	if want := map[int]bool{2: false, 5: false}; !maps.Equal(got, want) {
		t.Errorf("contextual by line = %v, want %v", got, want)
	}
}

func TestJsonParseWrappedResponseText(t *testing.T) {
	const source = `export async function read(response: Response) {
  JSON.parse(await (response["text"]()));
  JSON.parse(await (response.text() as Promise<string>));
  JSON.parse(await response[method]());
  JSON.parse(await response.text("custom"));
  try { JSON.parse(await response.text()) } catch {}
}`
	want := map[int]bool{2: false, 3: false}
	if got := jsonParseReports(t, source); !maps.Equal(got, want) {
		t.Errorf("response reports by line = %v, want %v", got, want)
	}
}

func TestJsonParseFileAndConversionMembers(t *testing.T) {
	const source = `import * as fs from "node:fs";
export function read(file: string, method: string) {
  JSON.parse(fs["readFileSync"](file, "utf8"));
  JSON.parse(fs.readFileSync(file)["toString"]("utf8"));
  JSON.parse((fs.readFileSync(file, "utf8").trim)());
  JSON.parse(fs[method](file));
  JSON.parse("safe"[method](fs.readFileSync(file)));
  JSON.parse(("constant".trim)(fs.readFileSync(file)));
}`
	want := map[int]bool{3: false, 4: false, 5: false}
	if got := jsonParseReports(t, source); !maps.Equal(got, want) {
		t.Errorf("file reports by line = %v, want %v", got, want)
	}
}

func TestJsonParseBrowserStorageBindings(t *testing.T) {
	const source = `export {};
function load() {
  JSON.parse(localStorage.getItem("cache")!);
  JSON.parse((sessionStorage)["getItem"]("cache")!);
  JSON.parse(window.localStorage.getItem("cache")!);
  const saved = globalThis["sessionStorage"].getItem("cache");
  JSON.parse(saved ?? "{}");
  JSON.parse(window.localStorage[method]("cache"));
  JSON.parse(client.localStorage.getItem("cache"));
  try { JSON.parse(window.sessionStorage.getItem("cache")!) } catch {}
}
function local(localStorage: any, window: any) {
  JSON.parse(localStorage.getItem("cache"));
  JSON.parse(window.sessionStorage.getItem("cache"));
}`
	want := map[int]bool{3: false, 4: false, 5: false, 7: false}
	if got := jsonParseReports(t, source); !maps.Equal(got, want) {
		t.Errorf("storage reports by line = %v, want %v", got, want)
	}
}

func TestJSONParseInModuleEntryPointOnlyContextualizesFiles(t *testing.T) {
	const reader = `import { readFileSync } from "node:fs";
import { fileURLToPath as toPath } from "node:url";
import { resolve } from "node:path";
export function read(path: string) { return JSON.parse(readFileSync(path, "utf8")) }
export function saved() { return JSON.parse(localStorage.getItem("settings")!) }
`
	for _, example := range []struct {
		guard      string
		contextual bool
	}{
		{`if (process.argv[1] === toPath(import.meta.url)) run()`, true},
		{`const direct = process.argv[1] && toPath(import.meta.url) === resolve(process.argv[1]); if (direct) run()`, true},
		{`if (process.argv[2] === toPath(import.meta.url)) run()`, false},
		{`const process = {argv: []}; if (process.argv[1] === toPath(import.meta.url)) run()`, false},
		{`function check() { return process.argv[1] === toPath(import.meta.url) }`, false},
	} {
		got := jsonParseReports(t, reader+example.guard)
		if want := map[int]bool{4: example.contextual, 5: false}; !maps.Equal(got, want) {
			t.Errorf("%s: contextual by line = %v, want %v", example.guard, got, want)
		}
	}
}

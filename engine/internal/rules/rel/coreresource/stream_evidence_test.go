package coreresource

import (
	"maps"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// pipeReports maps the line text of every reported pipe to "confirmed", "names" or "plain".
func pipeReports(t *testing.T, source string) map[string]string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"server.ts": source, "log.ts": `
export const watch = (stream: any) => { stream.on("error", console.error) };
export const count = (stream: any) => { stream.on("data", console.log) };`})
	file := project.File(t, "server.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	reports := map[string]string{}
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		state := "plain"
		if strings.HasPrefix(report.ContextualReason, "Only the names") {
			state = "names"
		}
		if report.Details != nil {
			state = "confirmed"
		}
		reports[tsx.Text(file, report.Node)] = state
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			checkPipe(node, context)
		}
	}
	return reports
}

func TestPipeResultAliasThroughWrappers(t *testing.T) {
	got := pipeReports(t, `
import { PassThrough } from "node:stream";
function wrapped() {
  const source = new PassThrough(), target = new PassThrough();
  source.on("error", console.error);
  const output = (source.pipe(target) as PassThrough)!;
  output.once("error", console.error);
}
function missingSourceHandler() {
  const input = new PassThrough(), sink = new PassThrough();
  const result = (input.pipe(sink));
  result.once("error", console.error);
}
function shadowed() {
  const from = new PassThrough(), into = new PassThrough();
  from.on("error", console.error);
  const result = (from.pipe(into));
  { const result = new PassThrough(); result.on("error", console.error); }
}
`)
	want := map[string]string{"input.pipe(sink)": "plain", "from.pipe(into)": "plain"}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func TestPipeLiteralMembers(t *testing.T) {
	got := pipeReports(t, `
import { PassThrough } from "node:stream";
function raw() {
  const source = new PassThrough(), dest = new PassThrough();
  source['pipe'](dest);
}
function chain() {
  const input = new PassThrough(), middle = new PassThrough(), last = new PassThrough();
  input.pipe(middle)['pipe'](last);
}
function handled() {
  const from = new PassThrough(), into = new PassThrough();
  from['on']('error', console.error);
  into["once"]("error", console.error);
  from.pipe(into);
}
function named(method: string) {
  const first = new PassThrough(), second = new PassThrough();
  first[method](second);
}
`)
	want := map[string]string{
		"source['pipe'](dest)":             "plain",
		"input.pipe(middle)['pipe'](last)": "plain",
	}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func BenchmarkPipeStages(b *testing.B) {
	const count = 512
	source := "source" + strings.Repeat(".pipe(dest)", count)
	project := testprogram.New(b, map[string]string{"pipes.ts": source})
	call := project.File(b, "pipes.ts").Statements.Nodes[0].Expression()
	b.ReportAllocs()
	for b.Loop() {
		root, stages := pipeStages(call)
		if len(stages) != count || root.Text() != "source" {
			b.Fatal("unexpected chain")
		}
	}
}

func TestPipeOperatorsUseTheImportedBinding(t *testing.T) {
	got := pipeReports(t, `
import { Effect as Task } from "effect";
import { HttpClientRequest } from "effect/unstable/http";
import * as operators from "rxjs/operators";
import fs from "node:fs";
declare const layer: any, build: any;
const program = build.pipe(Task.succeed);
program.pipe(Task.provide(layer));
function adapt(request: any) { return request.pipe(HttpClientRequest.setUrl("/")) }
function observe(response: any) { response.pipe(operators.map(String)) }
function shadow(request: any, Task: any) { request.pipe(Task.provide(layer)) }
function download(request: any) { request.pipe(fs.createWriteStream("output")) }
`)
	want := map[string]string{
		"request.pipe(Task.provide(layer))":            "plain",
		`request.pipe(fs.createWriteStream("output"))`: "plain",
	}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func TestPipeStreamEvidence(t *testing.T) {
	got := pipeReports(t, `
import fs from "node:fs";
import net from "node:net";
import { PassThrough } from "node:stream";
import { count, watch } from "./log";
declare const form: any, library: any, busboy: any, server: any;
export function assigned(file: any) { let output: any = null; output = fs.createWriteStream("a"); file.pipe(output) }
export function named(uploadStream: any) { uploadStream.pipe(library.target) }
busboy.on("file", (name: string, upload: any) => { upload.pipe(library.disk) });
form.on("file", (name: string, other: any) => { other.pipe(library.disk) });
server.on("upgrade", (req: any, socket: any) => {
  const upstream = net.connect(1, () => { upstream.pipe(socket); socket.pipe(upstream) });
  upstream.on("error", () => socket.destroy());
  socket.on("error", () => upstream.destroy());
});
export function helped() { const first = new PassThrough(), second = new PassThrough(); watch(first); watch(second); first.pipe(second) }
export function counted() { const third = new PassThrough(), fourth = new PassThrough(); count(third); count(fourth); third.pipe(fourth) }
export function chained(inner: any) { const client = net.connect(1).setNoDelay().on("error", console.error); client.pipe(client) }
export function registered() { const peer = net.connect(2).on("error", console.error).on("close", console.log); peer.pipe(peer) }
`)
	want := map[string]string{
		"file.pipe(output)":                 "plain",
		"uploadStream.pipe(library.target)": "names",
		"upload.pipe(library.disk)":         "plain",
		"third.pipe(fourth)":                "plain",
	}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func TestPipeResolvesFinishedBindings(t *testing.T) {
	got := pipeReports(t, `
import { PassThrough, finished as observe, isReadable as finished } from "node:stream";
import { finished as monitor } from "node:stream/promises";
async function promises() {
  const input = new PassThrough(), output = new PassThrough();
  input.pipe(output);
  await Promise.all([monitor(input), monitor(output)]);
}
function callbacks() {
  const source = new PassThrough(), target = new PassThrough();
  observe(source, console.log);
  observe(target, console.log);
  source.pipe(target);
}
async function partial() {
  const start = new PassThrough(), end = new PassThrough();
  start.pipe(end);
  await monitor(start);
}
function external(finished: any) {
  const incoming = new PassThrough(), outgoing = new PassThrough();
  finished(incoming);
  finished(outgoing);
  incoming.pipe(outgoing);
}
function wrongExport() {
  const first = new PassThrough(), second = new PassThrough();
  finished(first);
  finished(second);
  first.pipe(second);
}
function status() {
  function finished(stream: any) { return stream.closed }
  const reader = new PassThrough(), writer = new PassThrough();
  finished(reader);
  finished(writer);
  reader.pipe(writer);
}
async function wrapper() {
  const finished = (stream: any) => monitor(stream);
  const upstream = new PassThrough(), downstream = new PassThrough();
  upstream.pipe(downstream);
  await Promise.all([finished(upstream), finished(downstream)]);
}
async function aliasWrapper() {
  function finished(stream: any) { const target = stream; return monitor(target) }
  const feed = new PassThrough(), sink = new PassThrough();
  feed.pipe(sink);
  await Promise.all([finished(feed), finished(sink)]);
}
async function unrelatedWrapper() {
  function finished(stream: any) { const target = new PassThrough(); return monitor(target) }
  const origin = new PassThrough(), destination = new PassThrough();
  origin.pipe(destination);
  await Promise.all([finished(origin), finished(destination)]);
}
function listeners() {
  function finished(stream: any) { stream.once("error", console.error) }
  const left = new PassThrough(), right = new PassThrough();
  finished(left);
  finished(right);
  left.pipe(right);
}
`)
	want := map[string]string{
		"first.pipe(second)":       "plain",
		"reader.pipe(writer)":      "plain",
		"start.pipe(end)":          "plain",
		"origin.pipe(destination)": "plain",
	}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func TestFinishedWrapperOnlyHandlesExecutedStreamReferences(t *testing.T) {
	for _, sample := range []struct {
		name, body string
		handled    bool
	}{
		{"uncalled completion", "const later = () => monitor(stream); return stream.closed", false},
		{"called completion", "const later = () => monitor(stream); return later()", true},
		{"recursive closure", "const later = () => later(); return later()", false},
		{"uncalled listener", "return () => stream.once('error', console.error)", false},
		{"shadowed listener", "{ const stream = new PassThrough(); stream.once('error', console.error) }", false},
		{"shadowed completion", "{ const stream = new PassThrough(); return monitor(stream) }", false},
		{"generator body", "return (function* () { yield monitor(stream) })()", false},
		{"immediate completion", "return (() => monitor(stream))()", true},
		{"listener through alias", "const current = stream; current.once('error', console.error)", true},
		{"executor listener", "return new Promise((resolve, reject) => stream.once('error', reject))", true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			got := pipeReports(t, `
import { PassThrough } from "node:stream";
import { finished as monitor } from "node:stream/promises";
function finished(stream: any) { `+sample.body+` }
function transfer() {
  const source = new PassThrough(), target = new PassThrough();
  finished(source);
  finished(target);
  source.pipe(target);
}`)
			want := map[string]string{}
			if !sample.handled {
				want["source.pipe(target)"] = "plain"
			}
			if !maps.Equal(got, want) {
				t.Errorf("reports = %v, want %v", got, want)
			}
		})
	}
}

func TestStreamCompletionTracksDestructuredBindings(t *testing.T) {
	const source = `async function run() {
  { const { archive, done } = await build(); }
  const { archive, complete } = await build();
  archive.pipe(dest);
  try { const complete = other; await complete(); } catch {}
  const { stream, finished } = await build();
  stream.pipe(dest);
  try { await finished(); } catch {}
}`
	project := testprogram.New(t, map[string]string{"server.ts": source})
	got := map[string]bool{}
	for _, node := range tsx.Preorder(project.File(t, "server.ts")) {
		if ast.IsCallExpression(node) && isMethodCall(node, pipeMethod) {
			receiver := streamMethodReceiver(node)
			got[receiver.Text()] = surfacesErrorsThroughCompletion(receiver, project.Engine.Checker)
		}
	}
	if want := map[string]bool{"archive": false, "stream": true}; !maps.Equal(got, want) {
		t.Errorf("completion by receiver = %v, want %v", got, want)
	}
}

func TestPipeCrashRequiresRealCommandLineUse(t *testing.T) {
	const source = `import fs from "node:fs";
declare const app: any;
app.get("/read", (req: any, res: any) => { fs.createReadStream("a").pipe(res) });
`
	for extra, want := range map[string]string{
		"// process.argv":                                       "confirmed",
		"const label = 'parseArgs('":                            "confirmed",
		"function shadow(process: any) { return process.argv }": "confirmed",
		"const args = process.argv":                             "plain",
		"import { parseArgs } from 'node:util'; parseArgs ()":   "plain",
	} {
		if got := pipeReports(t, source+extra)[`fs.createReadStream("a").pipe(res)`]; got != want {
			t.Errorf("with %q: got %q, want %q", extra, got, want)
		}
	}
}

func TestPipeCrashEvidence(t *testing.T) {
	got := pipeReports(t, `
import fs from "node:fs";
import { Readable } from "node:stream";
declare const app: any, axios: any, upstreamBody: any;
app.get("/read", (req: any, res: any) => { fs.createReadStream("a").pipe(res) });
app.get("/heard", (req: any, res: any) => { const heard = fs.createReadStream("a"); heard.on("error", console.error); heard.pipe(res) });
app.put("/write", (req: any, res: any) => { const disk = fs.createWriteStream("b"); req.pipe(disk) });
app.get("/proxy", async (req: any, res: any) => { const image = await axios.get("u", { responseType: "stream" }); image.data.pipe(res) });
app.get("/web", (req: any, res: any) => { Readable.fromWeb(upstreamBody).pipe(res) });
export function job(target: any) { fs.createReadStream("job").pipe(target) }
export const plugin = { configureServer(server: any) { server.use((req: any, res: any) => { fs.createReadStream("dev").pipe(res) }) } };
`)
	want := map[string]string{
		`fs.createReadStream("a").pipe(res)`:       "confirmed",
		"heard.pipe(res)":                          "plain",
		"req.pipe(disk)":                           "confirmed",
		"image.data.pipe(res)":                     "plain",
		"Readable.fromWeb(upstreamBody).pipe(res)": "confirmed",
		`fs.createReadStream("job").pipe(target)`:  "plain",
		`fs.createReadStream("dev").pipe(res)`:     "plain",
	}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func TestCrashEvidenceNeedsStreamNobodyElseHandles(t *testing.T) {
	got := pipeReports(t, `
import fs from "node:fs";
import { once } from "node:events";
declare const app: any, guard: any, library: any, events: string[], store: any;
class Files { createReadStream(name: string) { const file = fs.createReadStream(name); file.on("error", console.error); return file } }
const files = new Files();
app.put("/executor", async (req: any, res: any) => { const saved = fs.createWriteStream("a"); library.gzip().on("error", console.error).pipe(saved); await new Promise((done, fail) => { saved.on("finish", done); saved.on("error", fail) }); res.end() });
app.put("/once", async (req: any, res: any) => { const waited = fs.createWriteStream("a"); library.gzip().on("error", console.error).pipe(waited); await once(waited, "finish"); res.end() });
app.get("/guarded", (req: any, res: any) => { const guarded = fs.createReadStream("a"); guard(guarded); guarded.pipe(res) });
app.get("/alias", (req: any, res: any) => { const first = fs.createReadStream("a"); const second = first; second.on("error", console.error); first.pipe(res) });
app.get("/shorthand", (req: any, res: any) => { const tracked = fs.createReadStream("a"); library.track({ tracked }); tracked.pipe(res) });
app.get("/dynamic", (req: any, res: any) => { const looped = fs.createReadStream("a"); for (const event of events) looped.on(event, console.error); looped.pipe(res) });
app.get("/project", (req: any, res: any) => { files.createReadStream("a").pipe(res) });
app.get("/bucket", (req: any, res: any) => { store.file("b").createReadStream().pipe(res) });
app.get("/closed", (req: any, res: any) => { const closed = fs.createReadStream("a"); closed.on("close", () => res.end()); req.on("close", () => closed.destroy()); closed.pipe(res) });
app.put("/later", (req: any, res: any) => { let output: any = null; output = fs.createWriteStream("a"); req.pipe(output); req.on("end", () => { if (output !== null) res.end() }) });
`)
	want := map[string]string{
		"guarded.pipe(res)": "plain", "first.pipe(res)": "plain", "tracked.pipe(res)": "plain", "looped.pipe(res)": "plain",
		`files.createReadStream("a").pipe(res)`:        "plain",
		`store.file("b").createReadStream().pipe(res)`: "confirmed",
		"closed.pipe(res)":                             "confirmed", "req.pipe(output)": "confirmed",
	}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

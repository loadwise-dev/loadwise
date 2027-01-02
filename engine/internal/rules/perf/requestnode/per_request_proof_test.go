package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The contextual reasons ask the file system which scan it belongs to.
type scannedFS struct {
	vfs.FS
	scan *rule.Scan
}

func (fileSystem scannedFS) LoadwiseScan() *rule.Scan { return fileSystem.scan }

func TestPerRequestBlockingProof(t *testing.T) {
	const source = `import {readFileSync, existsSync, readdirSync, rmSync} from "node:fs";
		const helper = async () => readFileSync("a");
		const deeper = () => helper();
		export const handler = async (req: any, res: any) => {
			readFileSync("page");
			existsSync("page");
			deeper();
			readdirSync("folder"); rmSync("old");
		};
		export async function boot() { readFileSync("config"); }`
	// helper (two calls down), the direct read, the probe, two calls that move no contents, boot
	checkPerRequestProof(t, source, []string{"", evidence.PerRequestFileContent, "", "", "", ""})
}

func TestAwaitedRequestAssetRead(t *testing.T) {
	const source = `import fs from "node:fs";
		import path from "node:path";
		const image = async () => {
			const asset = path.join(process.cwd(), "public", "image.png");
			const bytes = fs.readFileSync(asset);
			return decode(bytes);
		};
		async function render() { const mark = await image(); return draw(mark); }
		export const createPdf = async () => { return await render(); };
		export const download = procedure.input(schema).mutation(async ({input}) => {
			if (!input.valid) { throw new Error("invalid"); }
			const file = await createPdf();
			return file;
		});`
	checkPerRequestProof(t, source, []string{evidence.PerRequestFileContent})
}

func TestRequestAssetReadRequiresGeneratorIteration(t *testing.T) {
	const source = `import fs from "node:fs";
		async function* direct() { const bytes = fs.readFileSync("direct.png"); yield bytes; }
		async function* assets() { const bytes = fs.readFileSync("assets.png"); yield bytes; }
		async function download() { return await assets(); }
		async function load() { return fs.readFileSync("load.png"); }
		async function* batch() { const bytes = await load(); yield bytes; }
		async function lazy() { return fs.readFileSync("lazy.png"); }
		async function eager() { return fs.readFileSync("eager.png"); }
		export async function handler(req, res) {
			const first = await direct();
			const second = await download();
			const third = await batch();
			const fourth = await (async function* () {
				const bytes = fs.readFileSync("nested.png");
				yield await lazy();
				yield await eager();
			})();
			return await eager();
		}`
	checkPerRequestProof(t, source, []string{"", "", "", "", evidence.PerRequestFileContent, ""})
}

func TestRequestFileHelperRequiresActiveCall(t *testing.T) {
	for _, example := range []struct {
		name, body, want string
	}{
		{"direct", "return await load();", evidence.PerRequestFileContent},
		{"inline", "return (() => load())();", evidence.PerRequestFileContent},
		{"async inline", "return await (async () => await load())();", evidence.PerRequestFileContent},
		{"deferred", "const deferred = async () => await load(); return res.end();", ""},
		{"instance field", "class Job { result = load(); } return res.end();", ""},
		{"cold read", "return cached ??= await load();", ""},
		{"cached promise", "return cached ||= load();", ""},
		{"cached inline", "return cached ??= await (async () => await load())();", ""},
		{"also uncached", "if (req.refresh) return await load(); return cached ??= await load();", evidence.PerRequestFileContent},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := `import fs from "node:fs";
				let cached;
				async function load() { return fs.readFileSync("logo.png"); }
				export async function handler(req, res) { ` + example.body + ` }`
			checkPerRequestProof(t, source, []string{example.want})
		})
	}
}

func TestDirectRequestFileExecution(t *testing.T) {
	const source = `import fs from "node:fs";
		let cached;
		async function fill() { return cached ??= fs.readFileSync("fill.png"); }
		export async function handler(req, res) {
			const deferred = async () => fs.readFileSync("later.png");
			const bytes = await (async () => fs.readFileSync("now.png"))();
			cached ||= fs.readFileSync("cold.png");
			return await fill();
		}`
	checkPerRequestProof(t, source, []string{"", "", evidence.PerRequestFileContent, ""})
}

func TestAwaitedRequestAssetThroughGeneratorFile(t *testing.T) {
	const render = `import fs from "node:fs";
		import path from "node:path";
		const image = async () => {
			const asset = path.join(process.cwd(), "public/image.png");
			const bytes = fs.readFileSync(asset);
			return decode(bytes);
		};
		export async function render() { const mark = await image(); return draw(mark); }`
	for _, example := range []struct {
		name, file, prefix, want string
	}{
		{"awaited", "pdf/generate-report", "", evidence.PerRequestFileContent},
		{"cached", "pdf/generate-report", "if (cached) return cached;", ""},
		{"tooling", "tools/generate-report", "", ""},
	} {
		t.Run(example.name, func(t *testing.T) {
			checkPerRequestProgram(t, map[string]string{
				"render.ts": render,
				example.file + ".ts": `import {render} from "../render";
					export const createPdf = async () => {
						` + example.prefix + `
						const pages = await render();
						return merge(pages);
					};`,
				"routes.ts": `import {createPdf} from "./` + example.file + `";
					export const download = procedure.input(schema).mutation(async ({input}) => {
						if (!input.valid) throw new Error("invalid");
						const file = await createPdf();
						return file;
					});`,
			}, "render.ts", []string{example.want})
		})
	}
}

func TestForwardedRequestAssetRead(t *testing.T) {
	const handler = "export async function handler(req, res) { return await render(); }"
	for _, example := range []struct {
		name, body, route, want string
	}{
		{"forwarded", "return image();", handler, evidence.PerRequestFileContent},
		{"wrapped", "return image!();", handler, evidence.PerRequestFileContent},
		{"cached", "if (cached) return cached; return image();", handler, ""},
		{"optional", "return image?.();", handler, ""},
		{"shadowed", "const image = async () => cached; return image();", handler, ""},
		{"boot only", "return image();", "export async function boot() { return await render(); }", ""},
		{"unawaited", "return image();", "export async function handler(req, res) { return render(); }", ""},
	} {
		t.Run(example.name, func(t *testing.T) {
			checkPerRequestProgram(t, map[string]string{
				"assets.ts": `import fs from "node:fs";
					export async function image() { return fs.readFileSync("logo.png"); }`,
				"render.ts": `import { image } from "./assets";
					let cached;
					export async function render() { ` + example.body + ` }`,
				"routes.ts": `import { render } from "./render"; ` + example.route,
			}, "assets.ts", []string{example.want})
		})
	}
}

func TestConciseRequestAssetForwarding(t *testing.T) {
	const handler = "export async function handler(req, res) { return await render(); }"
	const forward = "export const render = async () => image();"
	for _, example := range []struct {
		name, helper, route, want string
	}{
		{"forwarded", forward, handler, evidence.PerRequestFileContent},
		{"shadowed", "export const render = async (image = cached) => image();", handler, ""},
		{"cached", "export const render = async () => cached ?? image();", handler, ""},
		{"optional", "export const render = async () => image?.();", handler, ""},
		{"returned callback", "export const render = async () => () => image();", handler, ""},
		{"sync", "export const render = () => image();", handler, ""},
		{"reassigned", "export let render = async () => image(); render = async () => cached;", handler, ""},
		{"generator", forward, "export async function* handler(req, res) { return await render(); }", ""},
		{"startup", forward, "export async function boot() { return await render(); }", ""},
		{"unawaited", forward, "export async function handler(req, res) { return render(); }", ""},
	} {
		t.Run(example.name, func(t *testing.T) {
			checkPerRequestProgram(t, map[string]string{
				"assets.ts": `import fs from "node:fs";
					export async function image() { return fs.readFileSync("logo.png"); }`,
				"render.ts": `import { image } from "./assets"; let cached; ` + example.helper,
				"routes.ts": `import { render } from "./render"; ` + example.route,
			}, "assets.ts", []string{example.want})
		})
	}
}

func TestContextualRequestAssetReads(t *testing.T) {
	const source = `import fs from "node:fs";
		import path from "node:path";
		let cached;
		async function fill() { return fs.readFileSync("logo.png"); }
		async function getLogo() { if (cached) return cached; return await fill(); }
		async function load() { return fs.readFileSync("icon.png"); }
		async function getIcon() { return cached ??= await load(); }
		async function readTemplate(id) {
			const file = path.join("templates", id, "data.csv");
			return fs.readFileSync(file);
		}
		async function importTemplate(id) { return await readTemplate(id); }
		async function conditional() { if (enabled) return fs.readFileSync("optional.png"); }
		async function assets() { return await conditional(); }
		async function tool() { return fs.readFileSync(path.join(process.cwd(), "assets", "image.png")); }
		async function build() { return await tool(); }
		export async function handler(req, res) {
			const logo = await getLogo();
			const icon = await getIcon();
			const csv = await importTemplate(req.params.id);
			return await assets();
		}`
	checkPerRequestProof(t, source, []string{"", "", "", "", ""})
}

func TestPerRequestRangeStreamProof(t *testing.T) {
	const source = `import fs, {statSync, createReadStream as stream} from "node:fs";
		export const getVideo = () => (req: any, res: any) => {
			const path = videoPath();
			const stat = fs.statSync(path);
			const range = req.headers.range;
			if (range) {
				const parts = range.replace(/bytes=/, "").split("-");
				const start = parseInt(parts[0], 10), end = stat.size - 1;
				fs.createReadStream(path, { start, end }).pipe(res);
			}
		};
		export async function download(req: any, res: any) {
			const file = req.path;
			const stat = statSync(file);
			const range = /^bytes=(\d+)-/.exec(req.headers.get("Range") || "");
			if (!range) return stream(file);
			const start = Number(range[1]);
			return stream(file, {start, end: stat.size - 1});
		}
		export async function probes(req: any, res: any) {
			const start = parseInt(req.headers.range, 10), end = 100;
			const path = req.path, other = req.other;
			stream(path, {start, end});
			const stat = statSync(path);
			stream(other, {start, end});
			stream(path);
			stream(path, req.headers.range ? {start: 0, end: 32} : {});
			const range = req.headers.range;
			const offset = range ? Number(range[1]) : 0;
			stream(path, range ? {} : {start: offset, end});
			stream(path, !range ? {start: offset, end} : {});
			stream(path, {start: Number(otherReq.headers.range), end});
			stream(path, {start: Number(req.headers.get("length")), end});
			stream(path, {start, end, fd});
			stream(path, {start, end, ...options});
			otherFS.createReadStream(path, {start, end});
			if (req.headers.range) {
				const path = req.alt;
				stream(path, {start, end});
			}
			defer(() => stream(path, {start, end}));
			let next = req.path;
			const previous = statSync(next);
			next = req.alt;
			stream(next, {start, end});
			return;
			stream(path, {start, end});
		}
		export async function boot() {
			const path = loadPath();
			const stat = statSync(path);
			stream(path, {start, end});
		}`
	checkPerRequestProof(t, source, []string{evidence.PerRequestFileContent, evidence.PerRequestFileContent, "", "", ""})
}

func TestResponseDecompressionProof(t *testing.T) {
	const source = "import {gunzipSync as unpack} from 'node:zlib';" + `
		async function download(version: string) {
			const response = await fetch(` + "`https://cdn.example.org/${version}`" + `, {
				cache: "no-store", signal: AbortSignal.timeout(5000),
			});
			if (response.status === 404) return null;
			if (!response.ok) throw new Error(String(response.status));
			return parse(unpack(Buffer.from(await response.arrayBuffer())));
		}
		function archive(version: string) { return download(version) }
		export async function handler(req: any, res: any) {
			const response = await fetch("https://cdn.example.org/file");
			res.send(unpack(await response.arrayBuffer()));
			return archive(req.params.version);
		}
		async function boot() {
			const response = await fetch("https://cdn.example.org/file");
			return unpack(Buffer.from(await response.arrayBuffer()));
		}`
	checkPerRequestProof(t, source, []string{evidence.WholeResponseDecompression, evidence.WholeResponseDecompression, ""})
}

func TestResponseDecompressionChecksHoistedHelpers(t *testing.T) {
	const source = `import {gunzipSync} from "node:zlib";
		export async function handler(req: any, res: any) {
			const sized = await fetch("https://cdn.example.org/sized");
			if (small()) res.send(gunzipSync(await sized.arrayBuffer()));
			const other = await fetch("https://cdn.example.org/other");
			if (successful()) res.send(gunzipSync(await other.arrayBuffer()));
			function small() { return Number(sized.headers.get("content-length")) < 1000; }
			function successful() { return other.ok; }
		}`
	checkPerRequestProof(t, source, []string{"", evidence.WholeResponseDecompression})
}

func TestContextualResponseDecompression(t *testing.T) {
	const source = `import {gunzipSync, gzipSync} from "node:zlib";
		export async function handler(req: any, res: any) {
			const response = await fetch("https://cdn.example.org/file");
			gunzipSync(Buffer.from(await response.arrayBuffer()), { maxOutputLength: 2048 });
			gunzipSync(Buffer.from(await response.arrayBuffer(), 0, 128));
			const range = await fetch("https://example.org/file", { headers: {Range: "bytes=0-200"} });
			gunzipSync(await range.arrayBuffer());
			const sized = await fetch("https://example.org/file");
			if (Number(sized.headers.get("content-length")) < 1000) gunzipSync(await sized.arrayBuffer());
			const other = await fetch("https://example.org/file");
			gzipSync(await other.arrayBuffer());
			gunzipSync(await req.arrayBuffer());
		}
		export async function custom(req: any, res: any) {
			const fetch = req.fetch;
			const response = await fetch("https://example.org/file");
			return gunzipSync(await response.arrayBuffer());
		}
		export async function local(req: any, res: any) {
			const Buffer = req.buffer;
			const response = await fetch("https://example.org/file");
			return gunzipSync(Buffer.from(await response.arrayBuffer()));
		}`
	checkPerRequestProof(t, source, []string{"", "", "", "", "", "", "", ""})
}

func checkPerRequestProof(t *testing.T, source string, expected []string) {
	t.Helper()
	checkPerRequestProgram(t, map[string]string{"routes.ts": source}, "routes.ts", expected)
}

func checkPerRequestProgram(t *testing.T, files map[string]string, target string, expected []string) {
	t.Helper()
	project := testprogram.New(t, files)
	file := project.File(t, target)
	project.Engine.FS = scannedFS{FS: project.FS, scan: project.Engine.Scan}
	project.Engine.Scan.FS = project.Engine.FS
	for _, example := range []struct {
		proofOnly bool
		want      []string
	}{
		{false, expected},
		{true, slices.DeleteFunc(slices.Clone(expected), func(reason string) bool { return reason == "" })},
	} {
		scan := project.Engine.Scan
		scan.ProofOnlyRules = map[string]bool{syncFsRule: example.proofOnly, syncCompressionRule: example.proofOnly}
		context := rule.NewContext(scan, project.Engine, file, "perf")
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reason := ""
			if report.Details != nil {
				reason = report.Details.String("confidenceReason")
			}
			got = append(got, reason)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckNodeBlockingCall(context, node, nil)
			}
		})
		if !slices.Equal(got, example.want) {
			t.Errorf("proofOnly=%v got %q, want %q", example.proofOnly, got, example.want)
		}
	}
}

package coreresource

import (
	"maps"
	"testing"
)

func TestCrashEvidenceFollowsTheDestination(t *testing.T) {
	got := pipeReports(t, `
import fs from "node:fs";
declare const app: any, tools: any;
interface Storage { createReadStream(key: string): any }
declare const storage: Storage;
app.put("/argument", async (req: any, res: any) => { await tools.written(req.pipe(fs.createWriteStream("a"))); res.end() });
app.put("/variable", async (req: any, res: any) => { const out = req.pipe(fs.createWriteStream("b")); await tools.written(out); res.end() });
app.put("/named", async (req: any, res: any) => { const disk = fs.createWriteStream("c"); await tools.written(req.pipe(disk)); res.end() });
app.put("/finish", (req: any, res: any) => { req.pipe(fs.createWriteStream("d")).on("finish", () => res.end()) });
app.put("/promise", async (req: any, res: any) => { await new Promise((done) => req.pipe(fs.createWriteStream("e")).on("finish", done)); res.end() });
app.put("/own", (req: any, res: any) => { const own = req.pipe(fs.createWriteStream("f")); own.on("finish", () => res.end()) });
app.get("/returned", (req: any, res: any) => { return fs.createReadStream("g").pipe(res) });
app.get("/interface", (req: any, res: any) => { storage.createReadStream("h").pipe(res) });
app.get("/prepended", (req: any, res: any) => { const first = fs.createReadStream("i"); first.prependOnceListener("error", console.error); first.pipe(res) });
app.get("/chained", (req: any, res: any) => { const text = fs.createReadStream("j"); text.setEncoding("utf8").on("error", console.error); text.pipe(res) });
`)
	want := map[string]string{
		`req.pipe(fs.createWriteStream("a"))`: "plain", `req.pipe(fs.createWriteStream("b"))`: "plain", "req.pipe(disk)": "plain",
		`req.pipe(fs.createWriteStream("d"))`: "confirmed", `req.pipe(fs.createWriteStream("e"))`: "confirmed",
		`req.pipe(fs.createWriteStream("f"))`: "confirmed", `fs.createReadStream("g").pipe(res)`: "confirmed",
		`storage.createReadStream("h").pipe(res)`: "plain",
	}

	want["first.pipe(res)"], want["text.pipe(res)"] = "plain", "plain"
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func TestHandlerOfADevelopmentServerIsNoCrashEvidence(t *testing.T) {
	const pipe = `fs.createReadStream("dev").pipe(res)`
	got := pipeReports(t, `import fs from "node:fs";
const serve = (req: any, res: any) => { `+pipe+` };
export const plugin = { configureServer(server: any) { server.middlewares.use(serve) } };`)
	if got[pipe] != "plain" {
		t.Errorf("reports = %v", got)
	}
}

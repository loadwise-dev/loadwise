package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestElectronWindowUpdateProof(t *testing.T) {
	const source = `import {execFileSync} from "node:child_process";
import {app, BrowserWindow as View} from "electron";
import {BrowserWindow as Mock} from "other";
async function render() { return execFileSync("render"); }
export async function preview() { const result = await render(); return result; }
export async function detached() { return execFileSync("detached"); }
export async function refresh(window: View) { execFileSync("refresh"); window.webContents.send("ready"); }
export async function mock(window: Mock) { execFileSync("mock"); window.webContents.send("ready"); }
export async function reverse(window: View) { window.webContents.send("ready"); execFileSync("reverse"); }
export async function nested(window: View) { execFileSync("nested"); return () => window.webContents.send("ready"); }
export async function branch(window: View, flag: boolean) { if (flag) execFileSync("other"); else window.webContents.send("ready"); }
export async function shortCircuit(window: View, flag: boolean) {
  const result = flag && execFileSync("short");
  if (!flag) window.webContents.send("ready");
}
export async function choose(window: View, flag: boolean) {
  const result = flag ? execFileSync("choose") : null;
  if (!flag) window.webContents.send("ready");
}
async function optionalRender() { return execFileSync("optional"); }
export async function cached(window: View, value?: string) {
  const result = value ?? await optionalRender();
  if (value) window.webContents.send("ready", result);
}
export async function always(window: View) {
  const result = execFileSync("always") || "fallback";
  window.webContents.send("ready", result);
}
declare const window: View;
app.whenReady().then(async () => { execFileSync("boot"); window.webContents.send("ready"); });`
	project := testprogram.New(t, map[string]string{
		"render.ts": source,
		"view.ts": `import {BrowserWindow} from "electron";
			import {preview, detached} from "./render";
			export class Panel {
				private window: BrowserWindow | null = null;
				async open() {
					void detached();
					const value = await preview();
					if (this.window) this.window.webContents.send("preview", value);
				}
			}`,
	})
	file := project.File(t, "render.ts")
	project.Engine.FS = scannedFS{FS: project.FS, scan: project.Engine.Scan}
	project.Engine.Scan.FS = project.Engine.FS
	scan := project.Engine.Scan
	scan.ProofOnlyRules = map[string]bool{"node-sync-process-in-async": true}
	context := rule.NewContext(scan, project.Engine, file, "perf")
	var methods []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details == nil || report.Details.String("confidenceReason") != evidence.ElectronWindowUpdate {
			t.Fatalf("unexpected process evidence: %+v", report.Details)
		}
		methods = append(methods, context.NodeText(report.Node))
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckNodeBlockingCall(context, node, nil)
		}
	})
	if !slices.Equal(methods, []string{`execFileSync("render")`, `execFileSync("refresh")`, `execFileSync("always")`}) {
		t.Fatalf("confirmed process calls: %v", methods)
	}
}

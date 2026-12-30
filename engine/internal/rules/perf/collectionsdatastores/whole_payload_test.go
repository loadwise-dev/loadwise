package collectionsdatastores

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDownloadedPayloadWrites(t *testing.T) {
	const source = `
import {writeFile, appendFile as save} from "node:fs/promises";
import * as fs from "node:fs";
import type {FileHandle} from "node:fs/promises";
import type {Response as NodeResponse} from "node-fetch";
import type {Response as OtherResponse} from "other";
async function body(response: Response) { await writeFile("out", await response.text()); }
async function alias(response: Response) { await save("out", await response.text()); }
async function filePath(response: Response) { await writeFile(await response.text(), "out"); }
async function fsOptions(response: Response) { fs.writeFileSync("out", "content", await response.text()); }
async function fileHandle(response: Response, file: FileHandle) { await file.writeFile(await response.text()); }
async function buffered(response: Response) {
	const content = await response.arrayBuffer();
	fs.promises.writeFile("out", Buffer.from(content));
}
async function dataUse(response: Response) {
	const content = await response.text();
	console.log(content.length);
	await writeFile("out", content);
}
async function customResponse() {
	class Response { async text() { return "sample" } }
	const response = new Response();
	await writeFile("out", await response.text());
}
async function foreignResponse(response: OtherResponse) { await writeFile("out", await response.text()); }
async function nodeFetch(response: NodeResponse) { await writeFile("out", await response.text()); }
async function localWriter(response: Response) {
	function writeFile(label, content) { return label + content }
	writeFile("out", await response.text());
}
async function streamed(response: Response, output) { output.write(await response.text()); }
async function encoding(response: Response, output) { output.write("content", await response.text()); }
async function sendBytes(response: Response, output) { output.send(await response.arrayBuffer()); }
async function sendOptions(response: Response, output) { output.send("content", await response.arrayBuffer()); }
async function sendText(response: Response, output) { output.send(await response.text()); }`
	const filename = "download.ts"
	project := testprogram.New(t, map[string]string{
		filename: source,
		"node_modules/@types/node/index.d.ts": `declare module "node:fs/promises" {
			export interface FileHandle { writeFile(data: string): Promise<void> }
		}`,
		"node_modules/node-fetch/index.d.ts": "export interface Response { text(): Promise<string> }",
		"node_modules/other/index.d.ts":      "export interface Response { text(): Promise<string> }",
	}, func(options *core.CompilerOptions) { options.Lib = append(options.Lib, "lib.dom.d.ts") })
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "perf")
	expected := map[string]int{"body": 1, "alias": 1, "fileHandle": 1, "buffered": 1, "nodeFetch": 1, "streamed": 1, "sendBytes": 1}
	for _, declaration := range context.File.Statements.Nodes {
		if !ast.IsFunctionDeclaration(declaration) {
			continue
		}
		name := declaration.Name().Text()
		reports := 0
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == payloadRuleID {
				reports++
			}
		}
		tsx.ForEachDescendant(declaration.Body(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckWholePayload(node, context)
			}
		})
		if reports != expected[name] {
			t.Errorf("%s reported %d downloads, want %d", name, reports, expected[name])
		}
	}
}

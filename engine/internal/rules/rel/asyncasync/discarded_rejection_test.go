package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDiscardedRejection(t *testing.T) {
	project := testprogram.New(t, map[string]string{"guards.ts": `
export function validate(input: string): Promise<void>;
export function validate(input: string, remote: boolean): Promise<void>;
export async function validate(input: string, remote?: boolean) {
  if (remote) return;
  check(input);
}
const check = (input: string) => { if (!input) throw Error() };
`, "discard.ts": `
import { validate as verify } from "./guards";
declare function ambient(input: string): Promise<void>;
declare function ambient(input: number): Promise<void>;
function select(input: string): Promise<void>;
function select(input: number): Promise<void>;
async function select(input: string | number) {
  if (typeof input === "string") throw Error();
}
function alternate(): Promise<void>;
function alternate(remote: boolean): Promise<void>;
async function alternate(remote?: boolean) {
  if (remote) throw Error();
  console.log("local");
}
declare const failed: boolean;
declare function opaque(): Promise<void>;
declare const writer: WritableStreamDefaultWriter<string>;
declare const custom: { write(value: string): Promise<void>; close(): Promise<void> };
async function unsafe() { if (failed) throw Error() }
const validate = () => { if (failed) throw Error() }
async function guarded() { validate() }
async function load() { const response = await fetch("/load"); return response }
async function loadDefault(path = "/load") { await fetch(path) }
let replaceable = async () => { await fetch("/load") };
replaceable = async () => {};
const abbreviated = async () => fetch("/load");
async function handled() { const response = await fetch("/load").catch(() => null); return response }
async function stored() { const response = fetch("/load"); response.catch(() => null) }
async function recovers() { try { throw Error() } catch {} }
async function nested() { const later = () => { throw Error() } }
async function mutable() { throw Error() }
mutable = async () => {};
async function cleanup() { try { throw Error() } finally { return } }
async function run() {
  verify("");
  verify("", true);
  ambient("");
  select(2);
  alternate();
  Promise.reject();
  Promise.reject().then(() => 1);
  Promise.reject().catch(() => 0);
  fetch("/save").then(() => 1);
  fetch("/load").catch(() => 0);
  writer.write("chunk");
  writer.close();
  custom.write("chunk");
  custom.close();
  unsafe();
  guarded();
  load();
  loadDefault();
  replaceable();
  abbreviated();
  handled();
  stored();
  nested();
  recovers();
  mutable();
  cleanup();
  opaque();
}
async function shadow(Promise: { reject(): Promise<void> }, fetch: () => Promise<void>) { Promise.reject(); fetch() }
`}, func(options *core.CompilerOptions) {
		options.Lib = append(options.Lib, "lib.dom.d.ts")
	})
	file := project.File(t, "discard.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var confirmed []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details != nil && report.Details.String("confidence") == "confirmed" {
			if report.ContextualReason != "" || report.Details.String("confidenceReason") != evidence.DiscardedRejection {
				t.Error("confirmation conflicts with rejection evidence")
			}
			confirmed = append(confirmed, context.NodeText(report.Node))
		}
	}
	want := []string{
		`verify("")`,
		"Promise.reject()", "Promise.reject().then(() => 1)", `fetch("/save").then(() => 1)`,
		`writer.write("chunk")`, "writer.close()", "unsafe()", "guarded()", "load()", "loadDefault()", "abbreviated()",
	}
	for _, proofOnly := range []bool{false, true} {
		context.Scan.ProofOnlyRules = map[string]bool{floatingPromiseRule: proofOnly}
		confirmed = nil
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				FloatingPromisesCheck(node, context)
			}
		}
		if !slices.Equal(confirmed, want) {
			t.Fatalf("proofOnly %t confirmed %q, want %q", proofOnly, confirmed, want)
		}
	}
}

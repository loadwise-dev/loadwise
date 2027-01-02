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

func TestEscapedRethrownIO(t *testing.T) {
	const source = `
declare function opaque(): Promise<number>;
declare const raw: string;
declare function recover(): number;
async function read() {
  try { const response = await fetch("/data"); return response.status }
  catch (error) { console.error(error); throw error }
}
class Loader {
  constructor(private logger: { error(message: string): void }) {}
  async load() {
    try { return await fetch("/items") }
    catch (error: any) { this.logger.error(error.message); throw error }
  }
}
async function exact() { try { await fetch("/data") } catch (error) { throw error } }
const local = { async mutateAsync() { return 1 } };
async function mutation() { try { return await local.mutateAsync() } catch (error) { throw error } }
async function empty() { try { await Promise.all([].map(async () => fetch("/items"))) } catch (error) { throw error } }
async function shadowed() {
  const fetch = async () => 1;
  try { await fetch() } catch (error) { throw error }
}
async function localPromise() {
  const Promise = { async reject() { return 1 } };
  try { await Promise.reject() } catch (error) { throw error }
}
async function maybeRead() { try { await fetch?.("/data") } catch (error) { throw error } }
async function fulfilled() { try { await Promise.resolve(1) } catch (error) { console.error(error); throw error } }
async function unknownIO() { try { await opaque() } catch (error) { console.error(error); throw error } }
async function recovered() { try { await fetch("/data").catch(() => 0) } catch (error) { console.error(error); throw error } }
async function replaced() { try { await fetch("/data") } catch (error) { console.error(error = 0); throw error } }
async function other() { try { await fetch("/data") } catch (error) { console.error(error); throw new Error() } }
async function selective() { try { await fetch("/data") } catch (error) { if (error) throw error } }
async function cleanup() { try { await fetch("/data") } catch (error) { console.error(error); throw error } finally { return } }
async function guarded(skip: boolean) { if (skip) return; try { await fetch("/data") } catch (error) { throw error } }
async function cached(skip: boolean) {
  const useCache = skip;
  if (useCache) return 0;
  try { await fetch("/items") } catch (error) { throw error }
}
async function noItems() {
  await Promise.all([].map(async () => {
    try { await fetch("/items") } catch (error) { throw error }
  }));
}
async function noIndirectItems() { await Promise.all([].map(async () => read())) }
async function readInvoice(id: string) {
  try {
    const response = await fetch("/invoices/" + id);
    return response.status;
  } catch (error) {
    console.error(error);
    throw error;
  }
}
async function deferred() { try { const later = () => fetch("/data") } catch (error) { throw error } }
async function mapped() { try { return read() } catch { throw new Error("mapped") } }
async function logger() { try { return new Loader(console).load() } catch { return 0 } }
async function direct() { try { return exact() } catch { return 0 } }
async function knownMutation() { try { return mutation() } catch { return 0 } }
async function emptyMap() { try { return empty() } catch { return 0 } }
async function localRequest() { try { return shadowed() } catch { return 0 } }
async function localReject() { try { return localPromise() } catch { return 0 } }
async function optional() { try { return maybeRead() } catch { return 0 } }
async function knownSuccess() { try { return fulfilled() } catch { return 0 } }
async function unknownFailure() { try { return unknownIO() } catch { return 0 } }
async function recoveredIO() { try { return recovered() } catch { return 0 } }
async function changedBinding() { try { return replaced() } catch { return 0 } }
async function differentThrow() { try { return other() } catch { return 0 } }
async function conditional() { try { return selective() } catch { return 0 } }
async function masked() { try { return cleanup() } catch { return 0 } }
async function skipped() { try { return guarded(true) } catch { return 0 } }
async function fromCache() { try { return cached(true) } catch { return 0 } }
async function skippedMapper() { try { return noItems() } catch { return 0 } }
async function skippedIndirectMapper() { try { return noIndirectItems() } catch { return 0 } }
async function invoiceStatus(id: string) { try { return readInvoice(id) } catch { return 503 } }
async function nested() { try { return deferred() } catch { return 0 } }
async function retried() { try { return read() } catch { return read() } }
async function earlierParse() { try { JSON.parse(raw); return read() } catch (error) { console.error("parse failed"); throw error } }
Promise.resolve().then(async () => { try { return read() } catch { return 0 } }).catch(() => recover());
`
	project := testprogram.New(t, map[string]string{"use.ts": source}, func(options *core.CompilerOptions) {
		options.Lib = append(options.Lib, "lib.dom.d.ts")
	})
	file := project.File(t, "use.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{promiseReturnRuleID: proofOnly}
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.EscapedRejection {
				confirmed = append(confirmed, context.NodeText(report.Node))
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		want := []string{"return read()", "return new Loader(console).load()", "return exact()", "return readInvoice(id)"}
		if !slices.Equal(confirmed, want) {
			t.Errorf("proofOnly=%v confirmed %q, want %q", proofOnly, confirmed, want)
		}
	}
}

func TestRethrownIOSharedConsumers(t *testing.T) {
	const source = `
import { Service } from "./service";
declare const service: Service;
const local = { async mutateAsync() { return 1 } };
async function mutation() { try { return await local.mutateAsync() } catch (error) { throw error } }
async function empty() { try { await Promise.all([].map(async () => Promise.reject())) } catch (error) { throw error } }
async function fail() { try { await Promise.reject() } catch (error) { console.error(error); throw error } }
async function enqueue() { try { await service.enqueue() } catch (error) { console.error(error); throw error } }
async function recover() { try { await Promise.reject() } catch (error) { console.error(error) } }
async function run() { fail(); enqueue(); recover(); mutation(); empty(); }
setInterval(async () => { try { await service.enqueue() } catch (error) { console.error(error); throw error } }, 1000);
setInterval(async () => { try { await Promise.reject() } catch (error) { console.error(error) } }, 2000);
setInterval(async () => { try { await Promise.reject() } catch (error) { console.error(error); throw error } }, 3000);
setInterval(async () => { try { await local.mutateAsync() } catch (error) { throw error } }, 4000);
setInterval(async () => { try { await Promise.all([].map(async () => Promise.reject())) } catch (error) { throw error } }, 5000);
setInterval(async () => { await Promise.all([].map(async () => {
  try { await Promise.reject() } catch (error) { throw error }
})) }, 6000);
`
	for _, proofOnly := range []bool{false, true} {
		floating := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		callbacks := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(floating, []string{"fail()"}) ||
			!slices.Equal(callbacks, []string{"async () => { try { await Promise.reject() } catch (error) { console.error(error); throw error } }"}) {
			t.Errorf("proofOnly=%v confirmed floating %q, callbacks %q", proofOnly, floating, callbacks)
		}
	}
}

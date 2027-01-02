package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDiscardedReturnBypassesCatch(t *testing.T) {
	const source = `
function reason(): never { throw new Error() }
async function escaped() { try { return Promise.reject(new Error()) } catch { return 0 } }
async function recovered() { try { return await Promise.reject(new Error()) } catch { return 0 } }
async function replaced() { try { return Promise.reject(new Error()) } catch { return 0 } finally { return 1 } }
async function throwsFirst() { try { return Promise.reject(reason()) } catch { return 0 } }
async function shadowed(Promise: {reject(): Promise<number>}) { try { return Promise.reject() } catch { return 0 } }
class Abort { constructor() { throw new Error() } }
async function custom(Error: typeof Abort) { try { return Promise.reject(new Error()) } catch { return 0 } }
async function schedule() {
  return async () => { try { return Promise.reject(new Error()) } catch { return 0 } }
}
async function start() {
  recovered()
  escaped()
  replaced()
  throwsFirst()
  shadowed({ reject: async () => 1 })
  custom(Abort)
  schedule()
  await escaped().catch(() => 0)
}`
	const override = `
export const overrides = { reject: () => Promise.resolve(0) }
async function escaped() { try { return Promise.reject(new Error()) } catch { return 0 } }
async function start() { escaped() }
`
	project := testprogram.New(t, map[string]string{
		"jobs.ts":   source,
		"opaque.ts": override + "Object.assign(Promise, overrides)",
		"direct.ts": override + "Object.assign(Promise, { reject: overrides.reject })",
		"extra.ts":  override + "Object.assign(Promise, { extra: true })",
	})
	check := func(filename string, proofOnly bool, want []string) {
		t.Helper()
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "rel")
		context.Scan.ProofOnlyRules = map[string]bool{floatingPromiseRule: proofOnly, promiseReturnRuleID: proofOnly}
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidence") == "confirmed" {
				confirmed = append(confirmed, context.NodeText(report.Node))
			}
		}
		for _, node := range tsx.Preorder(context.File) {
			if ast.IsCallExpression(node) {
				FloatingPromisesCheck(node, context)
			} else if ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		if !slices.Equal(confirmed, want) {
			t.Errorf("%s proofOnly=%t confirmed %v, want %v", filename, proofOnly, confirmed, want)
		}
	}
	for _, proofOnly := range []bool{false, true} {
		check("jobs.ts", proofOnly, []string{"escaped()"})
		check("opaque.ts", proofOnly, nil)
		check("direct.ts", proofOnly, nil)
		check("extra.ts", proofOnly, []string{"escaped()"})
	}
}

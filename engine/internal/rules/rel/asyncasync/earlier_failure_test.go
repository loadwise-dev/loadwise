package asyncasync

import (
	"maps"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A catch written for an earlier parse would mislabel the returned operation's failure, so it is not confirmed.
func TestCatchOfAnEarlierParseFailureIsContextual(t *testing.T) {
	project := testprogram.New(t, map[string]string{"load.ts": `
declare function log(message: string, error?: unknown): void; declare function fetch(url: unknown): Promise<string>;
export async function parseThenFetch(body: string) { try { const parsed = JSON.parse(body); return fetch(parsed.url) } catch (error) { log("could not parse request body"); throw error } }
export async function urlThenFetch(address: string) { try { const url = new URL(address); return fetch(url) } catch { log(` + "`Invalid URL ${address}`" + `); return null } }
export async function genericCatch(body: string) { try { const parsed = JSON.parse(body); return fetch(parsed.url) } catch (error) { log("request failed", error); throw error } }
export async function noParse(address: string) { try { return fetch(address) } catch (error) { log("could not parse the answer", error); throw error } }
export async function parseAfter(body: string) { try { if (body) return fetch(body); JSON.parse(body) } catch (error) { log("could not parse request body"); throw error } }
`})
	file := project.File(t, "load.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	got := map[string]bool{}
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		name := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text()
		got[name] = report.ContextualReason == earlierFailureReason
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			CheckPromiseReturnEscapesCatch(node, context)
		}
	}
	want := map[string]bool{"parseThenFetch": true, "urlThenFetch": true, "genericCatch": false, "noParse": false, "parseAfter": false}
	if !maps.Equal(got, want) {
		t.Errorf("contextual = %v, want %v", got, want)
	}
}

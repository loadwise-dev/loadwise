package asyncasync

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestExplicitRejectionIsNotRepeatedWork(t *testing.T) {
	project := testprogram.New(t, map[string]string{"load.ts": `
declare function load(): Promise<number>; declare function log(error: unknown): void;
export async function rejects(bad: boolean) { try { if (bad) return Promise.reject(new Error("bad")); await load() } catch (error) { return Promise.reject(error) } }
export async function indexed() { try { return Promise["reject"]("bad") } catch (error) { return Promise["reject"](error) } }
export async function shadowed(Promise: PromiseConstructor) { try { return Promise["reject"]("bad") } catch (error) { return Promise["reject"](error) } }
export async function reports(bad: boolean) { try { if (bad) return Promise.reject(new Error("bad")); await load() } catch (error) { log(error) } }
export async function repeats() { try { return load() } catch (error) { return load() } }
export async function plain() { try { return load() } catch (error) { log(error) } }
`})
	file := project.File(t, "load.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		name := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text()
		switch {
		case report.ContextualReason == explicitRejectionReason:
			name += " explicit"
		case strings.Contains(report.ContextualReason, "same work"):
			name += " repeated"
		}
		got = append(got, name)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsReturnStatement(node) {
			CheckPromiseReturnEscapesCatch(node, context)
		}
	}
	if want := []string{"rejects explicit", "indexed explicit", "shadowed repeated", "reports", "repeats repeated", "plain"}; !slices.Equal(got, want) {
		t.Errorf("reports = %q, want %q", got, want)
	}
}

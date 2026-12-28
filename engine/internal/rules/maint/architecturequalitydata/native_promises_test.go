package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestWrappedCypressChain(t *testing.T) {
	for text, queued := range map[string]bool{
		"const run = () => new Promise(done => cy.load().then(done));":                              true,
		"const run = () => new Promise(done => cy.window().its('api').load().then(done));":          true,
		"const run = () => new Promise((ok, fail) => api.load().then(ok, fail));":                   false,
		"const run = () => new Promise(done => load(cy).then(done));":                               false,
		"import { cy } from './fake'; const run = () => new Promise(done => cy.load().then(done));": false,
		"const run = (cy) => new Promise(done => cy.load().then(done));":                            false,
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
		findings := checkModernSyntax(source, "a.ts", nil)
		if len(findings) != 1 {
			t.Errorf("%s: got %d findings", text, len(findings))
			continue
		}
		if reason := findings[0].String("contextualReason"); (reason != "") != queued {
			t.Errorf("%s: reason %q, want queued=%v", text, reason, queued)
		}
	}
}

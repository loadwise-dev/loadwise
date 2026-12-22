package maint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// CombineImportRemovals is combineImportRemovals of unused-bindings.ts: before is one import declaration and afters
// what each approved removal alone would leave. ok is false when the previews stay as they are: two safe removals that
// jointly drop the last value import need a review of their own.
func CombineImportRemovals(before string, afters []string) (string, bool) {
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/imports.ts", Path: tspath.Path("/imports.ts")},
		before, core.ScriptKindTS)
	statements := source.Statements.Nodes
	if len(source.Diagnostics()) > 0 || len(statements) != 1 || statements[0].Kind != ast.KindImportDeclaration {
		return "", false
	}
	declaration := statements[0]
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil {
		return "", false
	}
	approved := map[string]bool{}
	for _, after := range afters {
		approved[after] = true
	}
	removed := map[*ast.Node]bool{}
	bindings := rootunused.ImportBindingsOf(declaration)
	for _, binding := range bindings {
		edit, ok := clauseRewrite(clause, map[*ast.Node]bool{binding.Anchor: true})
		if ok && approved[sitefix.ApplyEdits(before, []sitefix.Edit{edit})] {
			removed[binding.Anchor] = true
		}
	}
	if len(removed) != len(afters) {
		return "", false
	}
	combined := (&run{}).removeImportBindings(declaration, removed)
	if combined == nil || len(combined.Edits) == 0 || combined.RequiresReview {
		return "", false
	}
	edits := combined.Edits
	// The preview omits adjacent statements, so a whole type import must keep a boundary for ASI.
	if len(removed) == len(bindings) {
		edits = []sitefix.Edit{{Start: start(declaration), End: declaration.End(), NewText: ";"}}
	}
	return sitefix.ApplyEdits(before, edits), true
}

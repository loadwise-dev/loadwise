package rootunused

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// CombineExportRemovals is the unused-export half of combineApprovedBindings: before is the line holding one export
// list and afters the line each approved removal alone would leave. The result is the line with all of them removed;
// ok is false when they cannot be matched one to one with entries of the list.
func CombineExportRemovals(before string, afters []string) (string, bool) {
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/exports.ts", Path: tspath.Path("/exports.ts")},
		before, core.ScriptKindTS)
	var lists []*ast.Node
	for _, statement := range source.Statements.Nodes {
		if isLocalNamedExportList(statement) {
			lists = append(lists, statement)
		}
	}
	if len(lists) != 1 {
		return "", false
	}
	elements := namedExportElements(lists[0])
	list, listed := listEntry(source, elements, 0, 1)
	if !listed {
		return "", false
	}
	approved := jskit.NewSet[string]()
	for _, after := range afters {
		approved.Add(after)
	}
	removed := jskit.NewSet[int]()
	for index, element := range elements {
		if !canRemoveEntry(element) {
			continue
		}
		if edit, removable := removeEntry(source, elements, index); removable && approved.Has(edit.after) {
			removed.Add(index)
		}
	}
	if removed.Len() != len(afters) {
		return "", false
	}
	return WithoutListEntries(before, list.Spans, removed)
}

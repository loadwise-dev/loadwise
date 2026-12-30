package source

// Fixes unreachable-code, with the statement-run helpers it reads.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unreachableNote = "Deleting the code loses it for good. If the exit is a leftover from debugging, remove the exit instead."

// containerStatements is nil where TypeScript returns undefined.
func containerStatements(node *ast.Node) []*ast.Node {
	switch node.Kind {
	case ast.KindBlock, ast.KindModuleBlock, ast.KindCaseClause, ast.KindDefaultClause, ast.KindSourceFile:
		return tsx.Statements(node)
	}
	return nil
}

func isContainer(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindBlock, ast.KindModuleBlock, ast.KindCaseClause, ast.KindDefaultClause, ast.KindSourceFile:
		return true
	}
	return false
}

func isExit(statement *ast.Node) bool {
	switch statement.Kind {
	case ast.KindReturnStatement, ast.KindThrowStatement, ast.KindBreakStatement, ast.KindContinueStatement:
		return true
	}
	return false
}

func isHoistedOrTypeOnly(statement *ast.Node) bool {
	// A top-level throw cannot prevent module linking. Removing an import or
	// export can drop side effects, change the module's shape or turn it into a script.
	if tsx.HasModifier(statement, ast.KindExportKeyword) {
		return true
	}
	switch statement.Kind {
	case ast.KindImportDeclaration, ast.KindImportEqualsDeclaration, ast.KindExportDeclaration, ast.KindExportAssignment:
		return true
	case ast.KindFunctionDeclaration, ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration, ast.KindEmptyStatement:
		return true
	case ast.KindVariableStatement:
	default:
		return false
	}
	list := statement.AsVariableStatement().DeclarationList
	if list.Flags&ast.NodeFlagsBlockScoped != 0 {
		return false
	}
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if tsx.Unreparse(declaration.Initializer()) != nil {
			return false
		}
	}
	return true
}

// isCaseClauseBreak: `case 1: return x; break;` is a common defensive habit that does no harm.
func isCaseClauseBreak(statement *ast.Node) bool {
	if statement.Kind != ast.KindBreakStatement || statement.AsBreakStatement().Label != nil {
		return false
	}
	parent := tsx.Parent(statement)
	return parent.Kind == ast.KindCaseClause || parent.Kind == ast.KindDefaultClause
}

// unreachableRun is the statements after the first exit of a list that still run code; nil when there are none.
func unreachableRun(statements []*ast.Node) []*ast.Node {
	exitIndex := slices.IndexFunc(statements, isExit)
	if exitIndex < 0 {
		return nil
	}
	var unreachable []*ast.Node
	for _, statement := range statements[exitIndex+1:] {
		if !isHoistedOrTypeOnly(statement) && !isCaseClauseBreak(statement) {
			unreachable = append(unreachable, statement)
		}
	}
	return unreachable
}

// deleteStatement removes the statement's whole line when nothing else shares it, so no blank indented line is left.
func deleteStatement(input sitefix.Input, text string, statement *ast.Node) sitefix.Edit {
	statementStart := start(input, statement)
	lineBegin := lineStart(text, statementStart)
	lineEnd := len(text)
	if newline := strings.IndexByte(text[statement.End():], '\n'); newline >= 0 {
		lineEnd = statement.End() + newline
	}
	if !isBlank(text[lineBegin:statementStart]) || !isBlank(text[statement.End():lineEnd]) {
		return sitefix.Edit{Start: statementStart, End: statement.End()}
	}
	return sitefix.Edit{Start: lineBegin, End: min(lineEnd+1, len(text))}
}

// declaresVar: a `var` is hoisted to the function, so deleting its declaration turns an earlier read from undefined
// into a ReferenceError.
func declaresVar(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if node.Kind == ast.KindVariableDeclarationList && node.Flags&ast.NodeFlagsBlockScoped == 0 {
		return true
	}
	return tsx.ForEachChildUntil(node, declaresVar)
}

func unreachableFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil {
		return nil
	}
	text := input.File.Text
	statement := fixkit.Ancestor(input.Node, func(candidate *ast.Node) bool {
		parent := tsx.Parent(candidate)
		return parent != nil && isContainer(parent) && slices.Contains(containerStatements(parent), candidate)
	})
	if statement == nil {
		return nil
	}
	run := unreachableRun(containerStatements(tsx.Parent(statement)))
	if len(run) == 0 || run[0] != statement || slices.ContainsFunc(run, declaresVar) {
		return nil
	}
	edits := make([]sitefix.Edit, len(run))
	for index, unreachable := range run {
		edits[index] = deleteStatement(input, text, unreachable)
	}
	return finished(edits, unreachableNote)
}

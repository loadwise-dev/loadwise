package maint

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

const maxSignatureLength = 100

var (
	typeScriptFile     = regexp.MustCompile(`(?i)\.[cm]?tsx?$`)
	leadingSpaceOrTabs = regexp.MustCompile(`^[ \t]+`)
)

// indentationStep is one indentation step, read from the statement and the line that opens its block.
func indentationStep(statement *ast.Node) (string, bool) {
	text := sourceOf(statement).Text()
	own := indentationAt(text, start(statement))
	outer := indentationAt(text, start(parent(statement)))
	if strings.HasPrefix(own, outer) && len(own) > len(outer) {
		return own[len(outer):], true
	}
	return "", false
}

// movedLines are the lines from first to the end of the statement re-indented to indentation; false when a line
// sits left of them.
func movedLines(statement *ast.Node, indentation string, first *ast.Node) ([]string, bool) {
	text := sourceOf(statement).Text()
	own := indentationAt(text, start(first))
	lines := strings.Split(slice(text, lineStart(text, start(first)), statement.End()), "\n")
	for _, line := range lines {
		if !blank(line) && !strings.HasPrefix(line, own) {
			return nil, false
		}
	}
	moved := make([]string, len(lines))
	for index, line := range lines {
		if blank(line) {
			moved[index] = leadingSpaceOrTabs.ReplaceAllString(line, "")
		} else {
			moved[index] = indentation + line[len(own):]
		}
	}
	return moved, true
}

// usesSemicolons: code written without semicolons gets none either.
func usesSemicolons(fn *ast.Node) bool {
	text := sourceOf(fn).Text()
	withSemicolon, without := 0, 0
	forOwnNodes(fn.Body(), func(node *ast.Node) bool {
		if node.Kind != ast.KindExpressionStatement && node.Kind != ast.KindVariableStatement {
			return true
		}
		if node.End() > 0 && text[node.End()-1] == ';' {
			withSemicolon++
		} else {
			without++
		}
		return true
	})
	return withSemicolon >= without
}

// helperDeclarationText preserves every body line and inserts two newlines before the
// header, one after it and one before the closing brace. A return or a joined hunk can
// only add lines. Reject impossible candidates before walking or type-checking them.
func fitsHelperDeclaration(statement *ast.Node) bool {
	const helperNewlines = 4
	lineCount := strings.Count(slice(sourceOf(statement).Text(), start(statement), statement.End()), "\n") + 1
	return lineCount >= minExtractedLines && lineCount+helperNewlines <= maxHunkLines
}

func isMovableStatement(statement *ast.Node) bool {
	return parent(statement).Kind == ast.KindBlock && fitsHelperDeclaration(statement) &&
		ownsLines(statement) && !hasMultilineLiteral(statement) && !leavesFunction(statement)
}

type helperSignature struct {
	name       string
	parameters []string
	step       string
}

type extractionPlan struct {
	statement  *ast.Node
	fn         *ast.Node
	file       *sitefix.File
	placement  placement
	flow       dataFlow
	typeScript bool
	signature  helperSignature
}

func helperSignatureOf(plan *extractionPlan, typeChecker *checker.Checker) (helperSignature, bool) {
	container, method := plan.placement.container, plan.placement.method
	step, ok := indentationStep(plan.statement)
	if !ok {
		return helperSignature{}, false
	}
	var name string
	if plan.flow.built != nil {
		name, ok = builderName(plan.flow.built.variable, plan.file.Source)
	} else {
		name, ok = helperName(plan.statement, plan.file.Source)
	}
	if !ok {
		return helperSignature{}, false
	}
	var parameters []string
	if plan.typeScript {
		parameters, ok = typedParameters(plan.flow.variables, plan.flow.returned, typeChecker, parent(container))
		if !ok {
			return helperSignature{}, false
		}
	} else {
		for _, variable := range plan.flow.variables {
			parameters = append(parameters, variable.symbol.Name)
		}
	}
	if method && ast.IsClassLike(parent(container)) && memberNameTaken(parent(container), name, typeChecker) {
		return helperSignature{}, false
	}
	return helperSignature{name: name, parameters: parameters, step: step}, true
}

// extractionPlan is everything the edits are built from; nil when the statement cannot move without changing
// behaviour.
func (r *run) extractionPlan(statement *ast.Node, fn *ast.Node, file *sitefix.File) *extractionPlan {
	if !isMovableStatement(statement) {
		return nil
	}
	receiver := receiverUse(statement)
	if receiver == receiverBlocked {
		return nil
	}
	place, ok := placementOf(statement, receiver == receiverThis)
	if !ok {
		return nil
	}
	text := file.Source.Text()
	container := place.container
	if !blank(slice(text, container.End(), lineEnd(text, container.End()))) {
		return nil
	}
	typeChecker := r.originalChecker(file.Source)
	if typeChecker == nil {
		panic("maint: no isolated program")
	}
	flow, ok := dataFlowOf(statement, container, typeChecker)
	if !ok {
		return nil
	}
	typeScript := typeScriptFile.MatchString(file.Source.FileName())
	var builtDeclaration *ast.Node
	if flow.built != nil {
		builtDeclaration = flow.built.variable.declaration
	}
	if typeScript && narrowingLost(statement, fn, typeChecker, flow.variables, builtDeclaration) {
		return nil
	}
	plan := &extractionPlan{statement: statement, fn: fn, file: file, placement: place, flow: flow, typeScript: typeScript}
	signature, ok := helperSignatureOf(plan, typeChecker)
	if !ok {
		return nil
	}
	plan.signature = signature
	return plan
}

// statementEnding is ";" or empty, matching the code; false when leaving it out would let the next line continue the
// inserted call.
func statementEnding(plan *extractionPlan) (string, bool) {
	if usesSemicolons(plan.fn) {
		return ";", true
	}
	// A leading TypeScript assertion such as <T>(value) can become a generic call.
	kind, _ := nextToken(plan.file.Source.Text(), plan.statement.End())
	switch kind {
	case ast.KindOpenParenToken, ast.KindOpenBracketToken, ast.KindTemplateHead, ast.KindNoSubstitutionTemplateLiteral,
		ast.KindPlusToken, ast.KindMinusToken, ast.KindPlusPlusToken, ast.KindMinusMinusToken,
		ast.KindSlashToken, ast.KindSlashEqualsToken, ast.KindLessThanToken:
		return "", false
	}
	return "", true
}

func methodKeyword(method bool, typeScript bool) string {
	if !method {
		return "function "
	}
	if typeScript {
		return "private "
	}
	return ""
}

// helperDeclarationText is the new function, to go after the enclosing member or top-level statement.
func helperDeclarationText(plan *extractionPlan, ending string) (string, bool) {
	method, container := plan.placement.method, plan.placement.container
	returned, built := plan.flow.returned, plan.flow.built
	signature := plan.signature
	text := plan.file.Source.Text()
	newline := newlineOf(text)
	outerIndentation := indentationAt(text, start(container))
	header := outerIndentation + methodKeyword(method, plan.typeScript) + signature.name + "(" + strings.Join(signature.parameters, ", ") + ") {"
	first := plan.statement
	if built != nil {
		declarationStatement := built.declarationStatement
		if !ownsLines(declarationStatement) || hasMultilineLiteral(declarationStatement) {
			return "", false
		}
		first = declarationStatement
	}
	body, ok := movedLines(plan.statement, outerIndentation+signature.step, first)
	if !ok || jskit.Length(header) > maxSignatureLength {
		return "", false
	}
	returnedName := ""
	if built != nil {
		returnedName = built.variable.symbol.Name
	} else if returned != nil {
		returnedName = returned.symbol.Name
	}
	returnLine := ""
	if returnedName != "" {
		returnLine = newline + outerIndentation + signature.step + "return " + returnedName + ending
	}
	return newline + newline + header + newline + strings.Join(body, "\n") + returnLine + newline + outerIndentation + "}", true
}

// callLineText is the line that replaces the statement with a call to the new function.
func callLineText(plan *extractionPlan, ending string) (string, bool) {
	indentation := indentationAt(plan.file.Source.Text(), start(plan.statement))
	callee := plan.signature.name
	if plan.placement.method {
		callee = "this." + callee
	}
	assignment := ""
	if plan.flow.built != nil {
		assignment = "const " + plan.flow.built.variable.symbol.Name + " = "
	} else if plan.flow.returned != nil {
		assignment = plan.flow.returned.symbol.Name + " = "
	}
	names := make([]string, len(plan.flow.variables))
	for index, variable := range plan.flow.variables {
		names[index] = variable.symbol.Name
	}
	call := assignment + callee + "(" + strings.Join(names, ", ") + ")" + ending
	if jskit.Length(indentation)+jskit.Length(call) > maxSignatureLength {
		return "", false
	}
	return indentation + call, true
}

func extractionEdits(plan *extractionPlan) ([]sitefix.Edit, bool) {
	ending, ok := statementEnding(plan)
	if !ok {
		return nil, false
	}
	declaration, ok := helperDeclarationText(plan, ending)
	if !ok {
		return nil, false
	}
	callLine, ok := callLineText(plan, ending)
	if !ok {
		return nil, false
	}
	first := plan.statement
	if plan.flow.built != nil {
		first = plan.flow.built.declarationStatement
	}
	text := plan.file.Source.Text()
	editStart := lineStart(text, start(first))
	containerEnd := plan.placement.container.End()
	return []sitefix.Edit{
		{Start: editStart, End: plan.statement.End(), NewText: callLine},
		{Start: containerEnd, End: containerEnd, NewText: declaration},
	}, true
}

// extractionDraft is the edits that move the statement into a named function, with the type check left to run once
// the edits are wanted.
type extractionDraft struct {
	name       string
	edits      []sitefix.Edit
	typeChecks func() bool
}

func (r *run) extractionDraft(statement *ast.Node, fn *ast.Node, file *sitefix.File) *extractionDraft {
	plan := r.extractionPlan(statement, fn, file)
	if plan == nil {
		return nil
	}
	edits, ok := extractionEdits(plan)
	if !ok || !fitsHunks(file.Source, edits) {
		return nil
	}
	typeChecks := func() bool {
		return !plan.typeScript || r.typeChecksAsBefore(file, sitefix.ApplyEdits(file.Source.Text(), edits))
	}
	return &extractionDraft{name: plan.signature.name, edits: edits, typeChecks: typeChecks}
}

// extractionEdit is extractionDraft with the type check run.
func (r *run) extractionEdit(statement *ast.Node, fn *ast.Node, file *sitefix.File) *extractionDraft {
	draft := r.extractionDraft(statement, fn, file)
	if draft != nil && draft.typeChecks() {
		return draft
	}
	return nil
}

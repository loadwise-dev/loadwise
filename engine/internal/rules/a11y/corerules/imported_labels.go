package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A page script often leaves its labelling loop in a module of its own, as in `import {labelPage} from './shared.js'`.
// The loop counts only when the page script calls the function that holds it as the page loads.

// addImportedKeyedAttributes adds the attributes whose labelling loop an imported function runs for this page script.
func addImportedKeyedAttributes(context *RuleContext, script *pageScript, names map[string]bool) {
	if context.FileSystem == nil || script.path == "" || script.root == nil {
		return
	}
	// What a script does at once, above some element, misses that element.
	atOnce := !slices.ContainsFunc(template.WalkElements(context.Document.Roots), func(element *template.MarkupElement) bool {
		return element.TagName != "script" && script.runsBefore(element)
	})
	for _, statement := range script.root.Statements() {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		specifier, imports := namedImports(statement)
		if !strings.HasPrefix(specifier, ".") {
			continue
		}
		var called []string
		for local, exported := range imports {
			if script.calledOnLoad(local, atOnce) {
				called = append(called, exported)
			}
		}
		if len(called) == 0 {
			continue
		}
		module := readPageScript(context.FileSystem, resolveModule(context.FileSystem, script.path, "", specifier))
		if module == nil {
			continue
		}
		for _, name := range called {
			module.addLabelsOf(name, names)
		}
	}
}

// namedImports maps each local name of an import declaration to the name the module exports.
func namedImports(statement *ast.Node) (specifier string, imports map[string]string) {
	declaration := statement.AsImportDeclaration()
	if declaration.ImportClause == nil {
		return "", nil
	}
	bindings := declaration.ImportClause.AsImportClause().NamedBindings
	if bindings == nil || !ast.IsNamedImports(bindings) {
		return "", nil
	}
	imports = map[string]string{}
	for _, element := range bindings.Elements() {
		exported := element.Name()
		if original := element.AsImportSpecifier().PropertyName; original != nil {
			exported = original
		}
		imports[element.Name().Text()] = exported.Text()
	}
	return literalText(declaration.ModuleSpecifier), imports
}

// calledOnLoad is true when the script calls the imported name, without a condition, as the page loads. A call outside
// every function counts only with atOnce.
func (script *pageScript) calledOnLoad(name string, atOnce bool) bool {
	reading := script.read()
	// The label of an earlier question would excuse a condition that has nothing to do with this call.
	reading.label = nil
	if reading.bindings[name] > 0 || reading.reassigned[name] {
		return false
	}
	return slices.ContainsFunc(reading.helpers.calls, func(call *ast.Node) bool {
		return call.AsCallExpression().Expression.Text() == name && !reading.underCondition(call) &&
			(atOnce || ast.FindAncestor(call, ast.IsFunctionLike) != nil) && reading.runsOnLoad(call, map[*ast.Node]bool{})
	})
}

// underCondition is true when a run of the enclosing function can pass the call by.
func (reading *scriptReading) underCondition(call *ast.Node) bool {
	node := call
	for ; node.Parent != nil && !ast.IsFunctionLike(node.Parent); node = node.Parent {
		switch parent := node.Parent; parent.Kind {
		case ast.KindIfStatement, ast.KindConditionalExpression, ast.KindCaseClause, ast.KindDefaultClause,
			ast.KindCatchClause, ast.KindForStatement, ast.KindForInStatement, ast.KindForOfStatement, ast.KindWhileStatement:
			return true
		case ast.KindBinaryExpression:
			switch parent.AsBinaryExpression().OperatorToken.Kind {
			case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken:
				return true
			}
		}
	}
	// The default of a parameter is evaluated only when the caller leaves it out.
	return ast.IsParameterDeclaration(node) || node.Parent != nil && ast.IsBlock(node) && reading.exitsBeforeCall(node, call.Pos())
}

// exitsBeforeCall is true for a return above the position, other than one that yields to a newer run of the function.
func (reading *scriptReading) exitsBeforeCall(body *ast.Node, position int) bool {
	counters := reading.runCounters(body)
	return slices.ContainsFunc(body.Statements(), func(statement *ast.Node) bool {
		if statement.Pos() >= position || ast.IsFunctionDeclaration(statement) || yieldsToNewerRun(statement, counters) {
			return false
		}
		return statement.Kind == ast.KindReturnStatement || returnsBefore(statement, position)
	})
}

// runCounters maps each `const current = ++revision` of the body to the counter it was taken from. A counter that other
// code touches may be raised to cancel the run, with no newer one to follow.
func (reading *scriptReading) runCounters(body *ast.Node) map[string]string {
	counters := map[string]string{}
	for _, statement := range body.Statements() {
		if statement.Kind != ast.KindVariableStatement {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			initial := declaration.AsVariableDeclaration().Initializer
			if initial == nil || initial.Kind != ast.KindPrefixUnaryExpression || !ast.IsIdentifier(declaration.Name()) {
				continue
			}
			increment := initial.AsPrefixUnaryExpression()
			if increment.Operator == ast.KindPlusPlusToken && ast.IsIdentifier(increment.Operand) &&
				reading.usedOnlyWithin(body, increment.Operand.Text()) {
				counters[declaration.Name().Text()] = increment.Operand.Text()
			}
		}
	}
	return counters
}

// yieldsToNewerRun reads `if (current !== revision) return;`: the run that raised the counter goes on instead.
func yieldsToNewerRun(statement *ast.Node, counters map[string]string) bool {
	if statement.Kind != ast.KindIfStatement {
		return false
	}
	guard := statement.AsIfStatement()
	if guard.ElseStatement != nil || guard.ThenStatement.Kind != ast.KindReturnStatement || !ast.IsBinaryExpression(guard.Expression) {
		return false
	}
	comparison := guard.Expression.AsBinaryExpression()
	return comparison.OperatorToken.Kind == ast.KindExclamationEqualsEqualsToken && ast.IsIdentifier(comparison.Left) &&
		ast.IsIdentifier(comparison.Right) && counters[comparison.Left.Text()] == comparison.Right.Text()
}

// usedOnlyWithin is true when nothing outside the body mentions the name, apart from its declaration.
func (reading *scriptReading) usedOnlyWithin(body *ast.Node, name string) bool {
	return !slices.ContainsFunc(reading.mentions[name], func(mention *ast.Node) bool {
		declared := ast.IsVariableDeclaration(mention.Parent) && mention.Parent.Name() == mention
		return !declared && (mention.Pos() < body.Pos() || mention.End() > body.End())
	})
}

// addLabelsOf adds the attributes that every call of the exported function labels across the whole page.
func (module *pageScript) addLabelsOf(name string, names map[string]bool) {
	if !quotedKeyedSelector.MatchString(module.source) {
		return
	}
	// A `document` of the module's own is that of a frame or another window.
	if reading := module.read(); reading.bindings["document"] > 0 || reading.reassigned["document"] {
		return
	}
	for _, statement := range module.root.Statements() {
		if !ast.IsFunctionDeclaration(statement) || !ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) ||
			statement.Name() == nil || statement.Name().Text() != name || statement.Body() == nil {
			continue
		}
		body := statement.Body()
		addKeyedLoops(body, names, true, func(selection *ast.Node, loop elementLoop) bool {
			return searchesPage(selection) && loop.alwaysRunsIn(body)
		})
	}
}

// searchesPage is false for a search below one element, such as `dialog.querySelectorAll('[key]')`.
func searchesPage(selection *ast.Node) bool {
	callee := selection.AsCallExpression().Expression
	return ast.IsIdentifier(callee) ||
		ast.IsPropertyAccessExpression(callee) && isPageObject(callee.AsPropertyAccessExpression().Expression)
}

// alwaysRunsIn is true when the loop is a statement of the function body itself, with no return above it. Deeper down
// it may stand under a condition or in a callback that waits for the visitor.
func (loop elementLoop) alwaysRunsIn(body *ast.Node) bool {
	statement := loop.body.Parent
	if ast.IsFunctionLike(statement) {
		// The callback of `elements.forEach(callback)`.
		statement = statement.Parent.Parent
	}
	return statement.Parent == body && (statement.Kind == ast.KindForOfStatement || statement.Kind == ast.KindExpressionStatement) &&
		!returnsBefore(body, statement.Pos())
}

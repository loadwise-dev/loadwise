// Frontend render-cost rules that read the shape of a component rather than one call:
// - react-component-defined-in-component
// - angular-ngfor-missing-trackby
package frontendfrontend

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/jsxruntime"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// functionNode is a FunctionDeclaration, ArrowFunction or FunctionExpression.
type functionNode = *ast.Node

var componentName = jsre.MustCompile(`^[A-Z]`, "")

// `*ngFor="let item of items; trackBy: byId"`, in either quote style; the expression never contains its own quote.
var ngForAttribute = jsre.MustCompile(`^\*ngFor\s*=\s*(?:"([^"]*)"|'([^']*)')`, "")

// Only an array of string and number literals keeps its identities; objects, calls and spreads do not.
const literalItem = `(?:'[^']*'|"[^"]*"|-?\d+(?:\.\d+)?)`

var staticArraySource = jsre.MustCompile(
	`\bof\s+\[\s*(?:`+literalItem+`\s*(?:,\s*`+literalItem+`\s*)*)?\](?:\s+as\s+[\w$]+)?\s*(?:;|$)`, "")

// A `trackBy` binding in the microsyntax (`trackBy: fn` or `trackBy fn`), not a property or a `let` or `as` local of
// that name, though one after a member named `as` is still a binding. String literals are blanked before matching.
var trackByMicrosyntax = jsre.MustCompile(`(?<![.\w$])(?:(let|as)\s+)?trackBy(?=\s*:|\s+[\w$])`, "g")

var QUOTED_TEXT = jsre.MustCompile("'(?:\\\\[\\s\\S]|[^'\\\\])*'|\"(?:\\\\[\\s\\S]|[^\"\\\\])*\"|`(?:\\\\[\\s\\S]|[^`\\\\])*`", "g")

var CONTROL_CHARACTERS = jsre.MustCompile(`\p{Cc}`, "gu")

var reactComponentWrappers = jskit.NewSet("memo", "forwardRef")

var htmlFile = jsre.MustCompile(`\.html?$`, "i")

// --- React: component defined inside a component
// ------------------------------------------------------------------------------

// IsFunctionNode: a FunctionDeclaration, ArrowFunction or FunctionExpression.
func IsFunctionNode(node *ast.Node) bool {
	return ast.IsFunctionDeclaration(node) || ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)
}

// The function declaration itself, or the variable it initialises: the node the checker reports as
// the declaration of the component's name. Nil where the TS returns undefined.
func declarationOf(fn functionNode, typeChecker *checker.Checker) *ast.Node {
	if ast.IsFunctionDeclaration(fn) {
		if fn.Name() != nil {
			return fn
		}
		return nil
	}
	parent := tsx.Parent(fn)
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == fn {
		return parent
	}
	return wrappingVariable(fn, typeChecker)
}

// declaredName returns ok=false where the TS returns undefined.
func declaredName(fn functionNode, typeChecker *checker.Checker) (name string, ok bool) {
	if ast.IsFunctionDeclaration(fn) {
		if fn.Name() == nil {
			return "", false
		}
		return fn.Name().Text(), true
	}
	parent := tsx.Parent(fn)
	var variable *ast.Node
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == fn {
		variable = parent
	} else {
		variable = wrappingVariable(fn, typeChecker)
	}
	if variable != nil && ast.IsIdentifier(variable.Name()) {
		return variable.Name().Text(), true
	}
	return "", false
}

func isDefaultReactDestructure(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsBindingElement(declaration) ||
		declaration.AsBindingElement().DotDotDotToken != nil ||
		tsx.Unreparse(declaration.Initializer()) != nil ||
		!ast.IsObjectBindingPattern(declaration.Parent) {
		return false
	}
	variable := declaration.Parent.Parent
	if !ast.IsVariableDeclaration(variable) ||
		!ast.IsVariableDeclarationList(variable.Parent) ||
		!coresyntaxast.HasBitFlag(variable.Parent.Flags, ast.NodeFlagsConst) ||
		tsx.Unreparse(variable.Initializer()) == nil {
		return false
	}
	owner := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(tsx.Unreparse(variable.Initializer())), typeChecker, nil)
	memberName := declaration.PropertyName()
	if memberName == nil {
		memberName = identifier
	}
	member, hasMember := coresyntaxast.StaticPropertyName(memberName, nil)
	return owner != nil &&
		owner.Exported != nil && *owner.Exported == "default" &&
		slices.Contains(collections.REACT_MODULES, owner.Module) &&
		hasMember && member != "" &&
		reactComponentWrappers.Has(member)
}

// Match wrappers by their React binding, including aliases and the UMD global.
func isComponentWrapper(callee *ast.Node, typeChecker *checker.Checker) bool {
	imported, hasImported := collections.ImportedName(callee, typeChecker, collections.REACT_MODULES)
	if hasImported && imported != "" {
		return reactComponentWrappers.Has(imported)
	}
	target := sharedmisc.UnwrapExpression(callee)
	if ast.IsIdentifier(target) {
		binding := coresyntaxast.ResolveImportedBinding(target, typeChecker, nil)
		if binding == nil {
			return isDefaultReactDestructure(target, typeChecker)
		}
		return binding.Exported != nil && *binding.Exported != "" &&
			slices.Contains(collections.REACT_MODULES, binding.Module) &&
			reactComponentWrappers.Has(*binding.Exported)
	}
	return ast.IsPropertyAccessExpression(target) &&
		reactComponentWrappers.Has(target.Name().Text()) &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(target.Expression())), "React", typeChecker)
}

// The variable initialised with `memo(fn)` or `forwardRef(fn)`; React documents both as returning a new component.
// Nil where the TS returns undefined.
func wrappingVariable(fn functionNode, typeChecker *checker.Checker) *ast.Node {
	wrapper := tsx.Parent(fn)
	if !ast.IsCallExpression(wrapper) {
		return nil
	}
	wrapperArguments := tsx.Arguments(wrapper)
	if len(wrapperArguments) == 0 || tsx.Unreparse(wrapperArguments[0]) != fn {
		return nil
	}
	if !isComponentWrapper(tsx.Unreparse(wrapper.Expression()), typeChecker) {
		return nil
	}
	variable := tsx.Parent(wrapper)
	if ast.IsVariableDeclaration(variable) && tsx.Unreparse(variable.Initializer()) == wrapper {
		return variable
	}
	return nil
}

func isJsx(expression *ast.Node, typeChecker *checker.Checker) bool {
	target := sharedmisc.UnwrapExpression(expression)
	if ast.IsJsxElement(target) || ast.IsJsxSelfClosingElement(target) || ast.IsJsxFragment(target) {
		return true
	}
	if ast.IsConditionalExpression(target) {
		conditional := target.AsConditionalExpression()
		return isJsx(conditional.WhenTrue, typeChecker) || isJsx(conditional.WhenFalse, typeChecker)
	}
	if ast.IsArrayLiteralExpression(target) {
		return slices.ContainsFunc(target.Elements(), func(element *ast.Node) bool { return isJsx(element, typeChecker) })
	}
	// `items.map(() => <Row />)`: a callback argument that itself returns JSX.
	if ast.IsCallExpression(target) {
		return slices.ContainsFunc(tsx.Arguments(target), func(argument *ast.Node) bool {
			callback := tsx.Unreparse(argument)
			return IsFunctionNode(callback) && returnsJsx(callback, typeChecker)
		})
	}
	if !ast.IsBinaryExpression(target) {
		return false
	}
	binaryExpression := target.AsBinaryExpression()
	operator := binaryExpression.OperatorToken.Kind
	if operator == ast.KindAmpersandAmpersandToken {
		return isJsx(binaryExpression.Right, typeChecker)
	}
	return (operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken) &&
		(isJsx(binaryExpression.Left, typeChecker) || isJsx(binaryExpression.Right, typeChecker))
}

func isInertStatement(statement *ast.Node) bool {
	if statement.Kind == ast.KindEmptyStatement {
		return true
	}
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	expression := sharedmisc.UnwrapExpression(statement.Expression())
	return ast.IsVoidExpression(expression) && ast.IsNumericLiteral(sharedmisc.UnwrapExpression(expression.Expression()))
}

func clearsReturnedLocal(returned *ast.Node, statement *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(statement)
	if !ast.IsBlock(parent) {
		return false
	}
	statements := tsx.Statements(parent)
	previousIndex := slices.Index(statements, statement) - 1
	for previousIndex >= 0 && isInertStatement(statements[previousIndex]) {
		previousIndex--
	}
	if previousIndex < 0 {
		return false
	}
	preceding := statements[previousIndex]
	if !ast.IsExpressionStatement(preceding) {
		return false
	}
	assignment := sharedmisc.UnwrapExpression(preceding.Expression())
	if !ast.IsBinaryExpression(assignment) ||
		assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		!ast.IsIdentifier(assignment.AsBinaryExpression().Left) ||
		assignment.AsBinaryExpression().Left.Text() != returned.Text() {
		return false
	}
	value := sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Right)
	if value.Kind != ast.KindNullKeyword && !coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(assignment.AsBinaryExpression().Left)
	return symbol != nil && slices.Contains(symbol.Declarations, declaration)
}

func returnsJsx(fn functionNode, typeChecker *checker.Checker) bool {
	body := fn.Body()
	if body == nil {
		return false
	}
	if !ast.IsBlock(body) {
		return isJsx(body, typeChecker)
	}
	// `const content = <Row />; return content;`, matched by binding so that a shadowing block local or
	// parameter of the same name does not count.
	jsxLocals := map[*ast.Node]bool{}
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if !ast.IsVariableDeclaration(node) {
			return
		}
		initializer := tsx.Unreparse(node.Initializer())
		if initializer != nil && isJsx(initializer, typeChecker) {
			jsxLocals[node] = true
		}
	})
	found := false
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if found || !ast.IsReturnStatement(node) || node.Expression() == nil {
			return
		}
		returned := sharedmisc.UnwrapExpression(node.Expression())
		if isJsx(returned, typeChecker) {
			found = true
			return
		}
		if !ast.IsIdentifier(returned) {
			found = false
			return
		}
		symbol := typeChecker.GetSymbolAtLocation(returned)
		found = symbol != nil && slices.ContainsFunc(symbol.Declarations, func(declaration *ast.Node) bool {
			return jsxLocals[declaration] && !clearsReturnedLocal(returned, node, declaration, typeChecker)
		})
	})
	return found
}

// `function Row() {}`, `const Row = () => ...`, `const Row = memo(() => ...)` / `forwardRef(...)`.
func isComponent(fn functionNode, typeChecker *checker.Checker) bool {
	name, ok := declaredName(fn, typeChecker)
	return ok && componentName.Test(name)
}

// Only the nearest function counts: a component declared inside a callback of the outer component
// is not matched, which keeps render-prop shapes out. Nil where the TS returns undefined.
func enclosingFunction(node *ast.Node) functionNode {
	current := tsx.Parent(node)
	for current != nil && !ast.IsSourceFile(current) {
		if IsFunctionNode(current) {
			return current
		}
		if ast.IsClassLike(current) {
			return nil
		}
		current = tsx.Parent(current)
	}
	return nil
}

// declaredIdentifier returns nil where the TS returns undefined.
func declaredIdentifier(declaration *ast.Node) *ast.Node {
	if declaration == nil || !(ast.IsFunctionDeclaration(declaration) || ast.IsVariableDeclaration(declaration)) {
		return nil
	}
	if declaration.Name() != nil && ast.IsIdentifier(declaration.Name()) {
		return declaration.Name()
	}
	return nil
}

func referencedDeclarations(identifier *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	parent := tsx.Parent(identifier)
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil {
		return nil
	}
	return symbol.Declarations
}

// A memo or forwardRef callback renders JSX, but the call itself returns a
// component definition. Require a single return and an immutable local binding.
func returnsComponentDefinition(outer functionNode, typeChecker *checker.Checker) bool {
	if !ast.IsFunctionDeclaration(outer) || !ast.IsSourceFile(outer.Parent) || outer.Body() == nil {
		return false
	}
	statements := tsx.Statements(outer.Body())
	if len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil {
		return false
	}
	result := sharedmisc.UnwrapExpression(last.Expression())
	if ast.IsIdentifier(result) {
		declarations := referencedDeclarations(result, typeChecker)
		if len(declarations) != 1 || !ast.IsVariableDeclaration(declarations[0]) {
			return false
		}
		local := declarations[0]
		if !coresyntaxast.IsConstDeclaration(local) || local.Initializer() == nil || enclosingFunction(local) != outer {
			return false
		}
		result = sharedmisc.UnwrapExpression(local.Initializer())
	}
	if !ast.IsCallExpression(result) || !isComponentWrapper(result.Expression(), typeChecker) {
		return false
	}
	single := true
	collections.WalkSkippingFunctions(outer.Body(), func(node *ast.Node) {
		if ast.IsReturnStatement(node) && node != last {
			single = false
		}
	})
	return single
}

// A top-level const invocation or dependency registration supplies a component
// outside render. Other uses could still recreate it on every render.
func stableFactoryUses(outer functionNode, typeChecker *checker.Checker) bool {
	name := outer.Name()
	stable, uncertain := false, false
	collections.WalkAll(outer.Parent, func(node *ast.Node) {
		if uncertain || node == name || !ast.IsIdentifier(node) || node.Text() != name.Text() ||
			!slices.Contains(referencedDeclarations(node, typeChecker), outer) {
			return
		}
		parent := node.Parent
		if ast.IsExportAssignment(parent) {
			return
		}
		if ast.IsCallExpression(parent) && parent.Expression() == node {
			local := parent.Parent
			if ast.IsVariableDeclaration(local) && local.Initializer() == parent && coresyntaxast.IsConstDeclaration(local) &&
				ast.IsVariableStatement(local.Parent.Parent) && ast.IsSourceFile(local.Parent.Parent.Parent) {
				stable = true
				return
			}
		}
		if ast.IsPropertyAccessExpression(parent) && parent.Expression() == node && parent.Name().Text() == "deps" &&
			ast.IsBinaryExpression(parent.Parent) {
			assignment := parent.Parent.AsBinaryExpression()
			statement := parent.Parent.Parent
			if assignment.Left == parent && assignment.OperatorToken.Kind == ast.KindEqualsToken &&
				ast.IsExpressionStatement(statement) && ast.IsSourceFile(statement.Parent) &&
				ast.IsArrayLiteralExpression(assignment.Right) && len(assignment.Right.Elements()) > 0 {
				stable = true
				return
			}
		}
		uncertain = true
	})
	return stable && !uncertain
}

// localComponent is the `{ fn, name }` entry of localsByDeclaration.
type localComponent struct {
	fn   functionNode
	name *ast.Node
}

func reactMemoCall(call *ast.Node, typeChecker *checker.Checker) bool {
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) != 2 || !ast.IsArrayLiteralExpression(args[1]) {
		return false
	}
	name, ok := collections.ImportedName(call.Expression(), typeChecker, collections.REACT_MODULES)
	return ok && name == "useMemo"
}

// Only props and already memoized locals are candidates for stable dependencies.
func memoInput(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	declarations := referencedDeclarations(node, typeChecker)
	if len(declarations) != 1 {
		return false
	}
	declaration := declarations[0]
	if ast.IsBindingElement(declaration) && declaration.Initializer() == nil && declaration.AsBindingElement().DotDotDotToken == nil {
		declaration = tsx.Parent(tsx.Parent(declaration))
	}
	return (ast.IsParameterDeclaration(declaration) && declaration.AsParameterDeclaration().DotDotDotToken == nil && declaration.Initializer() == nil) ||
		(ast.IsVariableDeclaration(declaration) && reactMemoCall(declaration.Initializer(), typeChecker))
}

// projectComponents finds the declarations behind a tag. A package's own components are left out because
// their declaration files do not show whether they hold state.
func projectComponents(tag *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var components []*ast.Node
	for _, declaration := range referencedDeclarations(tag, typeChecker) {
		if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) {
			target := typeChecker.GetAliasedSymbol(declaration.Symbol())
			if target == nil {
				continue
			}
			components = append(components, target.Declarations...)
			continue
		}
		components = append(components, declaration)
	}
	return slices.DeleteFunc(components, func(component *ast.Node) bool {
		return ast.GetSourceFileOfNode(component).IsDeclarationFile
	})
}

func mayKeepLocalState(component *ast.Node, typeChecker *checker.Checker) bool {
	if component.Body() == nil {
		return true
	}
	stateful := false
	visited := map[*ast.Node]bool{component: true}
	pending := []*ast.Node{component.Body()}
	for len(pending) > 0 && !stateful {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		collections.WalkAll(current, func(node *ast.Node) {
			if ast.IsCallExpression(node) || ast.IsClassLike(node) {
				stateful = true
			}
			if !ast.IsJsxOpeningElement(node) && !ast.IsJsxSelfClosingElement(node) || !ast.IsIdentifier(node.TagName()) {
				return
			}
			stateful = stateful || collections.IsFormControl(node.TagName().Text())
			for _, child := range projectComponents(node.TagName(), typeChecker) {
				if !visited[child] {
					visited[child] = true
					pending = append(pending, child)
				}
			}
		})
	}
	return stateful
}

// useMemo reuses the element itself. Changing dependencies can still reset hooks or form controls.
func memoizedElement(tag, component *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsJsxSelfClosingElement(tag) {
		return false
	}
	parent := tsx.Parent(tag)
	if !ast.IsReturnStatement(parent) && !ast.IsArrowFunction(parent) {
		return false
	}
	callback := enclosingFunction(tag)
	if callback == nil || !reactMemoCall(tsx.Parent(callback), typeChecker) {
		return false
	}
	args := tsx.Arguments(tsx.Parent(callback))
	if args[0] != callback {
		return false
	}
	for _, dependency := range args[1].Elements() {
		if !memoInput(dependency, typeChecker) {
			return false
		}
	}
	return !mayKeepLocalState(component, typeChecker)
}

func collectRenderedComponents(outer functionNode, typeChecker *checker.Checker) map[*ast.Node]bool {
	rendered := map[*ast.Node]bool{}
	if !isComponent(outer, typeChecker) || !returnsJsx(outer, typeChecker) {
		return rendered
	}
	if returnsComponentDefinition(outer, typeChecker) && stableFactoryUses(outer, typeChecker) {
		return rendered
	}

	localsByDeclaration := map[*ast.Node]localComponent{}
	namedFunctions := map[*ast.Node]bool{}
	localNames := map[string]bool{}
	collections.WalkAll(outer, func(node *ast.Node) {
		if node == outer || !IsFunctionNode(node) {
			return
		}
		declaration := declarationOf(node, typeChecker)
		name := declaredIdentifier(declaration)
		if declaration == nil || name == nil {
			return
		}
		localsByDeclaration[declaration] = localComponent{fn: node, name: name}
		namedFunctions[node] = true
		localNames[name.Text()] = true
	})

	// Start at the outer scope and visit named locals only when a reached node references their binding.
	// Anonymous callbacks remain part of their containing render or call expression.
	pending := []functionNode{outer}
	queued := map[*ast.Node]bool{outer: true}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if IsFunctionNode(node) && namedFunctions[node] {
			return
		}
		if ast.IsIdentifier(node) && localNames[node.Text()] {
			parent := tsx.Parent(node)
			rendersTag := (ast.IsJsxOpeningElement(parent) || ast.IsJsxSelfClosingElement(parent)) && parent.TagName() == node
			for _, declaration := range referencedDeclarations(node, typeChecker) {
				binding, known := localsByDeclaration[declaration]
				if !known || binding.name.Text() != node.Text() || binding.name == node {
					continue
				}
				if rendersTag && !memoizedElement(parent, binding.fn, typeChecker) {
					rendered[declaration] = true
				}
				if !queued[binding.fn] {
					queued[binding.fn] = true
					pending = append(pending, binding.fn)
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	for len(pending) > 0 {
		scope := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		tsx.ForEachChild(scope, visit)
	}
	return rendered
}

// Each analyzer context belongs to one file. Reuse the binding and render walks for sibling components.
var renderedByContext = rule.NewKey[map[*ast.Node]map[*ast.Node]bool]("frontendfrontend.renderedByContext")

func renderedComponents(outer functionNode, context *rule.Context) map[*ast.Node]bool {
	byOuter := renderedByContext.InFile(context, func() map[*ast.Node]map[*ast.Node]bool {
		return map[*ast.Node]map[*ast.Node]bool{}
	})
	rendered, known := byOuter[outer]
	if !known {
		rendered = collectRenderedComponents(outer, context.Checker)
		byOuter[outer] = rendered
	}
	return rendered
}

// A function with the `'widget'` directive is serialized and run on its own by the widget host, so everything it
// renders has to live inside it, and nothing is remounted between renders.
func runsAsWidget(function functionNode) bool {
	for current := function; current != nil; current = enclosingFunction(current) {
		body := current.Body()
		if body == nil || !ast.IsBlock(body) {
			continue
		}
		for _, statement := range tsx.Statements(body) {
			if !ast.IsExpressionStatement(statement) || !ast.IsStringLiteral(statement.Expression()) {
				break
			}
			if statement.Expression().Text() == "widget" {
				return true
			}
		}
	}
	return false
}

// Solid tracks reactive expressions without rerunning the parent. A library
// import alone does not identify the JSX runtime, and mixed files are ambiguous.
func usesSolidJSX(file *ast.SourceFile, options *core.CompilerOptions) bool {
	if options == nil || ast.GetJSXImplicitImportBase(options, file) != "solid-js" {
		return false
	}
	for _, specifier := range file.Imports() {
		module, _, _ := strings.Cut(specifier.Text(), "/")
		switch module {
		case "react", "react-dom", "react-native", "preact":
			return false
		}
	}
	return true
}

func CheckComponentInComponent(fn *ast.Node, context *rule.Context) {
	typeChecker := context.Checker
	name, hasName := declaredName(fn, typeChecker)
	declaration := declarationOf(fn, typeChecker)
	if !hasName || name == "" || declaration == nil || !componentName.Test(name) {
		return
	}
	outer := enclosingFunction(fn)
	if outer == nil || !renderedComponents(outer, context)[declaration] || runsAsWidget(outer) {
		return
	}
	if context.Program != nil && usesSolidJSX(context.File, context.Program.Options) {
		return
	}
	owner := declarationOf(outer, typeChecker)
	reason := ""
	if owner != nil && (ast.IsVariableDeclaration(owner) || ast.IsFunctionDeclaration(owner)) {
		reason, _ = collections.StaticEmailReason(owner, context)
	}
	if reason == "" {
		reason = serverOnlyReason(outer, context)
	}
	if reason == "" {
		reason = vueSetupReason(outer)
	}
	if reason == "" {
		project := ""
		if context.Program != nil && context.Program.Options != nil {
			project = context.Program.Options.JsxImportSource
		}
		reason = jsxruntime.ForeignReason(context, project)
		if reason == "" {
			reason = jsxruntime.Vue2Reason(context, project)
		}
	}
	if reason == "" {
		reason = firstRenderReason(declaration, outer, typeChecker)
	}
	if reason == "" {
		reason = decorativeMarkerReason(fn, typeChecker)
	}
	context.Report(
		declaration,
		"react-component-defined-in-component",
		"`"+name+"` is a component declared inside another component and rendered as `<"+name+" />`. In an interactive tree, React remounts this subtree on each render, losing state and DOM. Move it to module scope and pass what it needs as props.",
		reason,
		nil,
	)
}

// --- Angular: *ngFor without trackBy
// ------------------------------------------------------------------------------

// Interpolated parts of a template literal cannot hide an `*ngFor` attribute, so they are dropped.
// StringValueOf returns ok=false where the TS returns undefined.
func StringValueOf(initializer *ast.Node) (value string, ok bool) {
	target := sharedmisc.UnwrapExpression(initializer)
	if ast.IsStringLiteralLike(target) {
		return target.Text(), true
	}
	if ast.IsTemplateExpression(target) {
		template := target.AsTemplateExpression()
		parts := []string{template.Head.Text()}
		for _, span := range template.TemplateSpans.Nodes {
			parts = append(parts, span.AsTemplateSpan().Literal.Text())
		}
		return strings.Join(parts, " "), true
	}
	return "", false
}

// parenthesizedClause is the sticky `/\s*trackBy\s+\(/y` at `position`.
func parenthesizedClause(text string, position int) bool {
	start := skipWhitespace(text, position)
	if !strings.HasPrefix(text[start:], "trackBy") {
		return false
	}
	afterName := start + len("trackBy")
	open := skipWhitespace(text, afterName)
	return open > afterName && open < len(text) && text[open] == '('
}

func hasTrackByBinding(expression string) bool {
	unquoted := QUOTED_TEXT.Replace(expression, func(match *jsre.Match) string { return "''" })
	if !strings.Contains(unquoted, "trackBy") {
		return false
	}
	for _, match := range trackByMicrosyntax.All(unquoted) {
		if _, isLocal := match.Group(1); !isLocal {
			return true
		}
	}

	// Only an explicit top-level separator makes `trackBy (...)` a clause rather than a function call.
	depth := 0
	for index := 0; index < len(unquoted); index++ {
		delimiter := unquoted[index]
		switch delimiter {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',', ';':
			if depth == 0 && parenthesizedClause(unquoted, index+1) {
				return true
			}
		}
	}
	return false
}

// The `*ngFor` expressions that name no trackBy. A loop over a literal array never reorders, so it
// costs nothing.
func untrackedLoops(text string) ([]string, *template.MarkupDocument) {
	if !strings.Contains(text, "*ngFor") {
		return nil, nil
	}
	loops := []string{}
	// The normalized tree drops structural directives. Read the original attribute
	// span so text examples and values of other attributes never become loops.
	observe := func(name string, start, end int, _ string) {
		if name != "*ngFor" {
			return
		}
		match := ngForAttribute.Exec(text[start:end])
		if match == nil {
			return
		}
		expression, hasDouble := match.Group(1)
		if !hasDouble {
			expression, _ = match.Group(2)
		}
		if !hasTrackByBinding(expression) && !staticArraySource.Test(expression) {
			loops = append(loops, jskit.Trim(expression))
		}
	}
	document := template.TemplateDocument("", text, template.DialectAngular, &template.TemplateDocumentOptions{
		Observers: &template.TemplateObservers{Attribute: observe},
	})
	return loops, document
}

// MetadataProperty returns nil where the TS returns undefined.
func MetadataProperty(metadata *ast.Node, name string) *ast.Node {
	property, _ := coresyntaxast.EffectiveProperty(metadata, name, nil, 0)
	if property != nil && ast.IsPropertyAssignment(property) {
		return property
	}
	return nil
}

// isAbsoluteInEitherFlavor is `path.isAbsolute(url) || path.win32.isAbsolute(url)`.
func isAbsoluteInEitherFlavor(url string) bool {
	if strings.HasPrefix(url, "/") || strings.HasPrefix(url, `\`) {
		return true
	}
	if len(url) >= 3 && url[1] == ':' && (url[2] == '/' || url[2] == '\\') {
		letter := url[0]
		return (letter >= 'a' && letter <= 'z') || (letter >= 'A' && letter <= 'Z')
	}
	return false
}

// The template file when it stays inside the repository or standalone project after resolving links; `../`
// segments or a link leading out are read like a missing file. Returns ok=false where the TS returns undefined.
func containedTemplatePath(fileSystem vfs.FS, sourceFileName string, url string) (string, bool) {
	directory := tspath.GetDirectoryPath(tspath.NormalizePath(sourceFileName))
	root := rule.FindRepositoryRoot(fileSystem, directory, schema.FindProjectRoot(fileSystem, directory))
	file := tspath.ResolvePath(directory, url)
	if !system.IsPathInside(root, file) {
		return "", false
	}
	// realTarget goes through the job file system, so the probe is an input of the outcome cache; the file system
	// returns the path itself where it cannot resolve it, which is the TS catch's undefined for a file that is not read.
	target := realTarget(fileSystem, file)
	if system.IsPathInside(realTarget(fileSystem, root), target) {
		return target, true
	}
	return "", false
}

// A `templateUrl` is relative to its component; an absolute or UNC path would make the scan read an
// arbitrary location, including a network share. Nil where the TS returns undefined.
func externalTemplate(fileSystem vfs.FS, property *ast.Node, sourceFileName string) *ExternalTemplate {
	url, hasURL := StringValueOf(property.Initializer())
	if !hasURL || url == "" || !htmlFile.Test(url) || isAbsoluteInEitherFlavor(url) {
		return nil
	}
	file, contained := containedTemplatePath(fileSystem, sourceFileName, url)
	if !contained {
		return nil
	}
	text, readable := fileSystem.ReadFile(tspath.NormalizePath(file))
	if !readable {
		return nil
	}
	return &ExternalTemplate{Url: url, Text: text}
}

func reportUntracked(property *ast.Node, loops []string, context *rule.Context, document *template.MarkupDocument, templateURL string) {
	more := ""
	if len(loops) > 1 {
		more = " (and " + strconv.Itoa(len(loops)-1) + " more in this template)"
	}
	location := ""
	if templateURL != "" {
		location = " in `" + templateURL + "`"
	}
	loop := CONTROL_CHARACTERS.Replace(loops[0], func(match *jsre.Match) string { return " " })
	// An external template can be shared by classes that lack the proposed tracking method.
	var candidate *trackingCandidate
	if templateURL == "" && len(loops) == 1 {
		candidate = angularTrackingCandidate(document, loops[0])
	}
	var details *rule.Object
	if candidate != nil {
		details = rule.NewObject().Set("angularTracking", rule.NewObject().
			Set("expression", loops[0]).
			Set("list", candidate.list).
			Set("property", candidate.property).
			Set("end", candidate.end).
			Set("separator", candidate.separator))
	}
	context.Report(
		property,
		"angular-ngfor-missing-trackby",
		"`*ngFor=\""+loop+"\"`"+location+more+" has no `trackBy`, so when the list is replaced with new objects Angular destroys and recreates the DOM for every item instead of moving the ones that stayed. Add `trackBy: trackById` with a function returning a stable identifier, or migrate to `@for (... ; track item.id)`.",
		"",
		details,
	)
}

// ExternalTemplate is the TS type { url: string; text: string }.
type ExternalTemplate struct {
	Url  string
	Text string
}

// The component's `templateUrl` file, read once per component so every template rule shares the text. Nil where the TS
// returns undefined.
func ComponentExternalTemplate(fileSystem vfs.FS, metadata *ast.Node) *ExternalTemplate {
	external := MetadataProperty(metadata, "templateUrl")
	if external == nil {
		return nil
	}
	return externalTemplate(fileSystem, external, ast.GetSourceFileOfNode(metadata).FileName())
}

// CheckNgForTrackBy: template is nil when the TS passes undefined.
func CheckNgForTrackBy(metadata *ast.Node, template *ExternalTemplate, context *rule.Context) {
	inline := MetadataProperty(metadata, "template")
	if inline != nil {
		if inlineText, ok := StringValueOf(inline.Initializer()); ok && inlineText != "" {
			loops, document := untrackedLoops(inlineText)
			if len(loops) > 0 {
				reportUntracked(inline, loops, context, document, "")
			}
		}
	}
	external := MetadataProperty(metadata, "templateUrl")
	if external == nil || template == nil {
		return
	}
	loops, document := untrackedLoops(template.Text)
	if len(loops) > 0 {
		reportUntracked(external, loops, context, document, template.Url)
	}
}

package serviceloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/queryloops"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type siteKind int

const (
	siteAll siteKind = iota
	siteLoop
	sitePrefetch
)

type callSite struct {
	kind       siteKind
	all        *ast.Node
	loop       *ast.Node
	awaited    *ast.Node
	collection *ast.Node
	binding    *ast.Node
	names      *jskit.Set[string]
}

var (
	arrayMethods  = jskit.NewSet("map", "filter", "slice", "concat", "flat", "flatMap")
	objectListers = jskit.NewSet("keys", "values", "entries")
)

func promiseAllSite(source *ast.SourceFile, call *ast.Node) *callSite {
	expression := call
	for parent := tsx.Parent(expression); parent != nil && ast.IsParenthesizedExpression(parent); parent = tsx.Parent(expression) {
		expression = parent
	}
	callback := tsx.Parent(expression)
	if callback == nil || !ast.IsArrowFunction(callback) || callback.Body() != expression || len(tsx.Parameters(callback)) != 1 {
		return nil
	}
	mapCall := callback.Parent
	if mapCall == nil || !ast.IsCallExpression(mapCall) || len(mapCall.Arguments()) != 1 || !ast.IsPropertyAccessExpression(mapCall.Expression()) {
		return nil
	}
	if mapCall.Expression().AsPropertyAccessExpression().Name().Text() != "map" {
		return nil
	}
	all := mapCall.Parent
	if all == nil || !ast.IsCallExpression(all) || len(all.Arguments()) != 1 || all.Arguments()[0] != mapCall ||
		fixkit.TextOf(source, all.Expression()) != "Promise.all" {
		return nil
	}
	param := tsx.Parameters(callback)[0].AsParameterDeclaration()
	if param.Initializer != nil || param.DotDotDotToken != nil {
		return nil
	}
	return &callSite{
		kind:       siteAll,
		all:        all,
		collection: mapCall.Expression().Expression(),
		binding:    param.Name(),
		names:      loopNames(param.Name(), callback.Body()),
	}
}

func awaitedStatement(call *ast.Node) *ast.Node {
	expression := call
	for parent := tsx.Parent(expression); parent != nil && ast.IsParenthesizedExpression(parent); parent = tsx.Parent(expression) {
		expression = parent
	}
	awaited := tsx.Parent(expression)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	return awaited
}

func forOfBinding(loop *ast.Node) *ast.Node {
	forOf := loop.AsForInOrOfStatement()
	if forOf.AwaitModifier != nil || !ast.IsVariableDeclarationList(forOf.Initializer) {
		return nil
	}
	decls := forOf.Initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return nil
	}
	return decls[0].Name()
}

func soleLoopSite(call *ast.Node) *callSite {
	awaited := awaitedStatement(call)
	if awaited == nil {
		return nil
	}
	statement := awaited.Parent
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	container := statement.Parent
	loop := container
	if container != nil && ast.IsBlock(container) && len(tsx.Statements(container)) == 1 {
		loop = container.Parent
	}
	if loop == nil || !ast.IsForOfStatement(loop) {
		return nil
	}
	body := loop.AsForInOrOfStatement().Statement
	if body != statement && body != container {
		return nil
	}
	binding := forOfBinding(loop)
	if binding == nil {
		return nil
	}
	return &callSite{
		kind:       siteLoop,
		loop:       loop,
		awaited:    awaited,
		collection: loop.AsForInOrOfStatement().Expression,
		binding:    binding,
		names:      loopNames(binding, body),
	}
}

func prefetchSite(source *ast.SourceFile, call *ast.Node) *callSite {
	awaited := awaitedStatement(call)
	if awaited == nil {
		return nil
	}
	for current := tsx.Parent(awaited); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) || ast.IsTryStatement(current) {
			return nil
		}
		if ast.IsForOfStatement(current) {
			binding := forOfBinding(current)
			expr := current.AsForInOrOfStatement().Expression
			if binding == nil || queryloops.CollectionKind(source, unwrap(expr)) == "" {
				return nil
			}
			return &callSite{
				kind:       sitePrefetch,
				loop:       current,
				awaited:    awaited,
				collection: expr,
				binding:    binding,
				names:      loopNames(binding, current.AsForInOrOfStatement().Statement),
			}
		}
		if ast.IsIterationStatement(current, false) {
			return nil
		}
	}
	return nil
}

type varyingArg struct {
	argument *ast.Node
	index    int
}

func varyingArgument(call *ast.Node, site *callSite) *varyingArg {
	var varying []varyingArg
	for index, argument := range call.Arguments() {
		if references(argument, site.names) {
			varying = append(varying, varyingArg{argument: argument, index: index})
		}
	}
	if len(varying) != 1 {
		return nil
	}
	if contains(varying[0].argument, func(node *ast.Node) bool {
		return ast.IsAwaitExpression(node) || ast.IsFunctionLike(node)
	}) {
		return nil
	}
	return &varying[0]
}

func isArrayExpression(source *ast.SourceFile, expression *ast.Node) bool {
	value := unwrap(expression)
	if ast.IsArrayLiteralExpression(value) {
		return true
	}
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(value.Expression()) {
		return false
	}
	method := value.Expression().AsPropertyAccessExpression().Name().Text()
	receiver := fixkit.TextOf(source, value.Expression().Expression())
	return arrayMethods.Has(method) ||
		(receiver == "Object" && objectListers.Has(method)) ||
		(receiver == "Array" && method == "from")
}

func listExpression(source *ast.SourceFile, site *callSite, argument *ast.Node) string {
	binding := fixkit.TextOf(source, site.binding)
	collection := fixkit.TextOf(source, site.collection)
	identity := ast.IsIdentifier(site.binding) && fixkit.TextOf(source, argument) == binding
	declared := unwrap(site.collection)
	isArray := site.kind == siteAll ||
		isArrayExpression(source, site.collection) ||
		(ast.IsIdentifier(declared) && queryloops.CollectionKind(source, declared) == "array")
	if identity {
		if isArray {
			return collection
		}
		return "Array.from(" + collection + ")"
	}
	if isArray {
		return collection + ".map((" + binding + ") => " + fixkit.TextOf(source, argument) + ")"
	}
	return "Array.from(" + collection + ", (" + binding + ") => " + fixkit.TextOf(source, argument) + ")"
}

func calleeText(source *ast.SourceFile, call *ast.Node, batchName string) string {
	callee := call.Expression()
	if ast.IsPropertyAccessExpression(callee) {
		return fixkit.TextOf(source, callee.Expression()) + "." + batchName
	}
	return batchName
}

func batchCallText(source *ast.SourceFile, call *ast.Node, batchName string, itemIndex int, list string) string {
	args := call.Arguments()
	parts := make([]string, len(args))
	for i, argument := range args {
		if i == itemIndex {
			parts[i] = list
		} else {
			parts[i] = fixkit.TextOf(source, argument)
		}
	}
	return calleeText(source, call, batchName) + "(" + strings.Join(parts, ", ") + ")"
}

package queryloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type loopItemSource struct {
	text      string
	kind      string // "array" or "iterable"
	method    string
	owner     string
	ownerKind string
	fixed     bool
}

type forOfLoopBinding struct {
	loop    *ast.Node
	pattern *ast.Node
	names   *jskit.Set[string]
	source  loopItemSource
	locals  *jskit.Set[string]
}

var (
	arrayProducingMethods = jskit.NewSet("map", "filter", "slice", "concat", "flatMap", "toSorted", "split")
	awaitedListMethods    = jskit.NewSet("findMany", "find", "findBy", "findAll")
	arrayTypeNames        = jskit.NewSet("Array", "ReadonlyArray")
	oneShotTypeNames      = jskit.NewSet(
		"Iterable", "IterableIterator", "Iterator", "Generator",
		"AsyncIterable", "AsyncIterableIterator", "AsyncGenerator",
	)
	arrayStaticCallees = jskit.NewSet("Array.from", "Array.of", "Object.keys", "Object.values", "Object.entries")
	screamingCaseRe    = jsre.MustCompile(`^[A-Z][A-Z0-9_]*$`, "")
)

func plainPairNames(elements []*ast.Node) (string, string, bool) {
	if len(elements) != 2 {
		return "", "", false
	}
	var names [2]string
	for i, elem := range elements {
		if elem.Name() == nil || !ast.IsIdentifier(elem.Name()) ||
			elem.AsBindingElement().Initializer != nil || elem.AsBindingElement().DotDotDotToken != nil {
			return "", "", false
		}
		names[i] = elem.Name().Text()
	}
	return names[0], names[1], true
}

func arrayParameter(source *ast.SourceFile, elements []*ast.Node, result string) string {
	kept := make([]string, len(elements))
	for i, elem := range elements {
		// typescript-go parses the hole of `[, value]` as a binding element without a name.
		if elem.Name() == nil {
			continue
		}
		plainName := ast.IsIdentifier(elem.Name()) &&
			elem.AsBindingElement().Initializer == nil &&
			elem.AsBindingElement().DotDotDotToken == nil
		if plainName && !mentions(result, elem.Name().Text()) {
			kept[i] = ""
		} else {
			kept[i] = fixkit.TextOf(source, elem)
		}
	}
	for len(kept) > 0 && kept[len(kept)-1] == "" {
		kept = kept[:len(kept)-1]
	}
	return "[" + strings.Join(kept, ", ") + "]"
}

func mapParts(sourceFile *ast.SourceFile, binding forOfLoopBinding, result string) (string, string) {
	pattern := binding.pattern
	src := binding.source
	if ast.IsIdentifier(pattern) {
		if src.kind == "array" {
			return src.text + ".map((" + pattern.Text() + ") => ", ")"
		}
		return "Array.from(" + src.text + ", (" + pattern.Text() + ") => ", ")"
	}
	var elements []*ast.Node
	if ast.IsArrayBindingPattern(pattern) {
		elements = pattern.AsBindingPattern().Elements.Nodes
	}
	if index, item, ok := plainPairNames(elements); ok && src.method == "entries" && src.ownerKind == "array" {
		params := item
		if mentions(result, index) {
			itemParam := "_" + item
			if mentions(result, item) {
				itemParam = item
			}
			params = itemParam + ", " + index
		}
		return src.owner + ".map((" + params + ") => ", ")"
	}
	param := fixkit.TextOf(sourceFile, pattern)
	if len(elements) > 0 {
		param = arrayParameter(sourceFile, elements, result)
	}
	if src.kind == "array" {
		return src.text + ".map((" + param + ") => ", ")"
	}
	return "Array.from(" + src.text + ", (" + param + ") => ", ")"
}

func mapItems(sourceFile *ast.SourceFile, binding forOfLoopBinding, result string) string {
	if ast.IsIdentifier(binding.pattern) && result == binding.pattern.Text() {
		if binding.source.kind == "array" {
			return binding.source.text
		}
		return "Array.from(" + binding.source.text + ")"
	}
	open, closeText := mapParts(sourceFile, binding, result)
	body := result
	if strings.HasPrefix(result, "{") {
		body = "(" + result + ")"
	}
	return open + body + closeText
}

func typeKind(sourceFile *ast.SourceFile, typ *ast.Node) string {
	if ast.IsArrayTypeNode(typ) || ast.IsTupleTypeNode(typ) {
		return "array"
	}
	if ast.IsTypeOperatorNode(typ) {
		return typeKind(sourceFile, typ.AsTypeOperatorNode().Type)
	}
	if !ast.IsTypeReferenceNode(typ) {
		return "iterable"
	}
	name := fixkit.TextOf(sourceFile, typ.AsTypeReferenceNode().TypeName)
	if arrayTypeNames.Has(name) {
		return "array"
	}
	if !oneShotTypeNames.Has(name) {
		return "iterable"
	}
	return ""
}

func declarationNamed(statement *ast.Node, name string) *ast.Node {
	for _, decl := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if ast.IsIdentifier(decl.Name()) && decl.Name().Text() == name {
			return decl
		}
		if !ast.IsObjectBindingPattern(decl.Name()) {
			continue
		}
		for _, item := range decl.Name().AsBindingPattern().Elements.Nodes {
			if ast.IsIdentifier(item.Name()) && item.Name().Text() == name {
				return item
			}
		}
	}
	return nil
}

func parameterNamed(function *ast.Node, name string) *ast.Node {
	for _, param := range tsx.Parameters(function) {
		if ast.IsIdentifier(param.Name()) && param.Name().Text() == name {
			return param
		}
	}
	return nil
}

func declarationOf(identifier *ast.Node) *ast.Node {
	name := identifier.Text()
	for scope := tsx.Parent(identifier); scope != nil; scope = tsx.Parent(scope) {
		if ast.IsFunctionLike(scope) {
			if param := parameterNamed(scope, name); param != nil {
				return param
			}
		}
		if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
			continue
		}
		for _, stmt := range tsx.Statements(scope) {
			if !ast.IsVariableStatement(stmt) {
				continue
			}
			if declared := declarationNamed(stmt, name); declared != nil {
				return declared
			}
		}
	}
	return nil
}

func isArrayExpression(sourceFile *ast.SourceFile, expression *ast.Node) bool {
	value := skipParentheses(expression)
	if ast.IsArrayLiteralExpression(value) {
		return true
	}
	if ast.IsAwaitExpression(value) {
		call := skipParentheses(value.AsAwaitExpression().Expression)
		return ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) &&
			awaitedListMethods.Has(call.Expression().Name().Text())
	}
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(value.Expression()) {
		return false
	}
	callee := fixkit.TextOf(sourceFile, value.Expression())
	return arrayProducingMethods.Has(value.Expression().Name().Text()) || arrayStaticCallees.Has(callee)
}

// CollectionKind is "array" or "iterable" for a list a rewrite can read once, "" when it may be neither.
func CollectionKind(sourceFile *ast.SourceFile, expression *ast.Node) string {
	if !ast.IsIdentifier(expression) {
		return "iterable"
	}
	declaration := declarationOf(expression)
	if declaration == nil {
		return "iterable"
	}
	if ast.IsBindingElement(declaration) {
		bindingKey := declaration.PropertyName()
		if bindingKey == nil {
			bindingKey = declaration.Name()
		}
		name := ""
		if !ast.IsComputedPropertyName(bindingKey) && !ast.IsObjectBindingPattern(bindingKey) && !ast.IsArrayBindingPattern(bindingKey) {
			name = bindingKey.Text()
		}
		source := tsx.Parent(tsx.Parent(declaration))
		var init *ast.Node
		if source != nil && ast.IsVariableDeclaration(source) && source.Initializer() != nil {
			init = skipParentheses(source.Initializer())
		}
		var call *ast.Node
		if init != nil && ast.IsAwaitExpression(init) {
			call = skipParentheses(init.AsAwaitExpression().Expression)
		}
		pgRows := name == "rows" && call != nil && ast.IsCallExpression(call) &&
			ast.IsPropertyAccessExpression(call.Expression()) && call.Expression().Name().Text() == "query"
		if pgRows {
			return "array"
		}
		return ""
	}
	if declaredType := tsx.DeclaredType(declaration); declaredType != nil {
		return typeKind(sourceFile, declaredType)
	}
	if ast.IsParameterDeclaration(declaration) {
		return "iterable"
	}
	if declaration.Initializer() == nil {
		return ""
	}
	if isArrayExpression(sourceFile, declaration.Initializer()) {
		return "array"
	}
	init := skipParentheses(declaration.Initializer())
	if ast.IsNewExpression(init) {
		exprText := fixkit.TextOf(sourceFile, init.Expression())
		if exprText == "Set" || exprText == "Map" {
			return "iterable"
		}
	}
	if ast.IsAsExpression(init) {
		return typeKind(sourceFile, init.AsAsExpression().Type)
	}
	if ast.IsSatisfiesExpression(init) {
		return typeKind(sourceFile, init.AsSatisfiesExpression().Type)
	}
	return ""
}

func fixedList(expression *ast.Node) bool {
	value := skipParentheses(expression)
	if ast.IsPropertyAccessExpression(value) {
		return fixkit.IsPlainReference(value) && fixedList(value.Expression())
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	if screamingCaseRe.Test(value.Text()) {
		return true
	}
	decl := declarationOf(value)
	return decl != nil &&
		ast.IsVariableDeclaration(decl) &&
		tsx.Parent(decl).AsVariableDeclarationList().Flags&ast.NodeFlagsConst != 0 &&
		decl.Initializer() != nil &&
		ast.IsArrayLiteralExpression(skipParentheses(decl.Initializer()))
}

func mapCollection(sourceFile *ast.SourceFile, collection *ast.Node, parameter, result string) (string, bool) {
	kind := CollectionKind(sourceFile, collection)
	if kind == "" {
		return "", false
	}
	items := fixkit.TextOf(sourceFile, collection)
	if result == parameter {
		if kind == "array" {
			return items, true
		}
		return "Array.from(" + items + ")", true
	}
	body := result
	if strings.HasPrefix(result, "{") {
		body = "(" + result + ")"
	}
	callback := "(" + parameter + ") => " + body
	if kind == "array" {
		return items + ".map(" + callback + ")", true
	}
	return "Array.from(" + items + ", " + callback + ")", true
}

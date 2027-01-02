package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func recursiveConstValue(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ast.IsIdentifier(node) {
		binding := astkit.ValueDeclaration(node, typeChecker)
		if binding != nil && ast.IsVariableDeclaration(binding) && binding.Parent.Flags&ast.NodeFlagsConst != 0 && binding.Initializer() != nil {
			return ast.SkipOuterExpressions(binding.Initializer(), ast.OEKAll)
		}
	}
	return node
}

// An earlier width check may restrict the reducer to small objects. Even a
// stored count can drive a guard later, so leave those cases contextual.
func readsRecursiveWidth(body, root, callback *ast.Node, typeChecker *checker.Checker) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Pos() >= callback.Pos() || ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "length" {
			list := recursiveConstValue(ast.SkipOuterExpressions(node.Expression(), ast.OEKAll), typeChecker)
			if argument := collections.EnumeratedArgument(list, typeChecker); argument != nil {
				source := ast.SkipOuterExpressions(argument, ast.OEKAll)
				if refersToParameter(recursiveConstValue(source, typeChecker), root, typeChecker) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(body)
}

// Recursive tree transforms can visit arbitrarily wide objects. Require the
// same function to consume the enumerated child, not a reconstructed schema.
func copiesRecursiveObject(input, callback *ast.Node, copies []*ast.Node, typeChecker *checker.Checker) bool {
	if !hasDirectEntryParameters(callback) {
		return false
	}
	parameters := tsx.Parameters(callback)
	if ast.IsIdentifier(input) {
		input = localListInitializer(input, typeChecker)
		if input == nil {
			return false
		}
	}
	argument := collections.EnumeratedArgument(input, typeChecker)
	if argument == nil {
		return false
	}
	source := ast.SkipOuterExpressions(argument, ast.OEKAll)
	owner := tsx.FindAncestor(tsx.Parent(callback), ast.IsFunctionLike)
	if !ast.IsIdentifier(source) || owner == nil || !ast.IsArrowFunction(owner) || !ast.IsVariableDeclaration(owner.Parent) ||
		owner.Parent.Parent.Flags&ast.NodeFlagsConst == 0 || len(tsx.Parameters(owner)) == 0 {
		return false
	}
	root := tsx.Parameters(owner)[0]
	if !ast.IsIdentifier(root.Name()) || root.Initializer() != nil || !refersToParameter(recursiveConstValue(source, typeChecker), root, typeChecker) {
		return false
	}
	if !openRecursiveInput(root, typeChecker) || readsRecursiveWidth(owner.Body(), root, callback, typeChecker) ||
		collections.WrittenBindings(owner.Body(), typeChecker).Reassigned.Has(typeChecker.GetSymbolAtLocation(root.Name())) {
		return false
	}
	// A counter can cap the number of writes, and reassigning the child
	// breaks the link between the enumerated value and the recursive call.
	writes := collections.WrittenBindings(callback.Body(), typeChecker)
	if writes.Reassigned.Len() != 0 || writes.Mutated.Len() != 0 {
		return false
	}
	key := parameters[1]
	var child *ast.Node
	switch input.Expression().Name().Text() {
	case "entries":
		pair := key.Name()
		if !ast.IsArrayBindingPattern(pair) || len(pair.Elements()) != 2 {
			return false
		}
		key, child = pair.Elements()[0], pair.Elements()[1]
		if !ast.IsBindingElement(key) || !ast.IsBindingElement(child) || !ast.IsIdentifier(child.Name()) ||
			key.Initializer() != nil || child.Initializer() != nil || child.AsBindingElement().DotDotDotToken != nil {
			return false
		}
	case "keys":
	default:
		return false
	}
	if !ast.IsIdentifier(key.Name()) {
		return false
	}
	// Key guards and reassignments can bound the number of distinct writes.
	expectedReads := len(copies)
	if child == nil {
		expectedReads *= 2 // Each keys() write also reads source[key].
	}
	if len(coresyntaxast.ReferencesOf(key.Name(), callback.Body(), typeChecker)) != expectedReads {
		return false
	}
	results := make(map[*ast.Node]bool, len(copies))
	recursive := false
	for _, spread := range copies {
		result := tsx.Parent(spread)
		if !ast.IsObjectLiteralExpression(result) || len(result.Properties()) != 2 || result.Properties()[0] != spread {
			return false
		}
		field := result.Properties()[1]
		if !ast.IsPropertyAssignment(field) || !ast.IsComputedPropertyName(field.Name()) || !refersToParameter(field.Name().Expression(), key, typeChecker) {
			return false
		}
		results[result] = true
		value := recursiveConstValue(field.Initializer(), typeChecker)
		if child != nil && refersToParameter(value, child, typeChecker) {
			continue
		}
		if !ast.IsCallExpression(value) || !refersToParameter(value.Expression(), owner.Parent, typeChecker) || len(tsx.Arguments(value)) == 0 {
			return false
		}
		item := tsx.Arguments(value)[0]
		if child != nil {
			if !refersToParameter(item, child, typeChecker) {
				return false
			}
		} else if !ast.IsElementAccessExpression(item) || !ast.IsIdentifier(item.Expression()) ||
			astkit.ValueDeclaration(item.Expression(), typeChecker) != astkit.ValueDeclaration(source, typeChecker) ||
			!refersToParameter(item.AsElementAccessExpression().ArgumentExpression, key, typeChecker) {
			return false
		}
		recursive = true
	}
	return recursive && preservesPrefix(callback, results, typeChecker)
}

func openRecursiveInput(parameter *ast.Node, typeChecker *checker.Checker) bool {
	for _, part := range collections.TypeParts(typeChecker.GetTypeAtLocation(parameter.Name())) {
		if part.Flags()&(checker.TypeFlagsUnknown|checker.TypeFlagsNonPrimitive) != 0 {
			return true
		}
		if part.Flags()&checker.TypeFlagsTypeParameter != 0 && part.Symbol() != nil && len(part.Symbol().Declarations) == 1 {
			declaration := part.Symbol().Declarations[0]
			return declaration.Kind == ast.KindTypeParameter && declaration.AsTypeParameterDeclaration().Constraint == nil
		}
	}
	return false
}

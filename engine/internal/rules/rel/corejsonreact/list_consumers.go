package corejsonreact

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func listMethodCall(receiver *ast.Node, method string) *ast.Node {
	member := receiver.Parent
	if !ast.IsPropertyAccessExpression(member) || member.Expression() != receiver || member.Name().Text() != method {
		return nil
	}
	if !ast.IsCallExpression(member.Parent) || member.Parent.Expression() != member {
		return nil
	}
	return member.Parent
}

// A private helper can build children for several lists. Any escaping reference
// or direct rendering of the returned array requires the ordinary key warning.
func returnedIntoKeyedWrappers(call *ast.Node, typeChecker *checker.Checker) bool {
	statement := call.Parent
	if !ast.IsReturnStatement(statement) || !ast.IsBlock(statement.Parent) {
		return false
	}
	helper := statement.Parent.Parent
	if !ast.IsFunctionDeclaration(helper) || helper.Name() == nil || !ast.IsSourceFile(helper.Parent) ||
		!ast.IsExternalModule(helper.Parent.AsSourceFile()) || ast.HasSyntacticModifier(helper, ast.ModifierFlagsExport) ||
		singleReturn(helper) != call {
		return false
	}
	uses := coresyntaxast.ReferencesOf(helper.Name(), helper.Parent, typeChecker)
	for _, use := range uses {
		invocation := use.Parent
		if !ast.IsCallExpression(invocation) || invocation.Expression() != use {
			return false
		}
		mapper := listMethodCall(invocation, "map")
		if mapper == nil || !wrapsEachItem(inlineMapper(mapper), typeChecker) {
			return false
		}
	}
	return len(uses) > 0
}

// A pairwise reduction with no initializer leaves either one original element
// or a tree of fixed children. Neither case renders the mapped array.
func reducesToPair(call *ast.Node) bool {
	reduction := listMethodCall(call, "reduce")
	if reduction == nil {
		return false
	}
	args := tsx.Arguments(reduction)
	if len(args) != 1 || !ast.IsArrowFunction(args[0]) {
		return false
	}
	params := tsx.Parameters(args[0])
	body := singleReturn(args[0])
	if len(params) != 2 || body == nil || !ast.IsJsxFragment(body) {
		return false
	}
	index := 0
	for _, child := range body.Children().Nodes {
		if ast.IsJsxText(child) {
			continue
		}
		if index >= len(params) || !ast.IsJsxExpression(child) || child.AsJsxExpression().DotDotDotToken != nil {
			return false
		}
		if child.Expression() == nil || !ast.IsIdentifier(child.Expression()) {
			return false
		}
		param := params[index]
		if !ast.IsIdentifier(param.Name()) || param.AsParameterDeclaration().DotDotDotToken != nil || child.Expression().Text() != param.Name().Text() {
			return false
		}
		index++
	}
	return index == len(params)
}

func singleReturn(callback *ast.Node) *ast.Node {
	body := tsx.Unreparse(callback.Body())
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return nil
		}
		body = tsx.Unreparse(statements[0].Expression())
	}
	return coresyntaxast.WithoutParentheses(body)
}

func checksListSize(use *ast.Node) bool {
	parent := use.Parent
	if ast.IsPrefixUnaryExpression(parent) {
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	}
	return ast.IsPropertyAccessExpression(parent) && parent.Expression() == use && parent.Name().Text() == "length"
}

func appendsItem(use *ast.Node) bool {
	call := listMethodCall(use, "push")
	if call == nil || !ast.IsExpressionStatement(call.Parent) {
		return false
	}
	args := tsx.Arguments(call)
	return len(args) == 1 && isJsxItem(args[0])
}

// Arrow functions capture arguments from the surrounding function.
func readsArguments(node *ast.Node) bool {
	if ast.IsIdentifier(node) {
		return node.Text() == "arguments"
	}
	if ast.IsFunctionLike(node) && !ast.IsArrowFunction(node) {
		return false
	}
	return node.ForEachChild(readsArguments)
}

// A missing field is harmless, but passing the entire record on can expose
// the array to another renderer. Reject spreads and computed access too.
func fieldReads(scope, record *ast.Node, field string, typeChecker *checker.Checker) ([]*ast.Node, bool) {
	var uses []*ast.Node
	for _, use := range coresyntaxast.ReferencesOf(record, scope, typeChecker) {
		access := use.Parent
		if !ast.IsPropertyAccessExpression(access) || access.Expression() != use {
			return nil, false
		}
		if access.Name().Text() == field {
			uses = append(uses, access)
		}
	}
	return uses, true
}

// A record returned by a map may contain groups of cells. Follow both named
// fields to the receiving component and require a keyed wrapper for each cell.
func groupedCellsHaveKeys(field *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(field.Name()) || !ast.IsObjectLiteralExpression(field.Parent) || !ast.IsArrayLiteralExpression(field.Parent.Parent) {
		return false
	}
	group := field.Parent.Parent.Parent
	if !ast.IsPropertyAssignment(group) || !ast.IsIdentifier(group.Name()) || !ast.IsObjectLiteralExpression(group.Parent) {
		return false
	}
	statement := group.Parent.Parent
	if !ast.IsReturnStatement(statement) || !ast.IsBlock(statement.Parent) {
		return false
	}
	callback := statement.Parent.Parent
	if !ast.IsArrowFunction(callback) || inlineMapper(callback.Parent) != callback {
		return false
	}
	records := receivingPropUses(mappedListUse(callback.Parent, typeChecker), typeChecker)
	groups := mappedFieldReads(records, group.Name().Text(), typeChecker)
	cells := mappedFieldReads(groups, field.Name().Text(), typeChecker)
	return wrapsEachItem(soleRenderingMapper(cells, typeChecker), typeChecker)
}

func mappedFieldReads(uses []*ast.Node, field string, typeChecker *checker.Checker) []*ast.Node {
	var fields []*ast.Node
	for _, use := range uses {
		if checksListSize(use) {
			continue
		}
		scope, record := listRecord(use)
		if record == nil {
			return nil
		}
		reads, safe := fieldReads(scope, record, field, typeChecker)
		if !safe {
			return nil
		}
		fields = append(fields, reads...)
	}
	return fields
}

// Track one selected record or a mapper's item, never a whole-array alias.
func listRecord(use *ast.Node) (scope, record *ast.Node) {
	parent := use.Parent
	if ast.IsElementAccessExpression(parent) && parent.Expression() == use {
		value := parent
		if ast.IsConditionalExpression(value.Parent) && value.Parent.AsConditionalExpression().Condition != value {
			value = value.Parent
		}
		declaration := value.Parent
		if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
			return nil, nil
		}
		block := declaration.Parent.Parent.Parent
		if !ast.IsBlock(block) {
			return nil, nil
		}
		return block, declaration.Name()
	}
	if ast.IsSpreadElement(parent) && ast.IsArrayLiteralExpression(parent.Parent) && len(parent.Parent.Elements()) == 1 {
		use = listMethodCall(parent.Parent, "reverse")
		if use == nil || len(tsx.Arguments(use)) != 0 {
			return nil, nil
		}
	}
	call := listMethodCall(use, "map")
	if call == nil {
		return nil, nil
	}
	mapper := inlineMapper(call)
	return mapper, mappedItemParameter(mapper)
}

func soleRenderingMapper(uses []*ast.Node, typeChecker *checker.Checker) *ast.Node {
	var mapper *ast.Node
	for _, use := range uses {
		if checksListSize(use) || hookDependency(use, typeChecker) {
			continue
		}
		call := listMethodCall(use, "map")
		if mapper != nil || call == nil {
			return nil
		}
		mapper = inlineMapper(call)
		if mapper == nil {
			return nil
		}
	}
	return mapper
}

func hookDependency(use *ast.Node, typeChecker *checker.Checker) bool {
	deps := use.Parent
	if !ast.IsArrayLiteralExpression(deps) || !ast.IsCallExpression(deps.Parent) {
		return false
	}
	args := tsx.Arguments(deps.Parent)
	if len(args) != 2 || args[1] != deps {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(deps.Parent.Expression(), typeChecker, nil)
	return binding != nil && binding.Module == "react" && binding.Exported != nil && (*binding.Exported == "useEffect" || *binding.Exported == "useCallback")
}

func singleWrappedChild(uses []*ast.Node, wrapper *ast.Node) bool {
	child := false
	for _, use := range uses {
		parent := use.Parent
		if ast.IsTypeOfExpression(parent) {
			continue
		}
		if ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition != use {
			parent = parent.Parent
		}
		if !ast.IsJsxExpression(parent) || parent.AsJsxExpression().DotDotDotToken != nil {
			return false
		}
		if parent.Parent == wrapper {
			child = true
		} else if !ast.IsJsxAttribute(parent.Parent) {
			return false
		}
	}
	return child
}

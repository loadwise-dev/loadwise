package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Two partitions of one unpaginated result can both grow with stored data.
// A small list of group IDs in the query does not bound the rows per group.
func comparesQueryPartitions(call, owner, input *ast.Node, typeChecker *checker.Checker) bool {
	keys := call.Expression().Expression()
	if input == nil || !ast.IsIdentifier(input) || !ast.IsIdentifier(keys) || !ast.IsArrowFunction(owner) ||
		partitionCallback(tsx.Parent(owner), "filter") != owner {
		return false
	}
	probe := partitionField(call.Arguments()[0], owner, typeChecker)
	projection := sharedmisc.ConstInitializer(keys, typeChecker)
	mapper := partitionCallback(projection, "map")
	if probe == "" || mapper == nil || partitionField(mapper.Body(), mapper, typeChecker) != probe {
		return false
	}
	left := sharedmisc.ConstInitializer(input, typeChecker)
	right := projection.Expression().Expression()
	leftRows, leftField, leftGroup := filteredPartition(left, typeChecker)
	rightRows, rightField, rightGroup := filteredPartition(right, typeChecker)
	if leftRows == nil || rightRows == nil || leftField != rightField || leftField == probe || leftGroup == rightGroup ||
		typeChecker.GetSymbolAtLocation(leftRows) != typeChecker.GetSymbolAtLocation(rightRows) {
		return false
	}
	scope := tsx.FindAncestor(tsx.Parent(owner), ast.IsFunctionLike)
	if scope == nil || scope.Body() == nil || leftGroup.Parent != scope || rightGroup.Parent != scope {
		return false
	}
	result := sharedmisc.ConstInitializer(leftRows, typeChecker)
	if result == nil || !ast.IsAwaitExpression(result) || !findByGroup(result.Expression(), leftField, leftGroup, rightGroup, typeChecker) {
		return false
	}
	writes := collections.WrittenBindings(scope.Body(), typeChecker)
	for _, list := range []*ast.Node{leftRows, input, keys} {
		symbol := typeChecker.GetSymbolAtLocation(list)
		if writes.Aliases.Has(list.Text()) || collections.MayChange(symbol, scope.Body(), typeChecker) {
			return false
		}
	}
	return true
}

func partitionCallback(call *ast.Node, method string) *ast.Node {
	if call == nil || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) ||
		call.Expression().Name().Text() != method || len(call.Arguments()) != 1 {
		return nil
	}
	callback := collections.SyncCallback(call.Arguments()[0])
	if callback == nil || !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 1 ||
		!ast.IsIdentifier(tsx.Parameters(callback)[0].Name()) {
		return nil
	}
	return callback
}

func partitionField(field, callback *ast.Node, typeChecker *checker.Checker) string {
	if !ast.IsPropertyAccessExpression(field) || !ast.IsIdentifier(field.Expression()) ||
		astkit.ValueDeclaration(field.Expression(), typeChecker) != tsx.Parameters(callback)[0] {
		return ""
	}
	return field.Name().Text()
}

func filteredPartition(call *ast.Node, typeChecker *checker.Checker) (rows *ast.Node, field string, group *ast.Node) {
	filter := partitionCallback(call, "filter")
	if filter == nil || !ast.IsIdentifier(call.Expression().Expression()) || !ast.IsBinaryExpression(filter.Body()) {
		return nil, "", nil
	}
	comparison := filter.Body().AsBinaryExpression()
	field = partitionField(comparison.Left, filter, typeChecker)
	if field == "" || comparison.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || !ast.IsIdentifier(comparison.Right) {
		return nil, "", nil
	}
	group = astkit.ValueDeclaration(comparison.Right, typeChecker)
	if group == nil || !ast.IsParameterDeclaration(group) {
		return nil, "", nil
	}
	return call.Expression().Expression(), field, group
}

func findByGroup(query *ast.Node, group string, first, second *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(query) || !ast.IsPropertyAccessExpression(query.Expression()) ||
		query.Expression().Name().Text() != "findBy" || len(query.Arguments()) != 2 {
		return false
	}
	// A point lookup or an additional restrictive predicate may return only one row.
	where := query.Arguments()[1]
	if !ast.IsObjectLiteralExpression(where) || len(where.Properties()) != 1 {
		return false
	}
	property := where.Properties()[0]
	if !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) || property.Name().Text() != group ||
		!ast.IsCallExpression(property.Initializer()) || !ast.IsIdentifier(property.Initializer().Expression()) {
		return false
	}
	membership := property.Initializer()
	operator := relcore.TypeormImportOf(membership.Expression(), typeChecker)
	if operator == nil || *operator != "In" || len(membership.Arguments()) != 1 || !ast.IsArrayLiteralExpression(membership.Arguments()[0]) {
		return false
	}
	var includesFirst, includesSecond bool
	for _, item := range membership.Arguments()[0].Elements() {
		if !ast.IsIdentifier(item) {
			continue
		}
		parameter := astkit.ValueDeclaration(item, typeChecker)
		includesFirst = includesFirst || parameter == first
		includesSecond = includesSecond || parameter == second
	}
	if !includesFirst || !includesSecond {
		return false
	}
	manager := query.Expression().Expression()
	if !ast.IsIdentifier(manager) {
		return false
	}
	declaration := astkit.ValueDeclaration(manager, typeChecker)
	if declaration == nil || !ast.IsParameterDeclaration(declaration) {
		return false
	}
	declared := tsx.DeclaredType(declaration)
	if declared == nil || !ast.IsTypeReferenceNode(declared) {
		return false
	}
	imported := relcore.TypeormImportOf(declared.AsTypeReferenceNode().TypeName, typeChecker)
	if imported == nil || *imported != "EntityManager" {
		return false
	}
	// Each parameter matches at most one row on a unique column. A single
	// component of a composite key can still select arbitrarily many rows.
	table := schemadrizzle.TypeormTableOf(query.Arguments()[0], typeChecker)
	if table == nil {
		return group != "id"
	}
	for _, index := range table.Indexes {
		if (index.Primary || index.Unique) && len(index.Keys) == 1 && index.Keys[0].Column == group {
			return false
		}
	}
	return true
}

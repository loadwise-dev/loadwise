package source

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Replacing the query receivers in the transaction won't retarget a local
// helper or alias declared outside it. A query through that handle escapes
// the transaction, and waiting on pool.end() can block release indefinitely.
func usesPoolOutsideEdit(input sitefix.Input, usage *poolUsage, region []*ast.Node, inRegion func(*ast.Node) bool) bool {
	path := poolReceiverPath(usage.access.Expression())
	external := map[*ast.Node]bool{}
	for _, receiver := range usage.receivers {
		if !inRegion(receiver) {
			external[receiver] = true
		} else if len(path) > 1 && poolRootShadowed(receiver, path[0], usage.body) {
			return true
		}
	}
	values := map[string][]*ast.Node{}
	record := func(name, value *ast.Node) {
		if name == nil || value == nil {
			return
		}
		// Reading a settled query result does not use the pool again.
		if ast.IsAwaitExpression(value) && ast.IsCallExpression(value.Expression()) &&
			isQueryAccess(value.Expression().Expression()) {
			return
		}
		for _, local := range collectBindingNames(name, nil) {
			values[local] = append(values[local], value)
		}
	}
	// Parameter defaults live outside the body. Follow their captures only
	// when the corresponding binding is reachable from the transaction.
	recordParameter := func(name, value *ast.Node) {
		if value == nil {
			return
		}
		record(name, value)
		for _, receiver := range referencesTo(input, value, usage.poolText) {
			external[receiver] = true
		}
	}
	for _, parameter := range tsx.Parameters(usage.owner) {
		recordParameter(parameter.Name(), parameter.Initializer())
		recordPoolBindingDefaults(parameter.Name(), recordParameter)
	}
	if len(external) == 0 && len(path) < 2 {
		return false
	}
	var callbacks []*ast.Node
	for _, statement := range tsx.Statements(usage.body) {
		if inRegion(statement) {
			continue
		}
		switch {
		case ast.IsFunctionDeclaration(statement):
			record(statement.Name(), statement)
		case statement.End() <= region[0].Pos():
			recordPoolAssignments(statement, record, &callbacks)
		}
	}
	recordPoolCallbacks(callbacks, values, usage, record)

	// Visit each reachable binding once, including forward references and cycles.
	pending := slices.Clone(region)
	var usesPool func(*ast.Node) bool
	usesPool = func(node *ast.Node) bool {
		parent := tsx.Parent(node)
		if len(path) > 1 && overwritesPoolRoot(node, path[0], usage.owner) {
			return true
		}
		if ast.IsIdentifier(node) && (bindsName(node) || sharedmisc.IsPropertyNamePosition(node) ||
			(ast.IsPropertyAssignment(parent) && parent.Name() == node)) {
			return false
		}
		if external[node] && !poolParameterShadows(node, usage.owner) {
			return true
		}
		if len(path) > 1 && writesPoolPath(node, path, usage.body) && !poolParameterShadows(node, usage.owner) {
			return true
		}
		if ast.IsIdentifier(node) && values[node.Text()] != nil && !poolParameterShadows(node, usage.owner) {
			pending = append(pending, values[node.Text()]...)
			delete(values, node.Text())
		}
		return tsx.ForEachChildUntil(node, usesPool)
	}
	for len(pending) > 0 {
		next := pending[0]
		pending = pending[1:]
		// A callback can assign its parameter to an outer binding. Once that
		// value reaches the transaction we cannot rule out a pool argument.
		if poolParameterValue(next, usage.owner) || usesPool(next) {
			return true
		}
	}
	return false
}

// A callback passed to a call before BEGIN may run synchronously. Follow only
// the function values used there, including simple aliases and hoisted names.
func recordPoolCallbacks(pending []*ast.Node, values map[string][]*ast.Node, usage *poolUsage, record func(*ast.Node, *ast.Node)) {
	seen := map[*ast.Node]bool{}
	capture := func(name, value *ast.Node) {
		if ast.IsIdentifier(name) && !poolParameterShadows(name, usage.owner) && !poolRootShadowed(name, name, usage.body) {
			record(name, value)
		}
	}
	for len(pending) > 0 {
		value := sharedmisc.UnwrapExpression(pending[0])
		pending = pending[1:]
		if value == nil || seen[value] {
			continue
		}
		seen[value] = true
		if ast.IsIdentifier(value) {
			pending = append(pending, values[value.Text()]...)
		} else if ast.IsFunctionLike(value) && value.Body() != nil {
			recordPoolAssignments(value.Body(), capture, &pending)
		}
	}
}

// A branch before BEGIN can change which pool a later service call receives.
// Assignments after the transaction cannot supply that call's argument.
func recordPoolAssignments(statement *ast.Node, record func(*ast.Node, *ast.Node), callbacks *[]*ast.Node) {
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) {
			*callbacks = append(*callbacks, node.Expression())
			*callbacks = append(*callbacks, tsx.Arguments(node)...)
		}
		if ast.IsVariableDeclaration(node) {
			record(node.Name(), node.Initializer())
			recordPoolBindingDefaults(node.Name(), record)
		}
		tsx.ForEachChild(node, visit)
		if !ast.IsBinaryExpression(node) {
			return
		}
		assignment := node.AsBinaryExpression()
		switch assignment.OperatorToken.Kind {
		case ast.KindEqualsToken, ast.KindQuestionQuestionEqualsToken, ast.KindBarBarEqualsToken, ast.KindAmpersandAmpersandEqualsToken:
			target := sharedmisc.UnwrapExpression(assignment.Left)
			if ast.IsIdentifier(target) {
				record(target, assignment.Right)
				return
			}
			if ast.IsObjectLiteralExpression(target) || ast.IsArrayLiteralExpression(target) {
				// The assigned value can come from a default inside the pattern.
				tsx.ForEachDescendant(target, func(binding *ast.Node) {
					if poolAssignmentBinding(binding) {
						record(binding, node)
					}
				})
			}
		}
	}
	visit(statement)
}

func poolAssignmentBinding(node *ast.Node) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	parent := node.Parent
	if ast.IsShorthandPropertyAssignment(parent) {
		return parent.Name() == node
	}
	if ast.IsPropertyAssignment(parent) {
		return parent.Initializer() == node
	}
	return ast.IsAssignmentTarget(node)
}

// Identical text at BEGIN and COMMIT does not imply the same pool if the
// transaction changes db or db.session in db.session.pool.
func poolReceiverPath(receiver *ast.Node) []*ast.Node {
	var path []*ast.Node
	for ast.IsPropertyAccessExpression(receiver) {
		path = append(path, receiver.Name())
		receiver = tsx.Unreparse(receiver.Expression())
	}
	path = append(path, receiver)
	slices.Reverse(path)
	return path
}

// A var declaration can overwrite a parameter even without an explicit
// initializer when for-in or for-of assigns each iteration's value.
func overwritesPoolRoot(node, root, owner *ast.Node) bool {
	if !ast.IsVariableDeclaration(node) || !ast.IsIdentifier(root) {
		return false
	}
	list := tsx.Parent(node)
	if !ast.IsVariableDeclarationList(list) || list.LoadFlags()&ast.NodeFlagsBlockScoped != 0 {
		return false
	}
	parent := tsx.Parent(list)
	return (node.Initializer() != nil || ast.IsForOfStatement(parent) || ast.IsForInStatement(parent)) &&
		tsx.FindAncestor(node, ast.IsFunctionLike) == owner && bindsNameIn(node.Name(), root.Text())
}

func samePoolRoot(node, root *ast.Node) bool {
	return node != nil && node.Kind == root.Kind && (!ast.IsIdentifier(root) || node.Text() == root.Text())
}

type poolWriteSite struct {
	node   *ast.Node
	base   *ast.Node
	parent *ast.Node
	path   []*ast.Node
	body   *ast.Node
	index  int
}

func writesPoolPath(node *ast.Node, path []*ast.Node, body *ast.Node) bool {
	if !ast.IsIdentifier(node) && node.Kind != ast.KindThisKeyword {
		return false
	}
	base := node
	for index := range path {
		outer := sharedmisc.OutermostExpression(node)
		parent := tsx.Parent(outer)
		site := poolWriteSite{node: node, base: base, parent: parent, path: path, body: body, index: index}
		if ast.IsCallExpression(parent) && poolAssignTarget(parent, outer) {
			return writesViaObjectAssign(site)
		}
		if ast.IsAssignmentTarget(outer) || ast.IsDeleteExpression(parent) {
			return writesViaAssignment(node, base, path, body, index)
		}
		if index+1 == len(path) || !(ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) ||
			parent.Expression() != outer {
			return false
		}
		node = parent
	}
	return false
}

func writesViaObjectAssign(site poolWriteSite) bool {
	remaining := site.path[1:]
	if samePoolRoot(site.base, site.path[0]) {
		if poolRootShadowed(site.base, site.path[0], site.body) {
			return false
		}
	} else if ast.IsIdentifier(site.base) {
		remaining = directPoolAlias(site.base, site.path, site.body, site.index+1)
	} else {
		return false
	}
	return site.index < len(remaining) && matchesPoolMembers(site.node, remaining[:site.index]) &&
		assignMayReplace(tsx.Arguments(site.parent)[1:], remaining[site.index].Text())
}

func writesViaAssignment(node, base *ast.Node, path []*ast.Node, body *ast.Node, index int) bool {
	if samePoolRoot(base, path[0]) {
		return matchesPoolMembers(node, path[1:index+1]) && !poolRootShadowed(base, path[0], body)
	}
	if index == 0 || !ast.IsIdentifier(base) {
		return false
	}
	if name, known := coresyntaxast.StaticMemberName(node); known && !slices.ContainsFunc(path[index:], func(member *ast.Node) bool {
		return member.Text() == name
	}) {
		return false
	}
	remaining := directPoolAlias(base, path, body, index)
	return len(remaining) >= index && matchesPoolMembers(node, remaining[:index])
}

func poolAssignTarget(call, target *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || arguments[0] != target {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if name, known := coresyntaxast.StaticMemberName(callee); !known || name != "assign" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	return ast.IsIdentifier(receiver) && receiver.Text() == "Object"
}

func assignMayReplace(sources []*ast.Node, member string) bool {
	for _, source := range sources {
		value := sharedmisc.UnwrapExpression(source)
		if !ast.IsObjectLiteralExpression(value) {
			return true
		}
		for _, property := range value.Properties() {
			if ast.IsSpreadAssignment(property) {
				return true
			}
			if name, known := coresyntaxast.StaticPropertyName(property.Name(), nil); !known || name == member {
				return true
			}
		}
	}
	return false
}

// Match the known member chain back to its root. A computed key may
// designate the pool even if its value is unavailable.
func matchesPoolMembers(node *ast.Node, members []*ast.Node) bool {
	for i := len(members) - 1; i >= 0; i-- {
		if name, known := coresyntaxast.StaticMemberName(node); known && name != members[i].Text() {
			return false
		}
		node = sharedmisc.UnwrapExpression(node.Expression())
	}
	return true
}

// Resolve only a written alias. For const session = db.session, the
// remaining path to db.session.pool starts at pool.
func directPoolAlias(base *ast.Node, path []*ast.Node, body *ast.Node, depth int) []*ast.Node {
	for scope := tsx.Parent(base); scope != nil; scope = tsx.Parent(scope) {
		// Fresh rows may still contain references to the original object.
		if depth > 1 && ast.IsForOfStatement(scope) {
			continue
		}
		if declaration := poolLocalDeclaration(scope, base); declaration != nil {
			return aliasRemainingPath(declaration, path, body)
		}
		if scope == body {
			break
		}
	}
	return nil
}

func aliasRemainingPath(declaration *ast.Node, path []*ast.Node, body *ast.Node) []*ast.Node {
	var member *ast.Node
	if ast.IsBindingElement(declaration) {
		member = declaration.PropertyName()
		if member == nil {
			member = declaration.Name()
		}
		declaration = declaration.Parent.Parent
	}
	value := sharedmisc.UnwrapExpression(declaration.Initializer())
	root := value
	offset := 1
	for root != nil && (ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root)) {
		offset++
		if offset >= len(path) {
			return nil
		}
		root = sharedmisc.UnwrapExpression(root.Expression())
	}
	if !samePoolRoot(root, path[0]) || !matchesPoolMembers(value, path[1:offset]) ||
		poolRootShadowed(root, path[0], body) || poolParameterShadows(root, tsx.Parent(body)) {
		return nil
	}
	if member != nil {
		// A renamed binding still selects the original property.
		if name, known := coresyntaxast.StaticPropertyName(member, nil); known && name != path[offset].Text() {
			return nil
		}
		offset++
	}
	return path[offset:]
}

func findDeclarationInList(list, name *ast.Node) *ast.Node {
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if samePoolRoot(declaration.Name(), name) {
			return declaration
		}
		if !ast.IsObjectBindingPattern(declaration.Name()) {
			continue
		}
		if found := findBindingElement(declaration.Name(), name); found != nil {
			return found
		}
	}
	return nil
}

func findBindingElement(pattern, name *ast.Node) *ast.Node {
	for _, element := range pattern.Elements() {
		if ast.IsBindingElement(element) && element.AsBindingElement().DotDotDotToken == nil && samePoolRoot(element.Name(), name) {
			return element
		}
	}
	return nil
}

func isFreshObjectArrayLiteral(expr *ast.Node) bool {
	items := sharedmisc.UnwrapExpression(expr)
	if !ast.IsArrayLiteralExpression(items) {
		return false
	}
	return !slices.ContainsFunc(items.Elements(), func(item *ast.Node) bool {
		return !ast.IsObjectLiteralExpression(item)
	})
}

func poolLocalDeclaration(scope, name *ast.Node) *ast.Node {
	if ast.IsForStatement(scope) || ast.IsForOfStatement(scope) || ast.IsForInStatement(scope) {
		list := scope.Initializer()
		if list == nil || !ast.IsVariableDeclarationList(list) || list.LoadFlags()&ast.NodeFlagsBlockScoped == 0 {
			return nil
		}
		declaration := findDeclarationInList(list, name)
		if declaration != nil && ast.IsForOfStatement(scope) && !isFreshObjectArrayLiteral(scope.AsForInOrOfStatement().Expression) {
			// A shadowing iterator can still yield the original object.
			// Only discard a known outer alias for fresh literal rows.
			return nil
		}
		return declaration
	}
	if !ast.IsBlock(scope) {
		return nil
	}
	for _, statement := range tsx.Statements(scope) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		if declaration := findDeclarationInList(statement.AsVariableStatement().DeclarationList, name); declaration != nil {
			return declaration
		}
	}
	return nil
}

// An inner binding cannot mutate the outer receiver. A query on that
// binding, however, must not be redirected to the outer checkout.
func poolRootShadowed(node, root, body *ast.Node) bool {
	if !ast.IsIdentifier(root) {
		return false
	}
	shadows := func(list *ast.Node) bool {
		return list != nil && ast.IsVariableDeclarationList(list) && list.LoadFlags()&ast.NodeFlagsBlockScoped != 0 &&
			declarationsBind(list, root.Text())
	}
	declares := func(statement *ast.Node) bool {
		return ast.IsVariableStatement(statement) && shadows(statement.AsVariableStatement().DeclarationList)
	}
	for scope := tsx.Parent(node); scope != nil && scope != body; scope = tsx.Parent(scope) {
		switch {
		case ast.IsForStatement(scope) || ast.IsForOfStatement(scope) || ast.IsForInStatement(scope):
			if shadows(scope.Initializer()) {
				return true
			}
		case ast.IsCatchClause(scope):
			binding := scope.AsCatchClause().VariableDeclaration
			if binding != nil && bindsNameIn(binding.Name(), root.Text()) {
				return true
			}
		case ast.IsCaseBlock(scope):
			if slices.ContainsFunc(scope.AsCaseBlock().Clauses.Nodes, func(clause *ast.Node) bool {
				return slices.ContainsFunc(tsx.Statements(clause), declares)
			}) {
				return true
			}
		case ast.IsBlock(scope):
			if slices.ContainsFunc(tsx.Statements(scope), declares) {
				return true
			}
		}
	}
	return false
}

// A default applies only to its own binding, even in a nested pattern.
func recordPoolBindingDefaults(name *ast.Node, record func(*ast.Node, *ast.Node)) {
	if name == nil || ast.IsIdentifier(name) {
		return
	}
	for _, element := range name.Elements() {
		if !ast.IsBindingElement(element) {
			continue
		}
		record(element.Name(), element.AsBindingElement().Initializer)
		recordPoolBindingDefaults(element.Name(), record)
	}
}

// Follow possible result values only. A parameter used solely to choose a
// branch does not become the pool passed to the transaction.
func poolParameterValue(value, owner *ast.Node) bool {
	value = sharedmisc.UnwrapExpression(value)
	if ast.IsConditionalExpression(value) {
		choice := value.AsConditionalExpression()
		return poolParameterValue(choice.WhenTrue, owner) || poolParameterValue(choice.WhenFalse, owner)
	}
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindQuestionQuestionToken, ast.KindBarBarToken:
			return poolParameterValue(binary.Left, owner) || poolParameterValue(binary.Right, owner)
		case ast.KindAmpersandAmpersandToken:
			// A pool is truthy, so only the right operand can supply one.
			return poolParameterValue(binary.Right, owner)
		}
	}
	return poolParameterShadows(value, owner)
}

func poolParameterShadows(reference, owner *ast.Node) bool {
	root := plainChainRoot(reference)
	if root == nil {
		return false
	}
	for scope := tsx.Parent(reference); scope != nil && scope != owner; scope = tsx.Parent(scope) {
		if !ast.IsFunctionLike(scope) {
			continue
		}
		for _, parameter := range tsx.Parameters(scope) {
			if bindsNameIn(parameter.Name(), root.Text()) {
				return true
			}
		}
	}
	return false
}

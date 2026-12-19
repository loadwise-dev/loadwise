// Port of lib/performance/request/framework-handler-imports.ts.
// Import, require, export, and local-binding resolution helpers for framework request handlers.
package request

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// FrameworkImport is the FrameworkImport interface of framework-handler-imports.ts.
type FrameworkImport struct {
	Module                string
	Imported              string
	TypeOnly              bool
	IsTopLevelDeclaration bool
	Declaration           *ast.Node // VariableDeclaration, nil when absent
}

// HandlerBindings is the HandlerBindings interface of framework-handler-imports.ts.
type HandlerBindings struct {
	// ByName holds handlers a registration names, keyed by the scope that owns the name.
	ByName *jskit.Map[*ast.Node, *jskit.Map[string, []*ast.Node]]
	// ViaMember holds handlers a registration reaches through a property access (`handlers.list`), which has no name.
	ViaMember *jskit.Set[*ast.Node]
	// expansion is the WeakMap<HandlerBindings, HandlerExpansion> of the TypeScript, held on its key.
	expansion *handlerExpansion
}

// fileImports is the WeakMap of the same name in framework-handler-imports.ts; its values are pure functions of the
// file, so a memo does.
var fileImports rule.Memo[*ast.SourceFile, *jskit.Map[string, *FrameworkImport]]

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// startOf is node.getStart().
func startOf(node *ast.Node) int {
	return tsx.Start(ast.GetSourceFileOfNode(node), node)
}

// lexicalConstInitializer is `findLexicalDeclaration(identifier)` read as `lexical?.kind === 'const'`: the
// initializer of the const declaration, nil when the declaration is another kind. found reports whether
// findLexicalDeclaration returned a declaration at all.
func lexicalConstInitializer(identifier *ast.Node) (initializer *ast.Node, found bool) {
	lexical := securitybindings.FindLexicalDeclaration(identifier)
	if lexical == nil {
		return nil, false
	}
	if lexical.Kind == "const" {
		return lexical.Initializer, true
	}
	return nil, true
}

// HasNamedExportModifier is hasNamedExportModifier of framework-handler-imports.ts.
func HasNamedExportModifier(declaration *ast.Node) bool {
	flags := ast.GetCombinedModifierFlags(declaration)
	return flags&(ast.ModifierFlagsExport|ast.ModifierFlagsDefault) == ast.ModifierFlagsExport
}

// handlerDeclaration returns a FunctionDeclaration or VariableDeclaration; nil is undefined.
func handlerDeclaration(fn *ast.Node) *ast.Node {
	if fn.Kind == ast.KindFunctionDeclaration {
		return fn
	}
	value := fn
	for value.Parent != nil && skipOuterExpressions(value.Parent) == fn {
		value = value.Parent
	}
	declaration := value.Parent
	if declaration != nil && declaration.Kind == ast.KindVariableDeclaration && declaration.Initializer() == value {
		return declaration
	}
	return nil
}

// Value exports can use the local declaration name or publish it under an alias.
func exportedNames(declaration *ast.Node) []string {
	name := declaration.Name()
	if name == nil || name.Kind != ast.KindIdentifier {
		return []string{}
	}
	result := []string{}
	if HasNamedExportModifier(declaration) {
		result = append(result, name.Text())
	}
	statement := declaration
	if declaration.Kind != ast.KindFunctionDeclaration {
		statement = declaration.Parent.Parent
	}
	file := statement.Parent
	if file.Kind != ast.KindSourceFile {
		return result
	}
	for _, item := range tsx.Statements(file) {
		if item.Kind != ast.KindExportDeclaration || item.IsTypeOnly() || item.ModuleSpecifier() != nil {
			continue
		}
		clause := item.AsExportDeclaration().ExportClause
		if clause == nil || clause.Kind != ast.KindNamedExports {
			continue
		}
		for _, specifier := range clause.Elements() {
			exported := specifier.AsExportSpecifier().PropertyName
			if exported == nil {
				exported = specifier.Name()
			}
			if !specifier.IsTypeOnly() && exported.Text() == name.Text() {
				result = append(result, specifier.Name().Text())
			}
		}
	}
	return result
}

func handlerExportNames(fn *ast.Node) []string {
	declaration := handlerDeclaration(fn)
	if declaration != nil {
		return exportedNames(declaration)
	}
	return []string{}
}

// isAssignmentOperator of framework-handler-imports.ts: kind >= FirstAssignment && kind <= LastAssignment.
func isAssignmentOperator(kind ast.Kind) bool {
	return ast.IsAssignmentOperator(kind)
}

func targetAssignsName(target *ast.Node, name string, scope *ast.Node) bool {
	value := skipOuterExpressions(target)
	if value.Kind == ast.KindIdentifier {
		return value.Text() == name && securitybindings.BindingScopeOf(value) == scope
	}
	if value.Kind == ast.KindObjectLiteralExpression {
		for _, property := range value.Properties() {
			if property.Kind == ast.KindShorthandPropertyAssignment {
				if property.Name().Text() == name && securitybindings.BindingScopeOf(property.Name()) == scope {
					return true
				}
				continue
			}
			if property.Kind == ast.KindPropertyAssignment {
				if targetAssignsName(property.Initializer(), name, scope) {
					return true
				}
				continue
			}
			if property.Kind == ast.KindSpreadAssignment && targetAssignsName(property.Expression(), name, scope) {
				return true
			}
		}
		return false
	}
	if value.Kind == ast.KindArrayLiteralExpression {
		for _, element := range value.Elements() {
			if element.Kind == ast.KindSpreadElement {
				if targetAssignsName(element.Expression(), name, scope) {
					return true
				}
			} else if targetAssignsName(element, name, scope) {
				return true
			}
		}
		return false
	}
	return false
}

// A `var` may be declared again with a new value, which assigns to the same binding as `x = v`.
func bindingIdentifier(name *ast.Node, target string) *ast.Node {
	if name.Kind == ast.KindIdentifier {
		if name.Text() == target {
			return name
		}
		return nil
	}
	for _, element := range name.Elements() {
		if element.Kind == ast.KindOmittedExpression || element.Name() == nil {
			continue
		}
		if found := bindingIdentifier(element.Name(), target); found != nil {
			return found
		}
	}
	return nil
}

func redeclaresName(node *ast.Node, name string, scope *ast.Node, afterPos int) bool {
	if node.Kind != ast.KindVariableDeclarationList || node.Flags&ast.NodeFlagsBlockScoped != 0 {
		return false
	}
	for _, declaration := range node.AsVariableDeclarationList().Declarations.Nodes {
		var bound *ast.Node
		if declaration.Initializer() != nil {
			bound = bindingIdentifier(declaration.Name(), name)
		}
		// A nested function's `var` is a different binding, so it says nothing about this one.
		if bound != nil && startOf(declaration) >= afterPos && securitybindings.BindingScopeOf(bound) == scope {
			return true
		}
	}
	return false
}

// declaredFunctionInfo is the DeclaredFunction interface of framework-handler-imports.ts.
type declaredFunctionInfo struct {
	name string
	// boundTo is the identifier that declares the binding a call has to reach to invoke the function.
	boundTo *ast.Node
}

// The name a function value is declared with, when a declaration outside it names what calls it. A
// function expression's own name is visible only inside its body, so a call to it only recurses.
func declaredFunction(node *ast.Node) *declaredFunctionInfo {
	if node.Kind == ast.KindFunctionDeclaration {
		if node.Name() != nil {
			return &declaredFunctionInfo{name: node.Name().Text(), boundTo: node.Name()}
		}
		return nil
	}
	if node.Kind != ast.KindArrowFunction && node.Kind != ast.KindFunctionExpression {
		return nil
	}
	// A function expression or arrow function bound to a variable is called by that variable's name.
	value := node
	for value.Parent != nil && ast.IsOuterExpression(value.Parent, ast.OEKAll) {
		value = value.Parent
	}
	declaration := value.Parent
	if declaration != nil && declaration.Kind == ast.KindVariableDeclaration && declaration.Initializer() == value &&
		declaration.Name().Kind == ast.KindIdentifier {
		return &declaredFunctionInfo{name: declaration.Name().Text(), boundTo: declaration.Name()}
	}
	return nil
}

// A call to `name` in the scope that is evaluated before the read. Calls inside nested function
// bodies are not visited, since those bodies may not have run yet.
func calledBefore(scope *ast.Node, name string, beforePos int) bool {
	called := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if called || startOf(node) >= beforePos {
			return
		}
		if node != scope && ast.IsFunctionLike(node) {
			return
		}
		if node.Kind == ast.KindCallExpression && node.Expression().Kind == ast.KindIdentifier &&
			node.Expression().Text() == name && securitybindings.BindingScopeOf(node.Expression()) == scope {
			called = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return called
}

// A nested function body runs only once something invokes it, so a write there is deferred. An
// immediately invoked function or a local function called before the read does run.
func runsBeforeRead(node *ast.Node, scope *ast.Node, beforePos int) bool {
	outer := node
	for outer.Parent != nil && ast.IsOuterExpression(outer.Parent, ast.OEKAll) {
		outer = outer.Parent
	}
	call := outer.Parent
	if call != nil && call.Kind == ast.KindCallExpression && call.Expression() == outer && startOf(call) < beforePos {
		return true
	}
	declared := declaredFunction(node)
	if declared == nil {
		return false
	}
	// The call has to name the binding that declares the function, which is not the scanned scope when
	// a block declares the function.
	bindingScope := securitybindings.BindingScopeOf(declared.boundTo)
	if bindingScope == nil {
		bindingScope = scope
	}
	return calledBefore(bindingScope, declared.name, beforePos)
}

func hasReassignmentBetween(scope *ast.Node, name string, afterPos int, beforePos int) bool {
	reassigned := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if reassigned || startOf(node) >= beforePos || node.End() <= afterPos {
			return
		}
		// Deferred writes say nothing about the value the read sees.
		if node != scope && ast.IsFunctionLike(node) && !runsBeforeRead(node, scope, beforePos) {
			return
		}
		if redeclaresName(node, name, scope, afterPos) {
			reassigned = true
			return
		}
		if node.Kind == ast.KindBinaryExpression && isAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) &&
			targetAssignsName(node.AsBinaryExpression().Left, name, scope) {
			reassigned = true
			return
		}
		if node.Kind == ast.KindPrefixUnaryExpression || node.Kind == ast.KindPostfixUnaryExpression {
			operator, operand := unaryOperatorAndOperand(node)
			if (operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken) &&
				targetAssignsName(operand, name, scope) {
				reassigned = true
				return
			}
		}
		if node.Kind == ast.KindForOfStatement || node.Kind == ast.KindForInStatement {
			initializer := node.AsForInOrOfStatement().Initializer
			if initializer.Kind != ast.KindVariableDeclarationList && targetAssignsName(initializer, name, scope) {
				reassigned = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return reassigned
}

func unaryOperatorAndOperand(node *ast.Node) (ast.Kind, *ast.Node) {
	if node.Kind == ast.KindPrefixUnaryExpression {
		prefix := node.AsPrefixUnaryExpression()
		return prefix.Operator, prefix.Operand
	}
	postfix := node.AsPostfixUnaryExpression()
	return postfix.Operator, postfix.Operand
}

func findVariableDeclarationInScope(scope *ast.Node, name string) *ast.Node {
	var statements []*ast.Node
	switch scope.Kind {
	case ast.KindCaseBlock:
		for _, clause := range scope.AsCaseBlock().Clauses.Nodes {
			statements = append(statements, clause.Statements()...)
		}
	case ast.KindBlock, ast.KindModuleBlock, ast.KindSourceFile:
		statements = tsx.Statements(scope)
	}
	for _, statement := range statements {
		if statement.Kind != ast.KindVariableStatement {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if declaration.Name().Kind == ast.KindIdentifier && declaration.Name().Text() == name {
				return declaration
			}
		}
	}
	return nil
}

func nonReassignedInitializer(identifier *ast.Node) *ast.Node {
	if initializer, _ := lexicalConstInitializer(identifier); initializer != nil {
		return skipOuterExpressions(initializer)
	}
	scope := securitybindings.BindingScopeOf(identifier)
	if scope == nil {
		return nil
	}
	declaration := findVariableDeclarationInScope(scope, identifier.Text())
	if declaration == nil || declaration.Initializer() == nil || startOf(declaration) >= startOf(identifier) {
		return nil
	}
	if hasReassignmentBetween(scope, identifier.Text(), declaration.End(), startOf(identifier)) {
		return nil
	}
	return skipOuterExpressions(declaration.Initializer())
}

// The name a property declares without evaluating it; ok false is the TS undefined, when only runtime evaluation
// knows it.
func staticPropertyName(name *ast.Node) (string, bool) {
	if name.Kind == ast.KindIdentifier || ast.IsStringLiteralLike(name) || name.Kind == ast.KindNumericLiteral {
		return name.Text(), true
	}
	if name.Kind == ast.KindComputedPropertyName && ast.IsStringLiteralLike(name.Expression()) {
		return name.Expression().Text(), true
	}
	return "", false
}

// The member a property read gets: the last property with that name, unless a later spread or
// computed name could replace it, which this file cannot resolve. The TS result is a member, 'unknown' or undefined:
// unknown reports 'unknown', and a nil member without it is undefined.
func effectiveProperty(object *ast.Node, name string) (member *ast.Node, unknown bool) {
	properties := object.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if property.Kind == ast.KindSpreadAssignment {
			return nil, true
		}
		key, ok := staticPropertyName(property.Name())
		if !ok {
			return nil, true
		}
		if key != name {
			continue
		}
		if property.Kind == ast.KindMethodDeclaration || property.Kind == ast.KindPropertyAssignment ||
			property.Kind == ast.KindShorthandPropertyAssignment {
			return property, false
		}
		// A getter or setter with this name decides what a read hands back.
		return nil, true
	}
	return nil, false
}

// `handlers.list = other`: a write to the member between the object literal and the registration
// replaces the callback the registration reaches.
func memberWriteTarget(target *ast.Node, owner *ast.Node, scope *ast.Node, name string) bool {
	value := skipOuterExpressions(target)
	if value.Kind == ast.KindPropertyAccessExpression {
		return value.Expression().Kind == ast.KindIdentifier &&
			value.Expression().Text() == owner.Text() &&
			securitybindings.BindingScopeOf(value.Expression()) == scope &&
			value.Name().Text() == name
	}
	if value.Kind != ast.KindElementAccessExpression || value.Expression().Kind != ast.KindIdentifier {
		return false
	}
	if value.Expression().Text() != owner.Text() || securitybindings.BindingScopeOf(value.Expression()) != scope {
		return false
	}
	key := value.AsElementAccessExpression().ArgumentExpression
	// A computed key may be this member.
	return key == nil || !ast.IsStringLiteralLike(key) || key.Text() == name
}

func hasMemberWriteBetween(scope *ast.Node, owner *ast.Node, name string, afterPos int, beforePos int) bool {
	written := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if written || startOf(node) >= beforePos || node.End() <= afterPos {
			return
		}
		// A member write in a function body that has not run does not replace the callback.
		if node != scope && ast.IsFunctionLike(node) && !runsBeforeRead(node, scope, beforePos) {
			return
		}
		if node.Kind == ast.KindBinaryExpression && isAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) &&
			memberWriteTarget(node.AsBinaryExpression().Left, owner, scope, name) {
			written = true
			return
		}
		if node.Kind == ast.KindDeleteExpression && memberWriteTarget(node.Expression(), owner, scope, name) {
			written = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return written
}

// `middleware[0] = other`: a write to an element replaces a callback the shared array held.
func elementWriteTarget(target *ast.Node, owner *ast.Node, scope *ast.Node) bool {
	value := skipOuterExpressions(target)
	return value.Kind == ast.KindElementAccessExpression &&
		value.Expression().Kind == ast.KindIdentifier &&
		value.Expression().Text() == owner.Text() &&
		securitybindings.BindingScopeOf(value.Expression()) == scope
}

func hasElementWriteBetween(scope *ast.Node, owner *ast.Node, afterPos int, beforePos int) bool {
	written := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if written || startOf(node) >= beforePos || node.End() <= afterPos {
			return
		}
		// A write in a function body that has not run does not replace the callback.
		if node != scope && ast.IsFunctionLike(node) && !runsBeforeRead(node, scope, beforePos) {
			return
		}
		if node.Kind == ast.KindBinaryExpression && isAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) &&
			elementWriteTarget(node.AsBinaryExpression().Left, owner, scope) {
			written = true
			return
		}
		if node.Kind == ast.KindDeleteExpression && elementWriteTarget(node.Expression(), owner, scope) {
			written = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return written
}

// `router.get('/users', handlers.list)`: the callback is a member of an object literal this module
// declares. An imported object is another file's, so it stays unresolved.
func recordMemberHandler(access *ast.Node, handlers *HandlerBindings) {
	var owner, object *ast.Node
	if access.Expression().Kind == ast.KindIdentifier {
		owner = access.Expression()
		object = nonReassignedInitializer(owner)
	}
	if owner == nil || object == nil || object.Kind != ast.KindObjectLiteralExpression {
		return
	}
	scope := securitybindings.BindingScopeOf(owner)
	declaration := object.Parent
	if scope != nil && declaration.Kind == ast.KindVariableDeclaration &&
		hasMemberWriteBetween(scope, owner, access.Name().Text(), declaration.End(), startOf(access)) {
		return
	}
	property, unknown := effectiveProperty(object, access.Name().Text())
	if property == nil || unknown {
		return
	}
	if property.Kind == ast.KindMethodDeclaration {
		handlers.ViaMember.Add(property)
		return
	}
	initializer := property.Name()
	if property.Kind == ast.KindPropertyAssignment {
		initializer = skipOuterExpressions(property.Initializer())
	}
	if initializer.Kind == ast.KindIdentifier {
		recordNamedHandler(initializer, handlers)
	} else if ast.IsFunctionLike(initializer) {
		handlers.ViaMember.Add(initializer)
	}
}

// handlerExpansion is the HandlerExpansion interface of framework-handler-imports.ts.
type handlerExpansion struct {
	// active holds array initializers whose elements are being read now, so a cyclic initializer stops.
	active *jskit.Set[*ast.Node]
	// expanded holds array initializers already expanded to the values they reach, keyed by registration read. It is
	// only looked up, never iterated.
	expanded map[*ast.Node]map[int][]*ast.Node
}

func handlerExpansionOf(handlers *HandlerBindings) *handlerExpansion {
	if handlers.expansion == nil {
		handlers.expansion = &handlerExpansion{active: jskit.NewSet[*ast.Node](), expanded: map[*ast.Node]map[int][]*ast.Node{}}
	}
	return handlers.expansion
}

// The handler values an array initializer reaches, expanded once however often a repeated array
// shares its elements, and not at all once a cyclic initializer comes back to itself.
func arrayHandlerValues(array *ast.Node, handlers *HandlerBindings, readPos int) []*ast.Node {
	expansion := handlerExpansionOf(handlers)
	// An empty expansion is still a cached value: the TS `if (cached)` tests an array, which is always truthy.
	if cached, ok := expansion.expanded[array][readPos]; ok {
		return cached
	}
	if expansion.active.Has(array) {
		return []*ast.Node{}
	}
	expansion.active.Add(array)
	reached := jskit.NewSet[*ast.Node]()
	for _, element := range array.Elements() {
		collectHandlerValues(element, handlers, reached, readPos)
	}
	expansion.active.Delete(array)
	values := reached.Values()
	positions := expansion.expanded[array]
	if positions == nil {
		positions = map[int][]*ast.Node{}
	}
	positions[readPos] = values
	expansion.expanded[array] = positions
	return values
}

func collectHandlerValues(argument *ast.Node, handlers *HandlerBindings, reached *jskit.Set[*ast.Node], readPos int) {
	if argument == nil {
		return
	}
	value := skipOuterExpressions(argument)
	if value.Kind == ast.KindArrayLiteralExpression {
		for _, element := range arrayHandlerValues(value, handlers, readPos) {
			reached.Add(element)
		}
		return
	}
	if value.Kind == ast.KindPropertyAccessExpression {
		reached.Add(value)
		return
	}
	if value.Kind != ast.KindIdentifier {
		return
	}
	// A local array of callbacks reaches the registration through its elements, unless a write the
	// registration sees replaces them after the initializer ran.
	initializer := nonReassignedInitializer(value)
	if initializer != nil && initializer.Kind == ast.KindArrayLiteralExpression {
		scope := securitybindings.BindingScopeOf(value)
		if scope == nil || !hasElementWriteBetween(scope, value, initializer.End(), readPos) {
			for _, element := range arrayHandlerValues(initializer, handlers, readPos) {
				reached.Add(element)
			}
		}
		return
	}
	reached.Add(value)
}

func recordHandlerValue(value *ast.Node, handlers *HandlerBindings) {
	if value.Kind == ast.KindPropertyAccessExpression {
		recordMemberHandler(value, handlers)
		return
	}
	if value.Kind != ast.KindIdentifier {
		return
	}
	scope := securitybindings.BindingScopeOf(value)
	if scope == nil {
		return
	}
	names, found := handlers.ByName.Get(scope)
	if !found {
		names = jskit.NewMap[string, []*ast.Node]()
	}
	refs, _ := names.Get(value.Text())
	refs = append(refs, value)
	names.Set(value.Text(), refs)
	handlers.ByName.Set(scope, names)
}

func recordNamedHandler(argument *ast.Node, handlers *HandlerBindings) {
	if argument == nil {
		return
	}
	reached := jskit.NewSet[*ast.Node]()
	collectHandlerValues(argument, handlers, reached, startOf(argument))
	for _, value := range reached.Values() {
		recordHandlerValue(value, handlers)
	}
}

// namedHandlerBindings is namedHandlerBindings of framework-handler-imports.ts; cache is the WeakMap the caller owns.
func namedHandlerBindings(
	file *ast.SourceFile,
	cache *rule.Memo[*ast.SourceFile, *HandlerBindings],
	collect func(node *ast.Node, bindings *HandlerBindings),
) *HandlerBindings {
	return cache.Get(file, func() *HandlerBindings {
		bindings := &HandlerBindings{
			ByName:    jskit.NewMap[*ast.Node, *jskit.Map[string, []*ast.Node]](),
			ViaMember: jskit.NewSet[*ast.Node](),
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			collect(node, bindings)
			tsx.ForEachChild(node, visit)
		}
		visit(file.AsNode())
		return bindings
	})
}

func isRegisteredLocal(fn *ast.Node, bindings *HandlerBindings) bool {
	declaration := handlerDeclaration(fn)
	if declaration == nil {
		return false
	}
	name := declaration.Name()
	if name == nil || name.Kind != ast.KindIdentifier {
		return false
	}
	scope := securitybindings.BindingScopeOf(name)
	if scope == nil {
		return false
	}
	var refs []*ast.Node
	if names, found := bindings.ByName.Get(scope); found {
		refs, _ = names.Get(name.Text())
	}
	if len(refs) == 0 {
		return false
	}
	// A function declaration can be reassigned or replaced by a `var` of the same name like a
	// variable. The declaration hoists to the start of the scope, so any write that runs between the
	// scope entry and the registration replaces the callback it reaches, whether it is written above
	// or below the declaration.
	if declaration.Kind == ast.KindFunctionDeclaration {
		for _, ref := range refs {
			if !hasReassignmentBetween(scope, name.Text(), startOf(scope)-1, startOf(ref)) {
				return true
			}
		}
		return false
	}
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		return true
	}
	for _, ref := range refs {
		if startOf(declaration) < startOf(ref) &&
			!hasReassignmentBetween(scope, name.Text(), declaration.End(), startOf(ref)) {
			return true
		}
	}
	return false
}

// Whether a registration in this file names `fn`, directly or through an object member.
func isRegisteredHandler(fn *ast.Node, bindings *HandlerBindings) bool {
	return bindings.ViaMember.Has(fn) || isRegisteredLocal(fn, bindings)
}

// requireModuleSpecifier returns the module text; "" is the TS undefined (an empty specifier is falsy at every
// reader).
func requireModuleSpecifier(node *ast.Node) string {
	value := skipOuterExpressions(node)
	if value.Kind != ast.KindCallExpression || len(tsx.Arguments(value)) != 1 {
		return ""
	}
	if value.Expression().Kind != ast.KindIdentifier || value.Expression().Text() != "require" {
		return ""
	}
	specifier := tsx.Arguments(value)[0]
	if ast.IsStringLiteralLike(specifier) {
		return specifier.Text()
	}
	return ""
}

func setRequireBinding(
	found *jskit.Map[string, *FrameworkImport],
	localName string,
	module string,
	imported string,
	declaration *ast.Node,
) {
	found.Set(localName, &FrameworkImport{
		Module: module, Imported: imported, TypeOnly: false, IsTopLevelDeclaration: true, Declaration: declaration,
	})
}

func recordRequireDeclaration(declaration *ast.Node, found *jskit.Map[string, *FrameworkImport]) {
	if declaration.Initializer() == nil {
		return
	}
	initializer := skipOuterExpressions(declaration.Initializer())
	name := declaration.Name()
	if name.Kind == ast.KindIdentifier {
		if direct := requireModuleSpecifier(initializer); direct != "" {
			setRequireBinding(found, name.Text(), direct, "*", declaration)
			return
		}
		if initializer.Kind == ast.KindPropertyAccessExpression {
			if fromProperty := requireModuleSpecifier(initializer.Expression()); fromProperty != "" {
				setRequireBinding(found, name.Text(), fromProperty, initializer.Name().Text(), declaration)
			}
		}
		return
	}
	if name.Kind != ast.KindObjectBindingPattern {
		return
	}
	module := requireModuleSpecifier(initializer)
	if module == "" {
		return
	}
	for _, element := range name.Elements() {
		binding := element.AsBindingElement()
		if binding.DotDotDotToken != nil || element.Name().Kind != ast.KindIdentifier {
			continue
		}
		key := binding.PropertyName
		if key == nil {
			key = element.Name()
		}
		if key.Kind == ast.KindIdentifier {
			setRequireBinding(found, element.Name().Text(), module, key.Text(), declaration)
		}
	}
}

// importBindings is importBindings of framework-handler-imports.ts; the map keeps the TS insertion order.
func importBindings(file *ast.SourceFile) *jskit.Map[string, *FrameworkImport] {
	return fileImports.Get(file, func() *jskit.Map[string, *FrameworkImport] {
		found := jskit.NewMap[string, *FrameworkImport]()
		for _, statement := range tsx.Statements(file.AsNode()) {
			if statement.Kind == ast.KindVariableStatement {
				for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
					recordRequireDeclaration(declaration, found)
				}
				continue
			}
			if statement.Kind == ast.KindImportEqualsDeclaration {
				reference := statement.AsImportEqualsDeclaration().ModuleReference
				if reference.Kind == ast.KindExternalModuleReference && ast.IsStringLiteralLike(reference.Expression()) {
					found.Set(statement.Name().Text(), &FrameworkImport{
						Module:                reference.Expression().Text(),
						Imported:              "*",
						TypeOnly:              statement.IsTypeOnly(),
						IsTopLevelDeclaration: true,
					})
					continue
				}
			}
			if statement.Kind != ast.KindImportDeclaration || !ast.IsStringLiteralLike(statement.ModuleSpecifier()) {
				continue
			}
			clause := statement.AsImportDeclaration().ImportClause
			if clause == nil {
				continue
			}
			module := statement.ModuleSpecifier().Text()
			typeOnly := clause.IsTypeOnly()
			if clause.Name() != nil {
				found.Set(clause.Name().Text(), &FrameworkImport{Module: module, TypeOnly: typeOnly, Imported: "default"})
			}
			bindings := clause.AsImportClause().NamedBindings
			if bindings == nil {
				continue
			}
			if bindings.Kind == ast.KindNamespaceImport {
				found.Set(bindings.Name().Text(), &FrameworkImport{Module: module, TypeOnly: typeOnly, Imported: "*"})
				continue
			}
			for _, entry := range bindings.Elements() {
				imported := entry.AsImportSpecifier().PropertyName
				if imported == nil {
					imported = entry.Name()
				}
				found.Set(entry.Name().Text(), &FrameworkImport{
					Module:   module,
					Imported: imported.Text(),
					TypeOnly: typeOnly || entry.IsTypeOnly(),
				})
			}
		}
		return found
	})
}

func importsFrom(file *ast.SourceFile, pattern *jsre.Regexp) bool {
	for _, statement := range tsx.Statements(file.AsNode()) {
		if statement.Kind == ast.KindImportDeclaration && ast.IsStringLiteralLike(statement.ModuleSpecifier()) &&
			pattern.Test(statement.ModuleSpecifier().Text()) {
			return true
		}
	}
	for _, binding := range importBindings(file).Values() {
		if pattern.Test(binding.Module) {
			return true
		}
	}
	return false
}

// IsFrameworkGlobal is isFrameworkGlobal of framework-handler-imports.ts.
func IsFrameworkGlobal(identifier *ast.Node) bool {
	name := identifier.Text()
	if importBindings(ast.GetSourceFileOfNode(identifier)).Has(name) {
		return false
	}
	if _, declared := lexicalConstInitializer(identifier); declared {
		return false
	}
	// Class names also occupy the value namespace for a constructor expression.
	for scope := identifier.Parent; scope != nil; scope = scope.Parent {
		if scope.Kind == ast.KindClassExpression && scope.Name() != nil && scope.Name().Text() == name {
			return false
		}
		if scope.Kind != ast.KindSourceFile && scope.Kind != ast.KindBlock && scope.Kind != ast.KindModuleBlock {
			continue
		}
		for _, statement := range tsx.Statements(scope) {
			if statement.Kind == ast.KindClassDeclaration && statement.Name() != nil && statement.Name().Text() == name {
				return false
			}
		}
	}
	return true
}

func bindingOf(identifier *ast.Node) *FrameworkImport {
	file := ast.GetSourceFileOfNode(identifier)
	binding, found := importBindings(file).Get(identifier.Text())
	if !found {
		return nil
	}
	if !binding.IsTopLevelDeclaration {
		if _, declared := lexicalConstInitializer(identifier); declared {
			return nil
		}
		return binding
	}
	if securitybindings.BindingScopeOf(identifier) != file.AsNode() {
		return nil
	}
	declaration := binding.Declaration
	if declaration != nil {
		if startOf(identifier) <= declaration.End() {
			return nil
		}
		isConst := declaration.Parent.Kind == ast.KindVariableDeclarationList && declaration.Parent.Flags&ast.NodeFlagsConst != 0
		if !isConst && hasReassignmentBetween(file.AsNode(), identifier.Text(), declaration.End(), startOf(identifier)) {
			return nil
		}
	}
	return binding
}

func memberOf(namespace *ast.Node, name string) *FrameworkImport {
	if namespace.Kind != ast.KindIdentifier {
		return nil
	}
	binding := bindingOf(namespace)
	if binding != nil && binding.Imported == "*" {
		copied := *binding
		copied.Imported = name
		return &copied
	}
	return nil
}

func apiImport(callee *ast.Node) *FrameworkImport {
	if callee.Kind == ast.KindIdentifier {
		return bindingOf(callee)
	}
	if callee.Kind == ast.KindPropertyAccessExpression {
		return memberOf(callee.Expression(), callee.Name().Text())
	}
	return nil
}

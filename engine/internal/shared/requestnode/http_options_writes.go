// Whether code may change the time limit of a const options object after its literal.
package requestnode

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// limitWatch is the LimitWatch interface.
type limitWatch struct {
	literal   *ast.Node
	limitKeys []string
	// `&&=` only writes over a truthy value.
	truthyKeys []string
	// Without an own signal, a new prototype can supply one.
	mayInheritSignal bool
	// Whether a call that redefines the object can run before the request reads it.
	runsBeforeRequest func(write *ast.Node) bool
	// Bindings already followed, apart for helpers called too late to redefine the object.
	visited  limitVisited
	followed map[*ast.Node]bool
}

type limitVisited struct {
	early map[*ast.Node]bool
	late  map[*ast.Node]bool
}

// bindingUseTables are the TypeScript's WeakMaps `identifierNames` and `declarationUses`: a file's identifiers by name,
// and the uses of each declaration by name and position. Both are kept because every request that shares a helper asks
// again. They live as long as the program the checker belongs to.
type bindingUseTables struct {
	pending         map[*ast.SourceFile][]*ast.Node
	identifierNames map[*ast.SourceFile]map[string][]*ast.Node
	declarationUses map[*ast.SourceFile]map[string]map[int][]*ast.Node
}

var bindingUseTablesKey = rule.NewKey[*bindingUseTables]("requestnode.bindingUseTables")

func identifiersNamed(tables *bindingUseTables, sourceFile *ast.SourceFile, name string) []*ast.Node {
	if names, known := tables.identifierNames[sourceFile]; known {
		return names[name]
	}
	// The first lookup only needs one name. Keep identifiers in traversal
	// order so a second distinct lookup can index them without revisiting the AST.
	identifiers, pending := tables.pending[sourceFile]
	if !pending {
		if tables.pending == nil {
			tables.pending = make(map[*ast.SourceFile][]*ast.Node)
		}
		// The parser's intern table is only a capacity hint. In particular it
		// can contain many keys that are not identifiers in the final tree.
		const maxInitialIdentifiers = 1024
		identifiers = make([]*ast.Node, 0, min(len(sourceFile.Identifiers), maxInitialIdentifiers))
		var matches []*ast.Node
		tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
			if ast.IsIdentifier(node) {
				identifiers = append(identifiers, node)
				if node.Text() == name {
					matches = append(matches, node)
				}
			}
		})
		tables.pending[sourceFile] = identifiers
		return matches
	}
	delete(tables.pending, sourceFile)
	names := make(map[string][]*ast.Node, min(len(identifiers), len(sourceFile.Identifiers)))
	for _, identifier := range identifiers {
		key := identifier.Text()
		names[key] = append(names[key], identifier)
	}
	tables.identifierNames[sourceFile] = names
	return names[name]
}

// usesByPosition resolves every identifier of one name once, grouped by where it is declared.
func usesByPosition(tables *bindingUseTables, sourceFile *ast.SourceFile, name string, typeChecker *checker.Checker) map[int][]*ast.Node {
	names, known := tables.declarationUses[sourceFile]
	if !known {
		names = map[string]map[int][]*ast.Node{}
		tables.declarationUses[sourceFile] = names
	}
	if positions, found := names[name]; found {
		return positions
	}
	positions := map[int][]*ast.Node{}
	for _, identifier := range identifiersNamed(tables, sourceFile, name) {
		symbol := typeChecker.GetSymbolAtLocation(identifier)
		if symbol == nil || len(symbol.Declarations) == 0 {
			continue
		}
		target := symbol.Declarations[0]
		if ast.GetSourceFileOfNode(target) == sourceFile {
			positions[target.Pos()] = append(positions[target.Pos()], identifier)
		}
	}
	names[name] = positions
	return positions
}

// BindingUses is bindingUses: every use of a variable or parameter in its file. declaration is a VariableDeclaration,
// ParameterDeclaration or BindingElement.
func BindingUses(declaration *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	if !ast.IsIdentifier(declaration.Name()) {
		return []*ast.Node{}
	}
	tables := bindingUseTablesKey.InChecker(typeChecker, func() *bindingUseTables {
		return &bindingUseTables{
			identifierNames: map[*ast.SourceFile]map[string][]*ast.Node{},
			declarationUses: map[*ast.SourceFile]map[string]map[int][]*ast.Node{},
		}
	})
	positions := usesByPosition(tables, ast.GetSourceFileOfNode(declaration), declaration.Name().Text(), typeChecker)
	uses := []*ast.Node{}
	for _, use := range positions[declaration.Pos()] {
		if use != declaration.Name() {
			uses = append(uses, use)
		}
	}
	return uses
}

func contains(outer *ast.Node, inner *ast.Node) bool {
	return outer.Pos() <= inner.Pos() && inner.End() <= outer.End()
}

// OrderBeforeRequest is orderBeforeRequest.
func OrderBeforeRequest(literal *ast.Node, request *ast.Node) func(write *ast.Node) bool {
	sameExecutionBody := tsx.FindAncestor(literal, ast.IsFunctionLike) == tsx.FindAncestor(request, ast.IsFunctionLike)
	return func(write *ast.Node) bool {
		// A loop that keeps the same object runs a later write before its next request.
		if tsx.FindAncestor(write, func(node *ast.Node) bool {
			return coresyntaxast.IsLoopStatement(node) && contains(node, request) && !contains(node, literal)
		}) != nil {
			return true
		}
		return write.Pos() >= literal.End() && (!sameExecutionBody || write.Pos() < request.Pos())
	}
}

// writesMember: an assignment, update, destructuring target or `delete` of `options.key` or `options[key]`.
func writesMember(access *ast.Node, watch *limitWatch) bool {
	target := sharedmisc.OutermostExpression(access)
	parent := tsx.Parent(target)
	if !ast.IsAssignmentTarget(target) && !ast.IsDeleteExpression(parent) {
		return false
	}
	key, hasKey := coresyntaxast.StaticMemberName(access)
	if !hasKey {
		return ast.IsElementAccessExpression(access)
	}
	if key == "__proto__" {
		return watch.mayInheritSignal
	}
	if !slices.Contains(watch.limitKeys, key) {
		return false
	}
	isLogicalAnd := ast.IsBinaryExpression(parent) &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandEqualsToken
	return !isLogicalAnd || slices.Contains(watch.truthyKeys, key)
}

func readsThis(node *ast.Node) bool {
	if node.Kind == ast.KindThisKeyword {
		return true
	}
	return tsx.ForEachChildUntil(node, readsThis)
}

// runsOwnCode: a method or accessor of the literal runs with the object as `this`, so it can set a limit.
func runsOwnCode(access *ast.Node, literal *ast.Node) bool {
	key, hasKey := coresyntaxast.StaticMemberName(access)
	target := sharedmisc.OutermostExpression(access)
	parent := tsx.Parent(target)
	isCalled := ast.IsCallExpression(parent) && expressionOf(parent) == target
	for _, member := range literal.Properties() {
		if hasKey {
			name, ok := coresyntaxast.StaticPropertyName(member.Name(), nil)
			if !ok || name != key {
				continue
			}
		}
		if ast.IsGetAccessorDeclaration(member) || ast.IsSetAccessorDeclaration(member) {
			if readsThis(member) {
				return true
			}
			continue
		}
		method := member
		if ast.IsPropertyAssignment(member) {
			method = skipOuterExpressions(member.Initializer())
		}
		if isCalled && (ast.IsMethodDeclaration(method) || ast.IsFunctionExpression(method)) && readsThis(method) {
			return true
		}
	}
	return false
}

// definesLimit: `Object.defineProperties(options, descriptors)`, unless every descriptor is known to miss the limits.
func definesLimit(descriptors *ast.Node, limitKeys []string) bool {
	var literal *ast.Node
	if descriptors != nil {
		literal = skipOuterExpressions(descriptors)
	}
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return true
	}
	for _, key := range limitKeys {
		property, unknown := coresyntaxast.EffectiveProperty(literal, key, nil, 0)
		if property != nil || unknown {
			return true
		}
	}
	return false
}

// mutatesArgument: `Object.assign(options, ...)`, `Reflect.set(options, ...)` and the like.
func mutatesArgument(call *ast.Node, watch *limitWatch) bool {
	callee := skipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	owner := skipOuterExpressions(callee.Expression())
	if !ast.IsIdentifier(owner) || (owner.Text() != "Object" && owner.Text() != "Reflect") {
		return false
	}
	key := astkit.Argument(call, 1)
	touchesLimit := func() bool {
		return key == nil || !ast.IsStringLiteralLike(key) || slices.Contains(watch.limitKeys, key.Text())
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	switch name {
	case "assign":
		return owner.Text() == "Object"
	case "set", "deleteProperty":
		return owner.Text() == "Reflect" && touchesLimit()
	case "defineProperty":
		return watch.runsBeforeRequest(call) && touchesLimit()
	case "defineProperties":
		return watch.runsBeforeRequest(call) && definesLimit(key, watch.limitKeys)
	case "setPrototypeOf":
		return watch.mayInheritSignal && watch.runsBeforeRequest(call)
	default:
		return false
	}
}

// calledFunction: the function a callee names, when its body is visible here; nil where TypeScript returns undefined.
func calledFunction(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := skipOuterExpressions(call.Expression())
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		// The first declaration of an overloaded function is a signature; only the implementation has the writes.
		for _, candidate := range symbol.Declarations {
			if (ast.IsFunctionDeclaration(candidate) || ast.IsMethodDeclaration(candidate)) && candidate.Body() != nil {
				declaration = candidate
				break
			}
		}
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	if declaration == nil {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) || ast.IsMethodDeclaration(declaration) {
		return declaration
	}
	if !ast.IsVariableDeclaration(declaration) && !ast.IsPropertyAssignment(declaration) {
		return nil
	}
	var value *ast.Node
	if initializer := declaration.Initializer(); initializer != nil {
		value = skipOuterExpressions(initializer)
	}
	if value != nil && (ast.IsArrowFunction(value) || ast.IsFunctionExpression(value)) {
		return value
	}
	return nil
}

// isWrittenByHelper: whether a helper with a visible body writes through the parameter that receives the object.
func isWrittenByHelper(call *ast.Node, argument *ast.Node, watch *limitWatch, typeChecker *checker.Checker) bool {
	position := -1
	for index, candidate := range tsx.Arguments(call) {
		if tsx.Unreparse(candidate) == argument {
			position = index
			break
		}
	}
	function := calledFunction(call, typeChecker)
	if function == nil {
		return false
	}
	var parameters []*ast.Node
	for _, parameter := range tsx.Parameters(function) {
		if !ast.IsIdentifier(parameter.Name()) || parameter.Name().Text() != "this" {
			parameters = append(parameters, parameter)
		}
	}
	if position < 0 || position >= len(parameters) {
		return false
	}
	runsBefore := watch.runsBeforeRequest(call)
	followed := watch.visited.late
	if runsBefore {
		followed = watch.visited.early
	}
	helperWatch := *watch
	helperWatch.followed = followed
	helperWatch.runsBeforeRequest = func(*ast.Node) bool { return runsBefore }
	return isWrittenThrough(parameters[position], &helperWatch, typeChecker)
}

// isWrittenThrough follows the object through `const alias = options` and into local helpers.
func isWrittenThrough(declaration *ast.Node, watch *limitWatch, typeChecker *checker.Checker) bool {
	if watch.followed[declaration] {
		return false
	}
	watch.followed[declaration] = true
	for _, use := range BindingUses(declaration, typeChecker) {
		value := sharedmisc.OutermostExpression(use)
		parent := tsx.Parent(value)
		if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && expressionOf(parent) == value {
			if writesMember(parent, watch) || runsOwnCode(parent, watch.literal) {
				return true
			}
			continue
		}
		if ast.IsCallExpression(parent) && expressionOf(parent) != value {
			if (astkit.Argument(parent, 0) == value && mutatesArgument(parent, watch)) ||
				isWrittenByHelper(parent, value, watch, typeChecker) {
				return true
			}
			continue
		}
		if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == value && isWrittenThrough(parent, watch, typeChecker) {
			return true
		}
	}
	return false
}

// MayWriteLimit is mayWriteLimit.
func MayWriteLimit(literal *ast.Node, request *ast.Node, limitKeys []string, truthyKeys []string, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(request)
	if symbol == nil || len(symbol.Declarations) == 0 || !ast.IsVariableDeclaration(symbol.Declarations[0]) {
		return true
	}
	declaration := symbol.Declarations[0]
	visited := limitVisited{early: map[*ast.Node]bool{}, late: map[*ast.Node]bool{}}
	signal, signalUnknown := coresyntaxast.EffectiveProperty(literal, "signal", nil, 0)
	watch := &limitWatch{
		visited:    visited,
		followed:   visited.early,
		literal:    literal,
		limitKeys:  limitKeys,
		truthyKeys: truthyKeys,
		mayInheritSignal: len(limitKeys) == 1 && limitKeys[0] == "signal" &&
			signal == nil && !signalUnknown,
		runsBeforeRequest: OrderBeforeRequest(literal, request),
	}
	return isWrittenThrough(declaration, watch, typeChecker)
}

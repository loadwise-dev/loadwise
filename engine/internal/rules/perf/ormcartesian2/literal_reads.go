package ormcartesian2

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// How far a helper is followed. A helper deeper than this is unknown, which fails the proof.
const maxReadHelperDepth = 3

var (
	prismaReadMethods = map[string]bool{"findMany": true, "findUnique": true, "findUniqueOrThrow": true,
		"findFirst": true, "findFirstOrThrow": true, "count": true, "aggregate": true, "groupBy": true}
	repositoryReadMethods = map[string]bool{"find": true, "findBy": true, "findOne": true, "findOneBy": true,
		"findOneOrFail": true, "findOneByOrFail": true, "findAndCount": true, "findAndCountBy": true, "count": true,
		"countBy": true, "exists": true, "existsBy": true}
	// Built-in objects whose methods only compute, apart from the ones that change their receiver.
	pureInterfaces = map[string]bool{"Array": true, "ReadonlyArray": true, "ArrayConstructor": true, "String": true,
		"StringConstructor": true, "Object": true, "ObjectConstructor": true, "Math": true, "Date": true,
		"DateConstructor": true, "JSON": true, "Number": true, "NumberConstructor": true, "BooleanConstructor": true,
		"Map": true, "ReadonlyMap": true, "MapConstructor": true, "Set": true, "ReadonlySet": true,
		"SetConstructor": true, "RegExp": true, "ErrorConstructor": true, "PromiseConstructor": true}
	mutatingMethods = map[string]bool{"push": true, "pop": true, "shift": true, "unshift": true, "splice": true,
		"sort": true, "reverse": true, "fill": true, "copyWithin": true, "set": true, "add": true, "delete": true,
		"clear": true}
	// These change their first argument.
	mutatingObjectMethods = map[string]bool{"assign": true, "defineProperty": true, "defineProperties": true,
		"setPrototypeOf": true, "freeze": true, "seal": true, "preventExtensions": true}
	pureGlobalFunctions = map[string]bool{"parseInt": true, "parseFloat": true, "isNaN": true, "isFinite": true,
		"encodeURIComponent": true, "decodeURIComponent": true, "encodeURI": true, "decodeURI": true}
	pureConstructors = map[string]bool{"Date": true, "Map": true, "Set": true, "Array": true, "Error": true,
		"TypeError": true, "RangeError": true, "URL": true, "URLSearchParams": true, "RegExp": true}
	// Reads that answer with an array, and the methods of one that leave it unchanged.
	listReadMethods  = map[string]bool{"findMany": true, "find": true, "findBy": true}
	listValueMethods = map[string]bool{"map": true, "filter": true, "slice": true, "some": true, "every": true,
		"find": true, "reduce": true, "flatMap": true, "includes": true, "indexOf": true, "join": true}
	// Names that hand a read the caller's connection, where reads cannot overlap.
	connectionName = map[string]bool{"tx": true, "trx": true, "transaction": true, "session": true,
		"manager": true, "entityManager": true, "queryRunner": true, "conn": true, "connection": true}
	transactionMember = map[string]bool{"tx": true, "trx": true, "transaction": true, "queryRunner": true}
)

// What an expression was proven to do. unproven covers writes and everything that could not be followed.
type readEffect struct{ reads, unproven bool }

func (effect *readEffect) add(other readEffect) {
	effect.reads = effect.reads || other.reads
	effect.unproven = effect.unproven || other.unproven
}

type readProof struct {
	context *rule.Context
	// The function bodies being followed, so recursion ends.
	following map[*ast.Node]bool
}

// independentReadDetails proves every awaited value is a database read outside a transaction, and that nothing else
// happens on the way to it.
func independentReadDetails(context *rule.Context, literal *ast.Node, awaits []*ast.Node) *rule.Object {
	if context.Checker == nil || insideTransaction(literal) || analyzers.IsTestSourceIn(context, context.FileName()) {
		return nil
	}
	proof := readProof{context: context, following: map[*ast.Node]bool{}}
	for _, awaited := range awaits {
		call := coresyntaxast.SkipParentheses(tsx.Unreparse(awaited.Expression()))
		if !ast.IsCallExpression(call) {
			return nil
		}
		if effect := proof.effectOf(call, call, 0); !effect.reads || effect.unproven {
			return nil
		}
	}
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.IndependentReads)
}

// insideTransaction reports a transaction callback at any depth around the node.
func insideTransaction(node *ast.Node) bool {
	for function := tsx.FindAncestor(node, ast.IsFunctionLike); function != nil; function = tsx.FindAncestor(tsx.Parent(function), ast.IsFunctionLike) {
		owner := tsx.Parent(function)
		if owner == nil || !ast.IsCallExpression(owner) {
			continue
		}
		if name, named := coresyntaxast.CalleeName(owner, coresyntaxast.SkipParentheses); named && transactionMethods[name] {
			return true
		}
	}
	return false
}

// effectOf proves a subtree of scope, the function or awaited call whose own variables it may freely change.
func (proof *readProof) effectOf(node, scope *ast.Node, depth int) readEffect {
	var effect readEffect
	visit := func(child *ast.Node) {
		if effect.unproven {
			return
		}
		switch {
		case ast.IsCallExpression(child):
			effect.add(proof.callEffect(child, scope, depth))
		case ast.IsNewExpression(child):
			effect.unproven = !proof.isPureConstruction(child)
		case ast.IsTaggedTemplateExpression(child), child.Kind == ast.KindDeleteExpression, child.Kind == ast.KindYieldExpression:
			effect.unproven = true
		default:
			if target := writtenTarget(child); target != nil {
				effect.unproven = !proof.isLocalWrite(target, scope)
			}
		}
	}
	visit(node)
	tsx.ForEachDescendant(node, visit)
	return effect
}

func writtenTarget(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindBinaryExpression:
		if ast.IsAssignmentExpression(node, false) {
			return node.AsBinaryExpression().Left
		}
	case ast.KindPrefixUnaryExpression:
		if isWriteOperator(node.AsPrefixUnaryExpression().Operator) {
			return node.AsPrefixUnaryExpression().Operand
		}
	case ast.KindPostfixUnaryExpression:
		if isWriteOperator(node.AsPostfixUnaryExpression().Operator) {
			return node.AsPostfixUnaryExpression().Operand
		}
	}
	return nil
}

// Rebinding a variable of the scope is private to it. Changing a member is only when the scope created the value.
func (proof *readProof) isLocalWrite(target, scope *ast.Node) bool {
	target = coresyntaxast.SkipParentheses(tsx.Unreparse(target))
	if ast.IsIdentifier(target) {
		return proof.localDeclaration(target, scope) != nil
	}
	return (ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target)) &&
		proof.isFreshLocal(target.Expression(), scope)
}

func (proof *readProof) localDeclaration(name, scope *ast.Node) *ast.Node {
	symbol := sharedmisc.SymbolOf(name, proof.context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(scope) ||
		declaration.Pos() < scope.Pos() || declaration.End() > scope.End() {
		return nil
	}
	return declaration
}

// isFreshLocal holds for a literal, or a const of the scope that holds one, so no one else can see the change.
func (proof *readProof) isFreshLocal(value, scope *ast.Node) bool {
	value = ast.SkipOuterExpressions(tsx.Unreparse(value), ast.OEKAll)
	if ast.IsIdentifier(value) {
		declaration := proof.localDeclaration(value, scope)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil ||
			tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
			return false
		}
		value = ast.SkipOuterExpressions(tsx.Unreparse(declaration.Initializer()), ast.OEKAll)
	}
	return ast.IsArrayLiteralExpression(value) || ast.IsObjectLiteralExpression(value) || ast.IsNewExpression(value)
}

func (proof *readProof) isPureConstruction(node *ast.Node) bool {
	constructor := tsx.Unreparse(node.Expression())
	if !ast.IsIdentifier(constructor) || !pureConstructors[constructor.Text()] {
		return false
	}
	symbol := proof.context.Checker.GetSymbolAtLocation(constructor)
	return symbol != nil && len(symbol.Declarations) > 0 &&
		rule.IsDefaultLibrary(proof.context.Checker, ast.GetSourceFileOfNode(symbol.Declarations[0]))
}

// callEffect judges the call itself. effectOf visits its receiver and arguments.
func (proof *readProof) callEffect(call, scope *ast.Node, depth int) readEffect {
	if !proof.passesOnlyValues(call) {
		return readEffect{unproven: true}
	}
	callee := coresyntaxast.SkipParentheses(tsx.Unreparse(call.Expression()))
	if ast.IsPropertyAccessExpression(callee) && (proof.isPrismaRead(callee) || proof.isRepositoryRead(callee)) {
		return readEffect{reads: true, unproven: !proof.usesSharedConnection(callee.Expression())}
	}
	if proof.isPureBuiltIn(call, callee, scope) || proof.isReadListMethod(callee) {
		return readEffect{}
	}
	helper := proof.helper(call)
	if helper == nil || depth >= maxReadHelperDepth {
		return readEffect{unproven: true}
	}
	if proof.following[helper] {
		return readEffect{}
	}
	proof.following[helper] = true
	defer delete(proof.following, helper)
	return proof.effectOf(helper, helper, depth+1)
}

// A function passed by name runs code the walk never sees, and a connection passed on makes the callee share it.
func (proof *readProof) passesOnlyValues(call *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		argument = ast.SkipOuterExpressions(tsx.Unreparse(argument), ast.OEKAll)
		if ast.IsIdentifier(argument) && connectionName[argument.Text()] {
			return false
		}
		if ast.IsIdentifier(argument) && (argument.Text() == "Boolean" || argument.Text() == "String" || argument.Text() == "Number") {
			continue
		}
		if (ast.IsIdentifier(argument) || ast.IsPropertyAccessExpression(argument)) &&
			len(proof.context.Checker.GetCallSignatures(proof.context.Checker.GetTypeAtLocation(argument))) > 0 {
			return false
		}
	}
	return true
}

func (proof *readProof) isPureBuiltIn(call, callee, scope *ast.Node) bool {
	if ast.IsIdentifier(callee) && pureGlobalFunctions[callee.Text()] {
		symbol := proof.context.Checker.GetSymbolAtLocation(callee)
		return symbol != nil && len(symbol.Declarations) > 0 &&
			rule.IsDefaultLibrary(proof.context.Checker, ast.GetSourceFileOfNode(symbol.Declarations[0]))
	}
	owner, standard := collections.StandardInterface(call, proof.context.Checker)
	if !standard || !pureInterfaces[owner] {
		return false
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return true
	}
	method := callee.Name().Text()
	if owner == "ObjectConstructor" && mutatingObjectMethods[method] {
		arguments := tsx.Arguments(call)
		return len(arguments) > 0 && proof.isFreshLocal(arguments[0], scope)
	}
	changesReceiver := mutatingMethods[method] || owner == "Date" && strings.HasPrefix(method, "set")
	return !changesReceiver || proof.isFreshLocal(callee.Expression(), scope)
}

// Without a generated client the rows of a list read are typed any, yet the read still answers with an array.
func (proof *readProof) isReadListMethod(callee *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(callee) || !listValueMethods[callee.Name().Text()] {
		return false
	}
	rows := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(rows) {
		return false
	}
	symbol := proof.context.Checker.GetSymbolAtLocation(rows)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil ||
		tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	awaited := tsx.Unreparse(declaration.Initializer())
	if !ast.IsAwaitExpression(awaited) {
		return false
	}
	read := coresyntaxast.SkipParentheses(tsx.Unreparse(awaited.Expression()))
	if !ast.IsCallExpression(read) {
		return false
	}
	method := tsx.Unreparse(read.Expression())
	return ast.IsPropertyAccessExpression(method) && listReadMethods[method.Name().Text()] &&
		(proof.isPrismaRead(method) || proof.isRepositoryRead(method))
}

// helper is the project function a call resolves to, or nil.
func (proof *readProof) helper(call *ast.Node) *ast.Node {
	signature := proof.context.Checker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsFunctionLike(declaration) || declaration.Body() == nil ||
		ast.GetSourceFileOfNode(declaration).IsDeclarationFile ||
		strings.Contains(ast.GetSourceFileOfNode(declaration).FileName(), "/node_modules/") {
		return nil
	}
	return declaration
}

// usesSharedConnection holds for a client the whole process shares: a member of this, an import, or a module
// constant. A parameter or local may be the caller's transaction.
func (proof *readProof) usesSharedConnection(receiver *ast.Node) bool {
	for {
		receiver = ast.SkipOuterExpressions(tsx.Unreparse(receiver), ast.OEKAll)
		if !ast.IsPropertyAccessExpression(receiver) {
			break
		}
		if transactionMember[receiver.Name().Text()] {
			return false
		}
		receiver = receiver.Expression()
	}
	if receiver.Kind == ast.KindThisKeyword {
		return true
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := proof.context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if ast.IsImportClause(declaration) || ast.IsImportSpecifier(declaration) || ast.IsNamespaceImport(declaration) {
		return true
	}
	return ast.IsVariableDeclaration(declaration) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 &&
		ast.IsSourceFile(tsx.Parent(tsx.Parent(tsx.Parent(declaration))))
}

func (proof *readProof) isPrismaRead(callee *ast.Node) bool {
	if !prismaReadMethods[callee.Name().Text()] || !ast.IsPropertyAccessExpression(tsx.Unreparse(callee.Expression())) {
		return false
	}
	modelName, _ := ormprisma.PrismaModelName(proof.context.FS(), callee.Name(), proof.context.Checker)
	return modelName != ""
}

// A TypeORM repository is recognized by what its declaration names, so uninstalled packages do not matter.
func (proof *readProof) isRepositoryRead(callee *ast.Node) bool {
	if !repositoryReadMethods[callee.Name().Text()] {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	if receiver.Kind == ast.KindThisKeyword {
		class := tsx.FindAncestor(receiver, ast.IsClassLike)
		if class == nil {
			return false
		}
		heritage := ast.GetClassExtendsHeritageElement(class)
		return heritage != nil && proof.isTypeormName(heritage.Expression())
	}
	name := receiver
	if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name()
	}
	symbol := sharedmisc.SymbolOf(name, proof.context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declared := tsx.DeclaredType(symbol.ValueDeclaration)
	return declared != nil && ast.IsTypeReferenceNode(declared) && proof.isTypeormName(declared.AsTypeReferenceNode().TypeName)
}

func (proof *readProof) isTypeormName(name *ast.Node) bool {
	if !ast.IsIdentifier(name) || (name.Text() != "Repository" && name.Text() != "TreeRepository") {
		return false
	}
	module := importedModule(ast.GetSourceFileOfNode(name), name.Text())
	return strings.Contains(module, "typeorm")
}

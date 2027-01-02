package ormcartesian2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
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
	// Only later reads would sample the clock earlier under Promise.all.
	startsEarlier bool
	// Active helpers and their consuming call, or nil for discarded results.
	following map[*ast.Node]*ast.Node
}

// independentReadDetails proves every awaited value is a database read outside a transaction, and that nothing else
// happens on the way to it.
func independentReadDetails(context *rule.Context, literal *ast.Node, awaits []*ast.Node) *rule.Object {
	if context.Checker == nil || insideTransaction(literal) || analyzers.IsTestSourceIn(context, context.FileName()) {
		return nil
	}
	proof := readProof{context: context, following: map[*ast.Node]*ast.Node{}}
	for index, awaited := range awaits {
		proof.startsEarlier = index > 0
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
			called := proof.callEffect(child, scope, depth)
			if called.reads && proof.following[scope] != nil && proof.skipsBranch(scope, child) {
				called.reads = false
			}
			effect.add(called)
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
	if ast.IsArrowFunction(node) {
		body := coresyntaxast.SkipParentheses(tsx.Unreparse(node.Body()))
		if ast.IsArrowFunction(body) || ast.IsFunctionExpression(body) {
			// Calling a factory evaluates its parameters and creates a function.
			// An immediately invoked result has its own resolved call and scope.
			for _, parameter := range tsx.Parameters(node) {
				tsx.ForEachDescendant(parameter, visit)
			}
			return effect
		}
	}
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
	if proof.startsEarlier && constructor.Text() == "Date" {
		// A spread may supply no arguments, making this a clock read.
		arguments := tsx.Arguments(node)
		if len(arguments) == 0 || ast.IsSpreadElement(arguments[0]) {
			return false
		}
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
	if ast.IsPropertyAccessExpression(callee) {
		prisma := proof.isPrismaRead(callee)
		if prisma && !proof.consumesResult(call, scope) {
			return readEffect{unproven: true}
		}
		if prisma || proof.isRepositoryRead(callee) {
			return readEffect{reads: true, unproven: !proof.usesSharedConnection(callee.Expression())}
		}
	}
	if proof.isPureBuiltIn(call, callee, scope) || proof.isReadListMethod(callee) {
		return readEffect{}
	}
	helper := proof.helper(call)
	if helper == nil || depth >= maxReadHelperDepth {
		return readEffect{unproven: true}
	}
	if _, active := proof.following[helper]; active {
		return readEffect{}
	}
	var consumer *ast.Node
	if proof.consumesResult(call, scope) {
		consumer = call
	}
	proof.following[helper] = consumer
	defer delete(proof.following, helper)
	return proof.effectOf(helper, helper, depth+1)
}

// A synchronous helper can forward a lazy Prisma query to its caller.
// A callback merely declared or returned by the helper has not run.
func (proof *readProof) consumesResult(call, scope *ast.Node) bool {
	if call == scope {
		return true // The literal directly awaits this call.
	}
	owner := coresyntaxast.EnclosingFunction(call)
	value := proof.joinedPromise(call)
	parent := tsx.Parent(value)
	if !ast.IsFunctionLike(scope) {
		return owner == coresyntaxast.EnclosingFunction(scope) && (value == scope || ast.IsAwaitExpression(parent))
	}
	if owner != scope || proof.following[scope] == nil || coresyntaxast.IsGeneratorFunction(scope) {
		return false
	}
	if ast.IsAwaitExpression(parent) || ast.IsReturnStatement(parent) || scope.Body() == value {
		return !proof.returnsBeforeWait(scope, value)
	}
	if !ast.IsVariableDeclaration(parent) || parent.Initializer() != value || !ast.IsIdentifier(parent.Name()) ||
		!coresyntaxast.IsConstDeclaration(parent) {
		return false
	}
	for _, use := range coresyntaxast.ReferencesOf(parent.Name(), scope.Body(), proof.context.Checker) {
		if use.Pos() >= parent.End() && proof.waitsInBody(proof.joinedPromise(use), scope) {
			return true
		}
	}
	return false
}

// Starting a combinator doesn't make the enclosing helper wait for it.
func (proof *readProof) joinedPromise(node *ast.Node) *ast.Node {
	value := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(value)
	if (!ast.IsArrayLiteralExpression(parent) && !ast.IsCallExpression(parent)) ||
		!queryloopsquery.ConsumesLazyQuery(value, proof.context.Checker) {
		return value
	}
	if ast.IsArrayLiteralExpression(parent) {
		parent = tsx.Parent(sharedmisc.OutermostExpression(parent))
		method := tsx.Unreparse(parent.Expression()).Name().Text()
		if method != "all" && method != "allSettled" {
			return value
		}
	}
	return sharedmisc.OutermostExpression(parent)
}

// Follow one immutable binding into a direct return, await or awaited
// initializer. A callback or conditional use need not run.
func (proof *readProof) waitsInBody(value, scope *ast.Node) bool {
	step := tsx.Parent(value)
	if ast.IsAwaitExpression(step) {
		step = tsx.Parent(sharedmisc.OutermostExpression(step))
		if ast.IsVariableDeclaration(step) {
			step = tsx.Parent(tsx.Parent(step))
		}
	} else if !ast.IsReturnStatement(step) {
		return false
	}
	return tsx.Parent(step) == scope.Body() && !proof.returnsBeforeWait(scope, value)
}

// A named Prisma query stays lazy until the helper actually reaches its wait.
func (proof *readProof) returnsBeforeWait(scope, value *ast.Node) bool {
	if !ast.IsBlock(scope.Body()) {
		return false
	}
	for _, statement := range tsx.Statements(scope.Body()) {
		if statement.End() > value.Pos() {
			break
		}
		if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
			return true
		}
		if ast.IsIfStatement(statement) && proof.takesReturnGuard(scope, statement) {
			return true
		}
	}
	return false
}

func (proof *readProof) takesReturnGuard(scope, statement *ast.Node) bool {
	branch := statement.AsIfStatement()
	exit := branch.ThenStatement
	if ast.IsBlock(exit) && len(tsx.Statements(exit)) == 1 {
		exit = tsx.Statements(exit)[0]
	}
	if !ast.IsReturnStatement(exit) && !ast.IsThrowStatement(exit) {
		return false
	}
	return proof.guardEquals(scope, statement, true)
}

// A default or an explicit argument can exclude the arm containing the
// read. Keep any unknown effects and reads in the other arm.
func (proof *readProof) skipsBranch(scope, call *ast.Node) bool {
	for child := call; child != nil && child != scope; child = child.Parent {
		parent := child.Parent
		if parent == nil || !ast.IsIfStatement(parent) {
			continue
		}
		branch := parent.AsIfStatement()
		if child != branch.Expression && proof.guardEquals(scope, parent, child == branch.ElseStatement) {
			return true
		}
	}
	return false
}

func (proof *readProof) guardEquals(scope, statement *ast.Node, expected bool) bool {
	condition := sharedmisc.UnwrapExpression(statement.AsIfStatement().Expression)
	negated := ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	if negated {
		condition = sharedmisc.UnwrapExpression(condition.AsPrefixUnaryExpression().Operand)
	}
	if !ast.IsIdentifier(condition) {
		return false
	}
	checker := proof.context.Checker
	symbol := checker.GetSymbolAtLocation(condition)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return false
	}
	parameter := symbol.ValueDeclaration
	parameters := tsx.Parameters(scope)
	if len(parameters) > 0 && ast.IsThisParameter(parameters[0]) {
		parameters = parameters[1:]
	}
	index := slices.Index(parameters, parameter)
	arguments := tsx.Arguments(proof.following[scope])
	if index < 0 || parameter.AsParameterDeclaration().DotDotDotToken != nil || slices.ContainsFunc(arguments, ast.IsSpreadElement) {
		return false
	}
	value := parameter.Initializer()
	if index < len(arguments) {
		argument := sharedmisc.UnwrapExpression(arguments[index])
		if !ast.IsVoidExpression(argument) && !coresyntaxast.IsUnshadowedGlobal(argument, "undefined", checker) {
			value = argument
		}
	}
	wantTruthy := expected != negated
	matches := !wantTruthy && (value == nil || coresyntaxast.StaticFalsy(value, checker)) ||
		wantTruthy && value != nil && coresyntaxast.StaticTruthy(value, checker)
	return matches && !collections.MayChangeBefore(symbol, scope.Body(), statement.Pos(), checker)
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
	if proof.startsEarlier && owner == "DateConstructor" {
		// Date() and Date.now() read the clock, including through aliases.
		signature := proof.context.Checker.GetResolvedSignature(call)
		if signature == nil || signature.Declaration() == nil || signature.Declaration().Kind != ast.KindMethodSignature {
			return false
		}
		name := signature.Declaration().Name().Text()
		return name == "parse" || name == "UTC"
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
		if heritage == nil {
			return false
		}
		return proof.isTypeormName(heritage.Expression()) ||
			callee.Name().Text() == "count" && proof.inheritedCount(receiver, class, heritage.Expression())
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

// A local subclass can forward the shared DataSource manager through one
// base constructor. Do not infer this from the class name or a manager type alone.
func (proof *readProof) inheritedCount(receiver, class, parent *ast.Node) bool {
	method := tsx.FindAncestor(receiver, ast.IsFunctionLike)
	if method == nil || !ast.IsMethodDeclaration(method) || method.Parent != class || method.Body() == nil ||
		tsx.HasModifier(method, ast.KindStaticKeyword) || len(tsx.Parameters(method)) != 0 || !ast.IsIdentifier(parent) {
		return false
	}
	// Earlier statements could rebind the method or replace the manager.
	statements := tsx.Statements(method.Body())
	if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
		return false
	}
	typeChecker := proof.context.Checker
	symbol := typeChecker.GetSymbolAtLocation(parent)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) != 1 || !ast.IsClassDeclaration(symbol.Declarations[0]) {
		return false
	}
	base := symbol.Declarations[0]
	file := ast.GetSourceFileOfNode(base)
	heritage := ast.GetClassExtendsHeritageElement(base)
	if file.IsDeclarationFile || strings.Contains(file.FileName(), "/node_modules/") || heritage == nil ||
		!ast.IsIdentifier(heritage.Expression()) {
		return false
	}
	module := importedModule(file, heritage.Expression().Text())
	if module != "typeorm" && module != "@n8n/typeorm" {
		return false
	}
	exported, ok := collections.ImportedName(heritage.Expression(), typeChecker, []string{module})
	if !ok || exported != "Repository" || !proof.countManager(base, module, true) {
		return false
	}
	return proof.countManager(class, module, false)
}

// Only accept constructors consisting solely of super(...). A third argument
// to TypeORM Repository can bind it to a transaction's QueryRunner.
func (proof *readProof) countManager(class *ast.Node, module string, base bool) bool {
	var constructor *ast.Node
	for _, member := range class.Members() {
		if ast.IsConstructorDeclaration(member) {
			if constructor != nil {
				return false
			}
			constructor = member
			continue
		}
		if !ast.IsMethodDeclaration(member) {
			return false
		}
		name, known := coresyntaxast.StaticPropertyName(member.Name(), proof.context.Checker)
		if !known || name == "count" || name == "manager" || name == "queryRunner" {
			return false
		}
	}
	if constructor == nil || constructor.Body() == nil {
		return false
	}
	statements := tsx.Statements(constructor.Body())
	if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
		return false
	}
	call := statements[0].Expression()
	if !ast.IsCallExpression(call) || call.Expression().Kind != ast.KindSuperKeyword {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) < 2 || ast.IsSpreadElement(args[0]) {
		return false
	}
	parameters := tsx.Parameters(constructor)
	for _, parameter := range parameters {
		if !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil {
			return false
		}
		if parameter.Modifiers() != nil {
			switch parameter.Name().Text() {
			case "count", "manager", "queryRunner":
				return false
			}
		}
	}
	manager := args[1]
	if base {
		return len(args) == 2 && len(parameters) >= 2 && ast.IsIdentifier(manager) &&
			manager.Text() == parameters[1].Name().Text()
	}
	if !ast.IsPropertyAccessExpression(manager) || manager.Name().Text() != "manager" || ast.IsOptionalChain(manager) ||
		!ast.IsIdentifier(manager.Expression()) {
		return false
	}
	for _, parameter := range parameters {
		if parameter.Name().Text() != manager.Expression().Text() {
			continue
		}
		declared := tsx.DeclaredType(parameter)
		if declared == nil || !ast.IsTypeReferenceNode(declared) {
			return false
		}
		exported, ok := collections.ImportedName(declared.AsTypeReferenceNode().TypeName, proof.context.Checker, []string{module})
		return ok && exported == "DataSource"
	}
	return false
}

func (proof *readProof) isTypeormName(name *ast.Node) bool {
	if !ast.IsIdentifier(name) || (name.Text() != "Repository" && name.Text() != "TreeRepository") {
		return false
	}
	module := importedModule(ast.GetSourceFileOfNode(name), name.Text())
	return strings.Contains(module, "typeorm")
}

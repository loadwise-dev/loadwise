package queryloopsguard

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const deepReason = "The database work is reached through project functions deeper than the callee or the short wrapper it calls, which can be incidental bookkeeping or work that runs only on some paths. Review the listed operations before batching."

func payloadSuppliesNoRow(node *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return false
	}
	options := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) || (ast.IsPropertyAssignment(property) && (ast.IsIdentifier(property.Name()) || ast.IsStringLiteralLike(property.Name())) && property.Name().Text() == "__proto__") {
			return false
		}
	}
	data, unknown := coresyntaxast.EffectiveProperty(options, "data", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if unknown {
		return false
	}
	if data == nil {
		return true
	}
	if !ast.IsPropertyAssignment(data) {
		return false
	}
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(data.Initializer()))
	return value != nil && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

// A Payload lookup may choose between a draft read and a regular document read.
// Look for an awaited adapter call on each arm, outside nested callbacks and guards.
func adapterRead(fileSystem vfs.FS, branch *ast.Node, method string, typeChecker *checker.Checker) bool {
	statements := []*ast.Node{branch}
	if ast.IsBlock(branch) {
		statements = tsx.Statements(branch)
	}
	for _, statement := range statements {
		var value *ast.Node
		switch {
		case ast.IsVariableStatement(statement):
			declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
			if len(declarations) > 0 {
				value = tsx.Unreparse(declarations[0].Initializer())
			}
		case ast.IsExpressionStatement(statement):
			value = tsx.Unreparse(statement.Expression())
		default:
			return false
		}
		if value == nil {
			continue
		}
		result := value
		if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			result = tsx.Unreparse(value.AsBinaryExpression().Right)
		}
		if !ast.IsAwaitExpression(result) {
			continue
		}
		call := tsx.Unreparse(result.Expression())
		if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
			continue
		}
		access := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(access) || ast.IsOptionalChain(access) || access.Name().Text() != method {
			continue
		}
		// The resolved signature may be a standalone function type. The member names the adapter.
		if symbol := typeChecker.GetSymbolAtLocation(access.Name()); symbol != nil && len(symbol.Declarations) > 0 {
			if family, _ := ormormloop.OperationFamilyWithFileSystem(fileSystem, method, symbol.Declarations[0]); family == "payload" {
				return true
			}
		}
	}
	return false
}

func payloadAccessResult(fileSystem vfs.FS, expression *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(expression) {
		return false
	}
	value := sharedmisc.ConstInitializer(expression, typeChecker)
	if value == nil {
		return false
	}
	check := value
	if ast.IsConditionalExpression(value) && tsx.Unreparse(value.AsConditionalExpression().WhenFalse).Kind == ast.KindTrueKeyword {
		check = tsx.Unreparse(value.AsConditionalExpression().WhenTrue)
	}
	if !ast.IsAwaitExpression(check) || !ast.IsCallExpression(tsx.Unreparse(check.Expression())) {
		return false
	}
	target := ormormloop.ServiceSignatureDeclaration(tsx.Unreparse(check.Expression()), typeChecker)
	if !ormormloop.IsProjectFunction(target) {
		return false
	}
	declaration := target
	if ast.IsArrowFunction(target) {
		declaration = tsx.Parent(target)
	}
	file := ast.GetSourceFileOfNode(target)
	return (ast.IsVariableDeclaration(declaration) || ast.IsFunctionDeclaration(declaration)) &&
		declaration.Name() != nil && tsx.Text(file, declaration.Name()) == "executeAccess" &&
		ormormloop.SourceManifest(fileSystem, file)["name"] == "payload"
}

// A denied read returns no row. It cannot satisfy the lookup from a cache or a supplied document.
func deniedPayloadRead(fileSystem vfs.FS, exit *ast.Node, typeChecker *checker.Checker) bool {
	if value := sharedmisc.UnwrapExpression(tsx.Unreparse(exit.Expression())); value == nil || value.Kind != ast.KindNullKeyword {
		return false
	}
	arm := exit
	if ast.IsBlock(tsx.Parent(exit)) {
		arm = tsx.Parent(exit)
	}
	guard := tsx.Parent(arm)
	if !ast.IsIfStatement(guard) || guard.AsIfStatement().ThenStatement != arm || guard.AsIfStatement().ElseStatement != nil {
		return false
	}
	test := sharedmisc.UnwrapExpression(tsx.Unreparse(guard.Expression()))
	if !ast.IsBinaryExpression(test) {
		return false
	}
	binary := test.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken && tsx.Unreparse(binary.Right).Kind == ast.KindFalseKeyword && payloadAccessResult(fileSystem, tsx.Unreparse(binary.Left), typeChecker)
}

func payloadReadBranches(fileSystem vfs.FS, fn *ast.Node, typeChecker *checker.Checker) bool {
	body := tsx.Unreparse(fn.Body())
	if !ast.IsBlock(body) {
		return false
	}
	for _, statement := range tsx.Statements(body) {
		if !ast.IsIfStatement(statement) {
			continue
		}
		guard := statement.AsIfStatement()
		if guard.ElseStatement != nil && adapterRead(fileSystem, guard.ThenStatement, "queryDrafts", typeChecker) &&
			adapterRead(fileSystem, guard.ElseStatement, "findOne", typeChecker) &&
			!slices.ContainsFunc(ReturnStatements(fn), func(exit *ast.Node) bool {
				return exit.End() <= statement.Pos() && !deniedPayloadRead(fileSystem, exit, typeChecker)
			}) {
			return true
		}
	}
	return false
}

func wrapperSetup(statement *ast.Node) bool {
	if ast.IsVariableStatement(statement) {
		return true
	}
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	arm := statement.AsIfStatement().ThenStatement
	return ast.IsThrowStatement(arm) || (ast.IsBlock(arm) && len(tsx.Statements(arm)) == 1 && ast.IsThrowStatement(tsx.Statements(arm)[0]))
}

func serviceLoopGenerator(function *ast.Node) bool {
	switch function.Kind {
	case ast.KindFunctionDeclaration:
		return function.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return function.AsFunctionExpression().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return function.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

func onlyWrapperSetup(statements []*ast.Node) bool {
	for _, statement := range statements {
		if !wrapperSetup(statement) {
			return false
		}
	}
	return true
}

func forwardsPayloadLookup(fileSystem vfs.FS, entry *ast.Node, typeChecker *checker.Checker) bool {
	if serviceLoopGenerator(entry) {
		return false
	}
	current := entry
	// Follow only the direct public method -> local wrapper -> collection operation path.
	for depth := 0; depth < 2; depth++ {
		body := tsx.Unreparse(current.Body())
		if !ast.IsBlock(body) {
			return false
		}
		statements := tsx.Statements(body)
		if len(statements) == 0 || (depth == 0 && len(statements) != 1) {
			return false
		}
		if depth > 0 && !onlyWrapperSetup(statements[:len(statements)-1]) {
			return false
		}
		last := statements[len(statements)-1]
		if !ast.IsReturnStatement(last) {
			return false
		}
		call := tsx.Unreparse(last.Expression())
		if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) || call.QuestionDotToken() != nil {
			return false
		}
		target := ormormloop.ServiceSignatureDeclaration(call, typeChecker)
		if !ormormloop.IsProjectFunction(target) || serviceLoopGenerator(target) {
			return false
		}
		current = target
	}
	return payloadReadBranches(fileSystem, current, typeChecker)
}

// Only follow direct returns and a fallback on the untouched, omitted data binding. A
// transitive summary alone cannot exclude a guard that returns before the database call.
func reachesPayloadLookup(fileSystem vfs.FS, declaration *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth > 3 || serviceLoopGenerator(declaration) {
		return false
	}
	body := tsx.Unreparse(declaration.Body())
	result := body
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
			return false
		}
		result = tsx.Unreparse(statements[0].Expression())
	}
	result = sharedmisc.UnwrapExpression(result)
	if depth == 0 && result != nil && ast.IsBinaryExpression(result) && result.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken {
		symbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(result.AsBinaryExpression().Left))
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsBindingElement(symbol.ValueDeclaration) {
			return false
		}
		data := symbol.ValueDeclaration
		binding := data.AsBindingElement()
		name := binding.PropertyName
		if name == nil {
			name = data.Name()
		}
		parameters := tsx.Parameters(declaration)
		if data.Initializer() != nil || binding.DotDotDotToken != nil || name == nil || !ast.IsIdentifier(name) ||
			tsx.Text(ast.GetSourceFileOfNode(data), name) != "data" || !ast.IsObjectBindingPattern(tsx.Parent(data)) ||
			len(parameters) == 0 || tsx.Parent(tsx.Parent(data)) != parameters[0] {
			return false
		}
		result = sharedmisc.UnwrapExpression(tsx.Unreparse(result.AsBinaryExpression().Right))
	}
	if result != nil && ast.IsAwaitExpression(result) {
		result = sharedmisc.UnwrapExpression(tsx.Unreparse(result.Expression()))
	}
	if result == nil || !ast.IsCallExpression(result) || result.QuestionDotToken() != nil {
		return false
	}
	callee := tsx.Unreparse(result.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.QuestionDotToken() != nil {
		return false
	}
	target := ormormloop.ServiceSignatureDeclaration(result, typeChecker)
	if target == nil {
		return false
	}
	if ormormloop.IsProjectFunction(target) {
		return reachesPayloadLookup(fileSystem, target, typeChecker, depth+1)
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "findOne" {
		return false
	}
	_, ok := ormormloop.OperationFamilyWithFileSystem(fileSystem, "findOne", target)
	return ok
}

// serviceOperationPath is the looped call and the service method it reaches the database through.
type serviceOperationPath struct {
	node, declaration *ast.Node
	deep              bool
	count             int
}

func reviewServiceOperationPath(fileSystem vfs.FS, path serviceOperationPath, typeChecker *checker.Checker) (reason, payloadAdvice string) {
	node, declaration, count := path.node, path.declaration, path.count
	if !path.deep {
		return "", ""
	}
	payloadLookup := ormormloop.IsSourcePayloadFindByID(fileSystem, declaration)
	if payloadLookup && payloadSuppliesNoRow(node, typeChecker) {
		if count == 1 && reachesPayloadLookup(fileSystem, declaration, typeChecker, 0) || count != 1 && forwardsPayloadLookup(fileSystem, declaration, typeChecker) {
			return "", ""
		}
	}
	// Leave a versioned migration's explanation to the source review without losing its context.
	if !requestnode.IsPredefinedMigrationSource(fileSystem, ast.GetSourceFileOfNode(node).FileName()) {
		reason = deepReason
	}
	if payloadLookup {
		payloadAdvice = " Review which inputs reach the database before batching."
	}
	return reason, payloadAdvice
}

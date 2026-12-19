// Port of lib/performance/collections/json-clone.ts.
package collectionsjson

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/scanner"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const jsonCloneRuleID = "json-roundtrip-clone"                                                                                                                                                                                                                                                                                                                                   // RULE_ID of json-clone.ts
const jsonCloneMessage = "`JSON.parse(JSON.stringify(value))` serialises and re-parses the whole value on every call, which costs CPU and memory on a hot path. Use `structuredClone(value)` or copy only the fields you change. Note that the JSON round trip also turns Dates into strings and drops `undefined`, functions, Maps and Sets, so check what the code relies on." // MESSAGE of json-clone.ts

var (
	conversionComment       = jsre.MustCompile(`^[ \t]*(?:\/\/|\/\*+|\*)[ \t]*(?:JSON(?:\.parse)?[ \t]+(?:is[ \t]+)?(?:needed|required)|(?:serialize|normalize|convert)[ \t]+(?:the[ \t]+)?(?:BSON|ObjectId))\b`, "im")
	conversionClauseComment = jsre.MustCompile(`^[ \t]*(?:\/\/|\/\*|\*)[^\r\n]*[,;][ \t]+JSON\.parse[ \t]+(?:is[ \t]+)?(?:needed|required)[ \t]*(?:[.!]|$)`, "im")
	oneOffPath              = jsre.MustCompile(`(?:^|\/)(?:migrations?|startup|initialize)\/`, "i")
	mongoImportModule       = jsre.MustCompile(`^(?:bson|mongodb|mongoose)$`, "")
)

// argumentAt is `call.arguments[index]`, nil past the end (a Go helper: TypeScript indexes the array).
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < len(arguments) {
		return tsx.Unreparse(arguments[index])
	}
	return nil
}

// `JSON.parse(...)`, `JSON['parse'](...)` or `(JSON).parse(...)` on the global JSON.
func isGlobalJsonCall(node *ast.Node, methodName string, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	arguments := tsx.Arguments(node)
	if len(arguments) != 1 || ast.IsSpreadElement(tsx.Unreparse(arguments[0])) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(callee)
	return ok && name == methodName &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression())), "JSON", typeChecker)
}

func isSingleArgumentStringify(node *ast.Node, typeChecker *checker.Checker) bool {
	return isGlobalJsonCall(node, "stringify", typeChecker)
}

func hasOtherReference(argument *ast.Node, declaration *ast.Node, scope *ast.Node, typeChecker *checker.Checker) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node != argument && node != declaration.Name() && node.Text() == argument.Text() {
			parent := tsx.Parent(node)
			var symbol *ast.Symbol
			if parent != nil && ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
				symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
			} else {
				symbol = typeChecker.GetSymbolAtLocation(node)
			}
			if symbol != nil && slices.Contains(symbol.Declarations, declaration) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

func sharesRepeatedExecution(initializer *ast.Node, parse *ast.Node, typeChecker *checker.Checker) bool {
	parseOwner := collections.FindRepeatOwner(parse, typeChecker)
	if parseOwner != nil {
		stringifyOwner := collections.FindRepeatOwner(initializer, typeChecker)
		if stringifyOwner == nil {
			return false
		}
		for owner := parseOwner; owner != nil; owner = collections.FindRepeatOwner(owner, typeChecker) {
			if owner == stringifyOwner {
				return true
			}
		}
		return false
	}
	handler := requestsources.EnclosingRequestHandler(parse)
	if handler == nil || handler.Body() == nil {
		return false
	}
	executesStringify := false
	executesParse := false
	coresyntaxast.ForEachExecutedNode(handler.Body(), func(node *ast.Node) {
		if node == initializer {
			executesStringify = true
		}
		if node == parse {
			executesParse = true
		}
	})
	return executesStringify && executesParse
}

// `const text = JSON.stringify(value); JSON.parse(text)` with `text` read nowhere else, so the string
// exists only to be parsed back. Returns the stringify call, nil where TypeScript returns undefined.
func twoStepStringify(argument *ast.Node, parse *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(argument) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(argument)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	if !coresyntaxast.IsConstDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if !isSingleArgumentStringify(initializer, typeChecker) {
		return nil
	}
	if !sharesRepeatedExecution(tsx.Unreparse(declaration.Initializer()), parse, typeChecker) {
		return nil
	}
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsBlock(node) || ast.IsSourceFile(node) })
	if scope != nil && !hasOtherReference(argument, declaration, scope, typeChecker) {
		return initializer
	}
	return nil
}

// roundTripInput is the stringified value; nil where TypeScript returns undefined.
func roundTripInput(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !isGlobalJsonCall(node, "parse", typeChecker) {
		return nil
	}
	inner := sharedmisc.UnwrapExpression(argumentAt(node, 0))
	stringify := inner
	if !isSingleArgumentStringify(inner, typeChecker) {
		stringify = twoStepStringify(inner, node, typeChecker)
	}
	if stringify == nil {
		return nil
	}
	return argumentAt(stringify, 0)
}

func hasCallSignature(typ *checker.Type, typeChecker *checker.Checker) bool {
	if typ.IsUnion() {
		return slices.ContainsFunc(typ.Types(), func(member *checker.Type) bool { return hasCallSignature(member, typeChecker) })
	}
	return len(typeChecker.GetCallSignatures(typ)) > 0
}

func hasSerializer(typ *checker.Type, typeChecker *checker.Checker) bool {
	if typ.IsUnion() {
		return slices.ContainsFunc(typ.Types(), func(member *checker.Type) bool { return hasSerializer(member, typeChecker) })
	}
	serializer := typeChecker.GetPropertyOfType(typ, "toJSON")
	var declaration *ast.Node
	if serializer != nil {
		declaration = serializer.ValueDeclaration
		if declaration == nil && len(serializer.Declarations) > 0 {
			declaration = serializer.Declarations[0]
		}
	}
	return declaration != nil && hasCallSignature(typeChecker.GetTypeAtLocation(declaration), typeChecker)
}

func isProjectionGuard(condition *ast.Node, parameter string) bool {
	expression := sharedmisc.UnwrapExpression(condition)
	if ast.IsIdentifier(expression) {
		return expression.Text() == parameter
	}
	if ast.IsStringLiteralLike(expression) {
		return true
	}
	if ast.IsTypeOfExpression(expression) {
		return isProjectionGuard(tsx.Unreparse(expression.Expression()), parameter)
	}
	if !ast.IsBinaryExpression(expression) {
		return false
	}
	binary := expression.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	return (operator == ast.KindAmpersandAmpersandToken ||
		operator == ast.KindEqualsEqualsEqualsToken ||
		operator == ast.KindInKeyword) &&
		isProjectionGuard(tsx.Unreparse(binary.Left), parameter) &&
		isProjectionGuard(tsx.Unreparse(binary.Right), parameter)
}

// A local projection of an aggregation key preserves its wire value; a helper constructing a
// fresh object does not. Only recognize direct reads guarded by tests that cannot replace the key.
func mongoGroupInput(value *ast.Node, typ *checker.Type, typeChecker *checker.Checker) *ast.Node {
	candidate := sharedmisc.UnwrapExpression(value)
	if typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) == 0 || !ast.IsCallExpression(candidate) ||
		len(tsx.Arguments(candidate)) != 1 || !ast.IsIdentifier(tsx.Unreparse(candidate.Expression())) {
		return candidate
	}
	symbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(candidate.Expression()))
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!coresyntaxast.IsConstDeclaration(declaration) ||
		declaration.Initializer() == nil ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(candidate) {
		return candidate
	}
	helper := collections.SyncCallback(declaration.Initializer())
	if helper == nil {
		return candidate
	}
	parameters := tsx.Parameters(helper)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) || !ast.IsBlock(helper.Body()) {
		return candidate
	}
	parameterName := parameters[0].Name().Text()
	returnsProjection := func(statement *ast.Node) bool {
		if statement == nil || !ast.IsReturnStatement(statement) || statement.Expression() == nil {
			return false
		}
		result := sharedmisc.UnwrapExpression(tsx.Unreparse(statement.Expression()))
		receiver := result
		if ast.IsPropertyAccessExpression(result) {
			receiver = sharedmisc.UnwrapExpression(tsx.Unreparse(result.Expression()))
		}
		return ast.IsIdentifier(receiver) && receiver.Text() == parameterName
	}
	statements := tsx.Statements(helper.Body())
	if len(statements) == 0 || !returnsProjection(statements[len(statements)-1]) {
		return candidate
	}
	guarded := true
	for _, statement := range statements[:len(statements)-1] {
		if !ast.IsIfStatement(statement) {
			guarded = false
			break
		}
		ifStatement := statement.AsIfStatement()
		if ifStatement.ElseStatement != nil || !isProjectionGuard(tsx.Unreparse(ifStatement.Expression), parameterName) {
			guarded = false
			break
		}
		branch := ifStatement.ThenStatement
		var returns bool
		if ast.IsBlock(branch) {
			branchStatements := tsx.Statements(branch)
			returns = len(branchStatements) == 1 && returnsProjection(branchStatements[0])
		} else {
			returns = returnsProjection(branch)
		}
		if !returns {
			guarded = false
			break
		}
	}
	if guarded {
		return sharedmisc.UnwrapExpression(argumentAt(candidate, 0))
	}
	return candidate
}

func isMongoGroupSerialization(node *ast.Node, value *ast.Node, typ *checker.Type, typeChecker *checker.Checker) bool {
	groupID := mongoGroupInput(value, typ, typeChecker)
	if !ast.IsPropertyAccessExpression(groupID) || groupID.Name().Text() != "_id" {
		return false
	}
	inAggregationResult := tsx.FindAncestor(node, func(parent *ast.Node) bool {
		if !ast.IsCallExpression(parent) {
			return false
		}
		parentCallee := tsx.Unreparse(parent.Expression())
		if !ast.IsPropertyAccessExpression(parentCallee) || parentCallee.Name().Text() != "then" {
			return false
		}
		receiver := sharedmisc.UnwrapExpression(tsx.Unreparse(parentCallee.Expression()))
		if !ast.IsCallExpression(receiver) {
			return false
		}
		receiverCallee := tsx.Unreparse(receiver.Expression())
		return ast.IsPropertyAccessExpression(receiverCallee) && receiverCallee.Name().Text() == "aggregate"
	})
	if inAggregationResult == nil {
		return false
	}
	return slices.ContainsFunc(tsx.Statements(ast.GetSourceFileOfNode(node).AsNode()), func(statement *ast.Node) bool {
		if !ast.IsImportDeclaration(statement) {
			return false
		}
		moduleSpecifier := tsx.Unreparse(statement.AsImportDeclaration().ModuleSpecifier)
		return ast.IsStringLiteralLike(moduleSpecifier) && mongoImportModule.Test(moduleSpecifier.Text())
	})
}

func hasConversionComment(node *ast.Node) bool {
	// ts.findAncestor with 'quit': a function boundary ends the search without a statement.
	var statement *ast.Node
	for ancestor := node; ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if ast.IsFunctionLike(ancestor) {
			break
		}
		if ast.IsStatement(ancestor) {
			statement = ancestor
			break
		}
	}
	if statement == nil {
		return false
	}
	text := ast.GetSourceFileOfNode(node).Text()
	for commentRange := range scanner.GetLeadingCommentRanges(nil, text, statement.Pos()) {
		comment := text[commentRange.Pos():commentRange.End()]
		if conversionComment.Test(comment) || conversionClauseComment.Test(comment) {
			return true
		}
	}
	return false
}

func isOneOffPath(node *ast.Node, context *rule.Context) bool {
	file := sharedmisc.WorkspaceScopedPathOf(context, ast.GetSourceFileOfNode(node).FileName(), nil)
	return oneOffPath.Test(file)
}

func isModuleInitialization(node *ast.Node, typeChecker *checker.Checker) bool {
	anchor := node
	for repeated := collections.FindRepeatOwner(node, typeChecker); repeated != nil; repeated = collections.FindRepeatOwner(repeated, typeChecker) {
		anchor = repeated
	}
	return tsx.FindAncestor(anchor, ast.IsFunctionLike) == nil
}

// Check is check of json-clone.ts.
func Check(node *ast.Node, context *rule.Context) {
	input := roundTripInput(node, context.Checker)
	if input == nil {
		return
	}
	// Test fixtures round-trip small values on purpose, for example to simulate persistence.
	if requestnode.IsTestSource(context.FS(), ast.GetSourceFileOfNode(node).FileName()) {
		return
	}
	// A one-off clone at startup or in a script is cheap; only per-request or per-item clones add up.
	if requestsources.EnclosingRequestHandler(node) == nil &&
		(!collections.IsRepeated(node, context.Checker) || isOneOffPath(node, context) || isModuleInitialization(node, context.Checker)) {
		return
	}
	inputType := context.Checker.GetTypeAtLocation(input)
	if hasSerializer(inputType, context.Checker) ||
		hasConversionComment(node) ||
		isMongoGroupSerialization(node, input, inputType, context.Checker) {
		return
	}
	context.Report(node, jsonCloneRuleID, jsonCloneMessage, "", nil)
}

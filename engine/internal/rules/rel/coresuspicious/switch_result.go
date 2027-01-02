package coresuspicious

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Keep the producer, uninitialized local, switch and consumer adjacent. A guard
// between them could narrow the input or supply a fallback for the missing case.
func passesUnsetSwitchResult(context *rule.Context, statement, result *ast.Node, missing []*literalMemberValue) bool {
	body := tsx.Parent(statement)
	if !ast.IsBlock(body) || !ast.IsFunctionLike(tsx.Parent(body)) {
		return false
	}
	statements := tsx.Statements(body)
	index := slices.Index(statements, statement)
	if index < 2 || index+1 >= len(statements) {
		return false
	}
	source := singleSwitchLocal(statements[index-2])
	input := expressionOf(statement)
	if source == nil || !coresyntaxast.IsConstDeclaration(source) || !ast.IsIdentifier(input) ||
		readDeclaration(context, input) != source || singleSwitchLocal(statements[index-1]) != result ||
		result.Parent.Flags&ast.NodeFlagsLet == 0 {
		return false
	}
	return passesResultDirectly(context, statements[index+1], result) &&
		producesMissingLiteral(context, source.Initializer(), missing)
}

func singleSwitchLocal(statement *ast.Node) *ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declarations := declarationsOf(statement)
	if len(declarations) != 1 || declarationName(declarations[0]) == nil {
		return nil
	}
	return declarations[0]
}

func passesResultDirectly(context *rule.Context, statement, result *ast.Node) bool {
	var call *ast.Node
	if declaration := singleSwitchLocal(statement); declaration != nil {
		call = declaration.Initializer()
	} else if ast.IsReturnStatement(statement) || ast.IsExpressionStatement(statement) {
		call = expressionOf(statement)
	}
	if call != nil && ast.IsAwaitExpression(call) {
		call = expressionOf(call)
	}
	if call == nil || !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if ast.IsIdentifier(argument) && readDeclaration(context, argument) == result {
			return true
		}
		// Earlier arguments could write the result before this read.
		if !ast.IsStringLiteralLike(argument) && !ast.IsNumericLiteral(argument) {
			return false
		}
	}
	return false
}

// A union annotation alone can include unused values. Require the producer
// itself to return the omitted literal. Even a zero-argument call may use
// a default parameter that fixes the selector to a different case.
func producesMissingLiteral(context *rule.Context, call *ast.Node, missing []*literalMemberValue) bool {
	if call == nil || !ast.IsCallExpression(call) || ast.IsOptionalChain(call) ||
		len(tsx.Arguments(call)) != 0 || !ast.IsIdentifier(expressionOf(call)) {
		return false
	}
	name := expressionOf(call)
	producer := importedDeclaration(context, name)
	if producer == nil {
		producer = readDeclaration(context, name)
	}
	if producer == nil || !ast.IsFunctionDeclaration(producer) || producer.Body() == nil ||
		hasAsyncModifier(producer) || producer.BodyData().AsteriskToken != nil || !dynamicProducerInput(producer) {
		return false
	}
	returnsMissing := func(statement *ast.Node) bool {
		if !ast.IsReturnStatement(statement) {
			return false
		}
		value := expressionOf(statement)
		if value == nil || (!ast.IsStringLiteralLike(value) && !ast.IsNumericLiteral(value)) {
			return false
		}
		literal := literalMember(context.Checker.GetTypeAtLocation(value))
		return literal != nil && slices.ContainsFunc(missing, func(member *literalMemberValue) bool {
			return member.key == literal.key
		})
	}
	for _, step := range tsx.Statements(producer.Body()) {
		switch step.Kind {
		case ast.KindVariableStatement, ast.KindExpressionStatement:
			continue
		case ast.KindSwitchStatement:
			selector := expressionOf(step)
			if literalMember(context.Checker.GetTypeAtLocation(selector)) != nil {
				return false
			}
			for _, clause := range step.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
				statements := tsx.Statements(clause)
				if !ast.IsCaseClause(clause) || len(statements) == 0 {
					continue
				}
				match := expressionOf(clause)
				if (ast.IsStringLiteralLike(match) || ast.IsNumericLiteral(match)) && returnsMissing(statements[0]) {
					return true
				}
			}
			return false
		default:
			return returnsMissing(step)
		}
	}
	return false
}

// With no arguments, an optional input can still be selected at runtime
// when the producer obtains it from a factory before the switch.
func dynamicProducerInput(producer *ast.Node) bool {
	parameters := tsx.Parameters(producer)
	if len(parameters) == 0 {
		return true
	}
	steps := tsx.Statements(producer.Body())
	if len(parameters) != 1 || parameters[0].Initializer() != nil || parameters[0].AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameters[0].Name()) ||
		len(steps) < 2 || !ast.IsExpressionStatement(steps[0]) || !ast.IsSwitchStatement(steps[1]) {
		return false
	}
	assignment := expressionOf(steps[0])
	if !ast.IsBinaryExpression(assignment) {
		return false
	}
	write := assignment.AsBinaryExpression()
	if write.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsBinaryExpression(write.Right) {
		return false
	}
	fallback := write.Right.AsBinaryExpression()
	name := parameters[0].Name().Text()
	selector := expressionOf(steps[1])
	for ast.IsPropertyAccessExpression(selector) {
		selector = expressionOf(selector)
	}
	return ast.IsIdentifier(selector) && selector.Text() == name && ast.IsIdentifier(write.Left) && write.Left.Text() == name &&
		fallback.OperatorToken.Kind == ast.KindQuestionQuestionToken &&
		ast.IsIdentifier(fallback.Left) && fallback.Left.Text() == name && ast.IsCallExpression(fallback.Right)
}

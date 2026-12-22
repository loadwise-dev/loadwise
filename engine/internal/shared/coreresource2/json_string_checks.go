// Port of lib/reliability/json-string-checks.ts.
package coreresource2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// StringCheckMode is the `'predicate' | 'assertion'` mode of CheckedStringArgument.
type StringCheckMode string

const (
	StringCheckModePredicate StringCheckMode = "predicate"
	StringCheckModeAssertion StringCheckMode = "assertion"
)

// The shared checker exposes the resolved declaration but not inferred predicates.
// Accept a local, single-expression typeof check when there is no explicit predicate.
// Returns nil where the TS returns undefined.
func testedParameter(declaration *ast.Node) *ast.Node {
	if declaration.Kind != ast.KindFunctionDeclaration && declaration.Kind != ast.KindArrowFunction && declaration.Kind != ast.KindFunctionExpression {
		return nil
	}
	if declaration.Body() == nil || hasAsteriskToken(declaration) || ast.HasSyntacticModifier(declaration, ast.ModifierFlagsAsync) {
		return nil
	}
	body := declaration.Body()
	var value *ast.Node
	if body.Kind == ast.KindBlock {
		statements := statementsOf(body)
		if len(statements) == 1 && statements[0].Kind == ast.KindReturnStatement {
			value = statements[0].Expression()
		}
	} else {
		value = body
	}
	// Skip plain flags only. An earlier assignment or call could change the
	// parameter before the typeof check, invalidating it for the caller.
	var test *ast.Node
	if value != nil {
		test = ast.SkipOuterExpressions(value, ast.OEKAll)
	}
	for test != nil && test.Kind == ast.KindBinaryExpression && test.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		left := ast.SkipOuterExpressions(test.AsBinaryExpression().Left, ast.OEKAll)
		if left.Kind == ast.KindIdentifier {
			test = ast.SkipOuterExpressions(test.AsBinaryExpression().Right, ast.OEKAll)
		} else {
			test = left
		}
	}
	if test == nil || test.Kind != ast.KindBinaryExpression || test.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return nil
	}
	operand, kind := tsx.Unreparse(test.AsBinaryExpression().Right), tsx.Unreparse(test.AsBinaryExpression().Left)
	if left := tsx.Unreparse(test.AsBinaryExpression().Left); ast.IsTypeOfExpression(left) {
		operand, kind = left, tsx.Unreparse(test.AsBinaryExpression().Right)
	}
	if ast.IsTypeOfExpression(operand) && operand.Expression().Kind == ast.KindIdentifier &&
		kind.Kind == ast.KindStringLiteral && kind.Text() == "string" {
		return operand.Expression()
	}
	return nil
}

// hasAsteriskToken is declaration.asteriskToken of a function declaration or expression; an arrow function has none.
func hasAsteriskToken(declaration *ast.Node) bool {
	switch declaration.Kind {
	case ast.KindFunctionDeclaration:
		return declaration.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return declaration.AsFunctionExpression().AsteriskToken != nil
	}
	return false
}

// mode defaults to StringCheckModePredicate in the TS. Returns nil where the TS returns undefined.
func CheckedStringArgument(call *ast.Node, checker *checker.Checker, mode StringCheckMode) *ast.Node {
	signature := checker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsFunctionLike(declaration) {
		return nil
	}
	annotation := tsx.DeclaredType(declaration)
	var predicate *ast.Node
	if annotation != nil && ast.IsTypePredicateNode(annotation) {
		predicate = annotation
	}
	hasAssertsModifier := predicate != nil && predicate.AsTypePredicateNode().AssertsModifier != nil
	if hasAssertsModifier != (mode == StringCheckModeAssertion) {
		return nil
	}
	if predicate != nil {
		predicateType := predicate.Type()
		if predicateType == nil || predicateType.Kind != ast.KindStringKeyword {
			return nil
		}
	}
	var name *ast.Node
	if predicate != nil {
		name = predicate.AsTypePredicateNode().ParameterName
	} else {
		name = testedParameter(declaration)
	}
	if name == nil || name.Kind != ast.KindIdentifier {
		return nil
	}
	parameters := []*ast.Node{}
	for _, parameter := range tsx.Parameters(declaration) {
		if parameter.Name().Kind != ast.KindIdentifier || parameter.Name().Text() != "this" {
			parameters = append(parameters, parameter)
		}
	}
	index := slices.IndexFunc(parameters, func(parameter *ast.Node) bool {
		return parameter.AsParameterDeclaration().DotDotDotToken == nil && parameter.Name().Kind == ast.KindIdentifier && parameter.Name().Text() == name.Text()
	})
	arguments := astkit.Arguments(call)
	if index < 0 || slices.ContainsFunc(arguments[:min(index+1, len(arguments))], func(argument *ast.Node) bool { return argument.Kind == ast.KindSpreadElement }) {
		return nil
	}
	return elementAt(arguments, index)
}

// Restrict the proof to the immediately preceding unconditional statement.
// A later call or a write on just one branch could leave a different value.
func ReplacedThroughAlias(variable *ast.Node, access *ast.Node, checker *checker.Checker) bool {
	statement := variable.Parent.Parent
	if statement.Kind != ast.KindVariableStatement ||
		len(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		!isKind(statement.Parent, ast.KindBlock) {
		return false
	}
	statements := statementsOf(statement.Parent)
	previous := elementAt(statements, indexOf(statements, statement)-1)
	if previous == nil || previous.Kind != ast.KindExpressionStatement {
		return false
	}
	write := sharedmisc.UnwrapExpression(previous.Expression())
	if write.Kind != ast.KindBinaryExpression ||
		write.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		!ast.IsStringLiteralLike(sharedmisc.UnwrapExpression(write.AsBinaryExpression().Right)) {
		return false
	}
	destination, hasDestination := coresyntaxast.MemberAccess(tsx.Unreparse(write.AsBinaryExpression().Left))
	field, hasField := coresyntaxast.MemberAccess(sharedmisc.UnwrapExpression(access))
	if !hasDestination || !hasField || destination.Name != field.Name || destination.Receiver.Kind != ast.KindIdentifier {
		return false
	}
	initial := sharedmisc.ConstInitializer(destination.Receiver, checker)
	if initial == nil || initial.Kind != ast.KindIdentifier || field.Receiver.Kind != ast.KindIdentifier {
		return false
	}
	source := checker.GetSymbolAtLocation(initial)
	return source != nil && source == checker.GetSymbolAtLocation(field.Receiver)
}

// STRING_METHODS is only tested for membership.
var STRING_METHODS = map[string]bool{
	"includes":          true,
	"startsWith":        true,
	"endsWith":          true,
	"trim":              true,
	"trimStart":         true,
	"trimEnd":           true,
	"toLowerCase":       true,
	"toUpperCase":       true,
	"toLocaleLowerCase": true,
	"toLocaleUpperCase": true,
	"split":             true,
	"replace":           true,
	"replaceAll":        true,
	"match":             true,
	"matchAll":          true,
	"search":            true,
	"charAt":            true,
	"charCodeAt":        true,
	"codePointAt":       true,
	"substring":         true,
	"substr":            true,
	"normalize":         true,
	"repeat":            true,
	"padStart":          true,
	"padEnd":            true,
	"localeCompare":     true,
}

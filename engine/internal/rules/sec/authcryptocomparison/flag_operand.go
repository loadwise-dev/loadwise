package authcryptocomparison

import (
	"slices"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// isFlagOperand reports whether the operand is a yes/no flag that only carries a secret's name, such as the `secret`
// member marking a header as confidential: its type is boolean, or the file itself declares or writes it as one.
func isFlagOperand(node *ast.Node, file *ast.SourceFile, typeChecker *checker.Checker) bool {
	expression := ast.SkipOuterExpressions(node, ast.OEKAll)
	if hasBooleanType(expression, typeChecker) {
		return true
	}
	return ast.IsPropertyAccessExpression(expression) && declaresFlag(file.AsNode(), expression.Name().Text())
}

func hasBooleanType(node *ast.Node, typeChecker *checker.Checker) bool {
	nodeType := typeChecker.GetTypeAtLocation(node)
	alternatives := []*checker.Type{nodeType}
	if nodeType.IsUnion() && nodeType.Types() != nil {
		alternatives = nodeType.Types()
	}
	isBoolean := func(alternative *checker.Type) bool { return alternative.Flags()&checker.TypeFlagsBooleanLike != 0 }
	isAbsent := func(alternative *checker.Type) bool {
		return alternative.Flags()&(checker.TypeFlagsUndefined|checker.TypeFlagsNull) != 0
	}
	return slices.ContainsFunc(alternatives, isBoolean) &&
		!slices.ContainsFunc(alternatives, func(alternative *checker.Type) bool { return !isBoolean(alternative) && !isAbsent(alternative) })
}

// declaresFlag looks under node for `name: boolean` in a type, `name: z.boolean()` in a schema, or `name: true` in an
// object that holds other data.
func declaresFlag(node *ast.Node, name string) bool {
	found := false
	var visit func(*ast.Node) bool
	visit = func(current *ast.Node) bool {
		if isFieldSelection(current) {
			return false
		}
		switch {
		case ast.IsPropertySignatureDeclaration(current):
			declared := current.Type()
			found = hasName(current, name) && declared != nil && declared.Kind == ast.KindBooleanKeyword
		case ast.IsPropertyAssignment(current) && hasName(current, name):
			found = isBooleanSchema(current.Initializer()) || (isBooleanLiteral(current.Initializer()) && holdsData(current.Parent))
		}
		return found || current.ForEachChild(visit)
	}
	node.ForEachChild(visit)
	return found
}

// The names a query gives the object that lists which fields it reads or returns.
var selectionName = regexp.MustCompile(`(?i)(?:select|columns|include|omit|with|fields|projection|returning)$`)

// isFieldSelection reports a property, variable or call whose object names fields, such as `select: { token: true }`.
// Its `true` marks a field to read, whatever else the object holds.
func isFieldSelection(node *ast.Node) bool {
	switch {
	case ast.IsPropertyAssignment(node), ast.IsVariableDeclaration(node):
		name := node.Name()
		return name != nil && ast.IsIdentifier(name) && selectionName.MatchString(name.Text())
	case ast.IsCallExpression(node):
		callee := node.Expression()
		return ast.IsPropertyAccessExpression(callee) && selectionName.MatchString(callee.Name().Text())
	}
	return false
}

func hasName(member *ast.Node, name string) bool {
	written := member.Name()
	return written != nil && (ast.IsIdentifier(written) || ast.IsStringLiteral(written)) && written.Text() == name
}

func isBooleanLiteral(node *ast.Node) bool {
	return node.Kind == ast.KindTrueKeyword || node.Kind == ast.KindFalseKeyword
}

// holdsData tells an object with values from a field selection such as `{ id: true, password: true }`.
func holdsData(object *ast.Node) bool {
	for _, member := range object.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsShorthandPropertyAssignment(member) {
			return true
		}
		if ast.IsPropertyAssignment(member) {
			value := member.Initializer()
			if !isBooleanLiteral(value) && !ast.IsObjectLiteralExpression(value) {
				return true
			}
		}
	}
	return false
}

// isBooleanSchema follows `z.boolean().optional()` and `z.coerce.boolean()` back to the `boolean()` call.
func isBooleanSchema(value *ast.Node) bool {
	for ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(value.Expression()) {
		callee := value.Expression()
		receiver := callee.Expression()
		if callee.Name().Text() == "boolean" {
			if ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "coerce" {
				receiver = receiver.Expression()
			}
			return ast.IsIdentifier(receiver) && receiver.Text() == "z"
		}
		value = receiver
	}
	return false
}

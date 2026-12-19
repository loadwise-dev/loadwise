// Port of lib/performance/orm/unbounded-list-guards.ts.
// What a handler or service method does to keep a list query bounded: a guard on the length of the
// id list, or a paging parameter it is assumed to apply.

package orm

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// LengthSide says which lists a length comparison is true for: the ones above the cap or the ones within it. The empty
// value is the TypeScript undefined.
type LengthSide string

const (
	lengthSideAbove  LengthSide = "above"
	lengthSideWithin LengthSide = "within"
)

var pagingWords = map[string]bool{
	"page":       true,
	"pages":      true,
	"paging":     true,
	"paginate":   true,
	"paginated":  true,
	"pagination": true,
	"limit":      true,
	"take":       true,
	"cursor":     true,
	"offset":     true,
	"skip":       true,
}

// Words that name paging only as the whole parameter name: `first` and `size`, not `firstName`.
var wholeNamePaging = map[string]bool{"first": true, "size": true}

var wordBoundary = jsre.MustCompile(`(?<=[a-z\d])(?=[A-Z])|[^a-zA-Z\d]+`, "")

func isLengthOf(expression *ast.Node, names []string) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil || !ast.IsPropertyAccessExpression(value) || value.Name().Text() != "length" {
		return false
	}
	list := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
	name := ""
	found := false
	if ast.IsIdentifier(list) {
		name, found = list.Text(), true
	} else if ast.IsPropertyAccessExpression(list) {
		name, found = list.Name().Text(), true
	}
	return found && slices.Contains(names, name)
}

// The number a cap is: a literal, or a const holding one, here or imported from another module. The second result is
// false where TypeScript returns undefined.
func numericValue(expression *ast.Node, typeChecker *checker.Checker) (float64, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return 0, false
	}
	if ast.IsNumericLiteral(value) {
		return jskit.ToNumber(value.Text())
	}
	if !ast.IsIdentifier(value) {
		return 0, false
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol != nil && coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) == 0 {
		return 0, false
	}
	declaration := symbol.Declarations[0]
	if declaration == nil || !ast.IsVariableDeclaration(declaration) ||
		!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return 0, false
	}
	initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if initializer != nil && ast.IsNumericLiteral(initializer) {
		return jskit.ToNumber(initializer.Text())
	}
	return 0, false
}

// `ids.length > 100` and `100 <= ids.length` are true above the cap; `ids.length <= 100` within it.
func lengthSide(comparison *ast.Node, names []string, typeChecker *checker.Checker) LengthSide {
	binary := comparison.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	greater := operator == ast.KindGreaterThanToken || operator == ast.KindGreaterThanEqualsToken
	less := operator == ast.KindLessThanToken || operator == ast.KindLessThanEqualsToken
	if !greater && !less {
		return ""
	}
	left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
	lengthOnLeft := isLengthOf(left, names)
	if !lengthOnLeft && !isLengthOf(right, names) {
		return ""
	}
	within := greater != lengthOnLeft
	capSide := left
	if lengthOnLeft {
		capSide = right
	}
	if capValue, hasCap := numericValue(capSide, typeChecker); hasCap {
		// The bounded side of > 1 (or <= 1) admits one id. For >= 1 (or < 1) it admits only an empty list.
		inclusive := operator == ast.KindGreaterThanEqualsToken || operator == ast.KindLessThanEqualsToken
		includesCap := within == inclusive
		if includesCap {
			if capValue < 1 {
				return ""
			}
		} else if capValue <= 1 {
			return ""
		}
	}
	if within {
		return lengthSideWithin
	}
	return lengthSideAbove
}

// A true AND needs both operands, so either can prove a cap. A true OR needs only one,
// so both must prove it. When the true branch exits, the query sees the reverse conditions.
func guaranteesCap(condition *ast.Node, side LengthSide, names []string, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(condition)
	if value == nil || !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
		operands := []*ast.Node{tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)}
		provesCap := func(operand *ast.Node) bool { return guaranteesCap(operand, side, names, typeChecker) }
		bothRequired := side == lengthSideWithin
		if operator == ast.KindAmpersandAmpersandToken {
			bothRequired = side == lengthSideAbove
		}
		if bothRequired {
			return slices.IndexFunc(operands, func(operand *ast.Node) bool { return !provesCap(operand) }) == -1
		}
		return slices.ContainsFunc(operands, provesCap)
	}
	return lengthSide(value, names, typeChecker) == side
}

func exitsEarly(statement *ast.Node) bool {
	last := statement
	if statement != nil && ast.IsBlock(statement) {
		last = nil
		if statements := tsx.Statements(statement); len(statements) > 0 {
			last = statements[len(statements)-1]
		}
	}
	return last != nil && (ast.IsReturnStatement(last) || ast.IsThrowStatement(last))
}

func contains(outer *ast.Node, inner *ast.Node) bool {
	return outer.Pos() <= inner.Pos() && inner.End() <= outer.End()
}

// startOf is node.getStart() without a source file argument.
func startOf(node *ast.Node) int {
	return tsx.Start(ast.GetSourceFileOfNode(node), node)
}

// `if (ids.length > 100) throw ...` before the use, `if (ids.length <= 100) { ...use... }`, or
// `if (ids.length <= 100) {...} else return ...` before the use.
func guardsUse(statement *ast.Node, names []string, use *ast.Node, typeChecker *checker.Checker) bool {
	ifStatement := statement.AsIfStatement()
	parent := tsx.Parent(statement)
	precedes := statement.End() <= startOf(use) && parent != nil && ast.IsBlock(parent) && contains(parent, use)
	if precedes && exitsEarly(ifStatement.ThenStatement) && ifStatement.ElseStatement == nil {
		return guaranteesCap(ifStatement.Expression, lengthSideAbove, names, typeChecker)
	}
	if contains(ifStatement.ThenStatement, use) || (precedes && exitsEarly(ifStatement.ElseStatement)) {
		return guaranteesCap(ifStatement.Expression, lengthSideWithin, names, typeChecker)
	}
	return false
}

// A query matched against an id list returns at most as many rows as the list holds, so it only
// matters when a request can make that list arbitrarily long. The cap is an `if` on the length of
// the list (the field or the local it was read into) that keeps a long list from reaching `use`.
func hasLengthCheck(names []string, scope model.FunctionWithBody, use *ast.Node, typeChecker *checker.Checker) bool {
	useStart := startOf(use)
	guarded := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if guarded || node.Pos() >= useStart || ast.IsFunctionLike(node) {
			return
		}
		if ast.IsIfStatement(node) && guardsUse(node, names, use, typeChecker) {
			guarded = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	if body := scope.Body(); body != nil {
		visit(body)
	}
	return guarded
}

func bindingNames(name *ast.Node) []string {
	if ast.IsIdentifier(name) {
		return []string{name.Text()}
	}
	var names []string
	for _, element := range name.Elements() {
		// An array binding hole is a nameless binding element here; the TypeScript has an OmittedExpression.
		if ast.IsOmittedExpression(element) || element.Name() == nil {
			continue
		}
		if propertyName := element.AsBindingElement().PropertyName; propertyName != nil && ast.IsIdentifier(propertyName) {
			names = append(names, propertyName.Text())
		}
		names = append(names, bindingNames(element.Name())...)
	}
	return names
}

func namesPaging(name string) bool {
	if wholeNamePaging[jskit.ToLowerCase(name)] {
		return true
	}
	for _, word := range wordBoundary.Split(name) {
		if pagingWords[jskit.ToLowerCase(word)] {
			return true
		}
	}
	return false
}

// A method that takes paging parameters is assumed to apply them, even conditionally. Only the
// parameter's own name counts, word by word: `page`, `pageSize` and `{ cursor }`, not `homepage`,
// `firstName` or a `PageOptions` type.
func acceptsPaging(method *ast.Node) bool {
	for _, parameter := range tsx.Parameters(method) {
		if slices.ContainsFunc(bindingNames(parameter.Name()), namesPaging) {
			return true
		}
	}
	return false
}

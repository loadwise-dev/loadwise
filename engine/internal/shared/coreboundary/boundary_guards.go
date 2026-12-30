package coreboundary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Calls that show the same receiver was checked for the value before it was looked up.
var presenceMethods = map[string]bool{"some": true, "includes": true}
var assertionFunctions = map[string]bool{"assert": true, "invariant": true}

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// expressionOf is the `expression` slot of a node as TypeScript holds it, without the casts typescript-go synthesizes
// from JSDoc.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// textOf is node.getText(sourceFile) for the file that holds the node.
func textOf(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// firstDeclaration is `symbol?.declarations?.[0]`.
func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// IdentifierNamed ports identifierNamed. The TS pattern is a string (exact text) or a RegExp: pass the string in
// name with pattern nil, or the regular expression in pattern.
func IdentifierNamed(node *ast.Node, name string, pattern *jsre.Regexp) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	if pattern == nil {
		return node.Text() == name
	}
	return pattern.Test(node.Text())
}

// What a guard has to look at: the subject's own text, and for a lookup call such as `map.get(key)` also the
// receiver and keys, because `map.has(key)` or `list.some(...)` guards it without ever repeating the call.
type guardSubject struct {
	checker *checker.Checker
	text    string
	lookup  *guardLookup
	// For `req.body.user`: `'user' in req.body` guards it without ever repeating the read.
	member *guardMember
}

type guardLookup struct {
	receiver string
	keys     string
}

type guardMember struct {
	receiver string
	name     string
}

func guardsMemberOf(access *ast.Node, sourceFile *ast.SourceFile) *guardMember {
	receiver := Normalized(tsx.Text(sourceFile, expressionOf(access)))
	if ast.IsPropertyAccessExpression(access) {
		return &guardMember{receiver: receiver, name: access.Name().Text()}
	}
	key := access.AsElementAccessExpression().ArgumentExpression
	if ast.IsStringLiteralLike(key) {
		return &guardMember{receiver: receiver, name: key.Text()}
	}
	return nil
}

func guardSubjectOf(subject *ast.Node, sourceFile *ast.SourceFile) guardSubject {
	text := Normalized(tsx.Text(sourceFile, subject))
	call := coresyntaxast.WithoutParentheses(subject)
	if coreresource.IsAccess(call) {
		return guardSubject{text: text, member: guardsMemberOf(call, sourceFile)}
	}
	if !ast.IsCallExpression(call) {
		return guardSubject{text: text}
	}
	member, known := coresyntaxast.MemberAccess(coresyntaxast.WithoutParentheses(expressionOf(call)))
	if !known {
		return guardSubject{text: text}
	}
	return guardSubject{
		text: text,
		lookup: &guardLookup{
			receiver: Normalized(tsx.Text(sourceFile, member.Receiver)),
			keys:     normalizedArguments(call, sourceFile),
		},
	}
}

func normalizedArguments(call *ast.Node, sourceFile *ast.SourceFile) string {
	joined := ""
	for index, argument := range tsx.Arguments(call) {
		if index > 0 {
			joined += ","
		}
		joined += tsx.Text(sourceFile, argument)
	}
	return Normalized(joined)
}

func isLookupGuardCall(call *ast.Node, lookup *guardLookup, sourceFile *ast.SourceFile) bool {
	member, known := coresyntaxast.MemberAccess(coresyntaxast.WithoutParentheses(expressionOf(call)))
	if !known {
		return false
	}
	if Normalized(tsx.Text(sourceFile, member.Receiver)) != lookup.receiver {
		return false
	}
	if presenceMethods[member.Name] {
		return true
	}
	return member.Name == "has" && normalizedArguments(call, sourceFile) == lookup.keys
}

// `_.has(req.body, 'user')` or `Object.hasOwn(req.body, 'user')` tests the key as `'user' in req.body` does.
func isKeyTestCall(node *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	member := subject.member
	if member == nil || !ast.IsCallExpression(node) || len(tsx.Arguments(node)) != 2 {
		return false
	}
	arguments := tsx.Arguments(node)
	receiver, key := arguments[0], arguments[1]
	return ast.IsStringLiteralLike(key) &&
		key.Text() == member.name &&
		Normalized(tsx.Text(sourceFile, receiver)) == member.receiver &&
		isKeyTestCallee(expressionOf(node), subject.checker)
}

func isMembershipTest(node *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	member := subject.member
	if member == nil {
		return false
	}
	if isKeyTestCall(node, subject, sourceFile) {
		return true
	}
	if !ast.IsBinaryExpression(node) {
		return false
	}
	binary := node.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindInKeyword &&
		ast.IsStringLiteralLike(binary.Left) &&
		binary.Left.Text() == member.name &&
		Normalized(tsx.Text(sourceFile, binary.Right)) == member.receiver
}

func matchesSubject(node *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	if isMembershipTest(node, subject, sourceFile) {
		return true
	}
	if !(ast.IsIdentifier(node) || coreresource.IsAccess(node) || ast.IsCallExpression(node)) {
		return false
	}
	if Normalized(tsx.Text(sourceFile, node)) == subject.text {
		return true
	}
	return ast.IsCallExpression(node) && subject.lookup != nil && isLookupGuardCall(node, subject.lookup, sourceFile)
}

const nullish = checker.TypeFlagsNull | checker.TypeFlagsUndefined

func excludedNullish(expression *ast.Node, truthy bool, subject guardSubject, sourceFile *ast.SourceFile) checker.TypeFlags {
	value := coresyntaxast.WithoutParentheses(expression)
	if matchesSubject(value, subject, sourceFile) {
		if truthy {
			return nullish
		}
		return 0
	}
	if truthy && coreresource.IsAccess(value) && accessQuestionDot(value) != nil {
		return excludedNullish(expressionOf(value), true, subject, sourceFile)
	}
	if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return excludedNullish(value.AsPrefixUnaryExpression().Operand, !truthy, subject, sourceFile)
	}
	if ast.IsCallExpression(value) {
		return isArrayExclusions(value, truthy, subject, sourceFile)
	}
	if !ast.IsBinaryExpression(value) {
		return 0
	}
	binary := value.AsBinaryExpression()
	kind := binary.OperatorToken.Kind
	if kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken {
		left := excludedNullish(binary.Left, truthy, subject, sourceFile)
		right := excludedNullish(binary.Right, truthy, subject, sourceFile)
		// With a truthy AND or a falsy OR, both tests hold. Otherwise only exclusions shared by both paths hold.
		if truthy == (kind == ast.KindAmpersandAmpersandToken) {
			return left | right
		}
		return left & right
	}
	return typeofExclusions(value, truthy, subject, sourceFile) | comparisonExclusions(value, truthy, subject, sourceFile)
}

// accessQuestionDot is `access.questionDotToken` of a property or element access; nil when absent.
func accessQuestionDot(access *ast.Node) *ast.Node {
	if access.Kind == ast.KindPropertyAccessExpression {
		return access.AsPropertyAccessExpression().QuestionDotToken
	}
	return access.AsElementAccessExpression().QuestionDotToken
}

// `typeof value === 'string'` rules out null and undefined; `'object'` still lets null through.
func typeofExclusions(value *ast.Node, truthy bool, subject guardSubject, sourceFile *ast.SourceFile) checker.TypeFlags {
	binary := value.AsBinaryExpression()
	kind := binary.OperatorToken.Kind
	isEquality := kind == ast.KindEqualsEqualsToken || kind == ast.KindEqualsEqualsEqualsToken
	isInequality := kind == ast.KindExclamationEqualsToken || kind == ast.KindExclamationEqualsEqualsToken
	if !isEquality && !isInequality {
		return 0
	}
	left := coresyntaxast.WithoutParentheses(binary.Left)
	right := coresyntaxast.WithoutParentheses(binary.Right)
	operand, literal := right, left
	if ast.IsTypeOfExpression(left) {
		operand, literal = left, right
	}
	if !ast.IsTypeOfExpression(operand) || !ast.IsStringLiteralLike(literal) {
		return 0
	}
	if !matchesSubject(coresyntaxast.WithoutParentheses(expressionOf(operand)), subject, sourceFile) {
		return 0
	}
	assertsType := isEquality == truthy
	if literal.Text() == "undefined" {
		if assertsType {
			return 0
		}
		return checker.TypeFlagsUndefined
	}
	if !assertsType {
		return 0
	}
	if literal.Text() == "object" {
		return checker.TypeFlagsUndefined
	}
	return nullish
}

// `Array.isArray(value)` is true only for an array, never for null or undefined.
func isArrayExclusions(call *ast.Node, truthy bool, subject guardSubject, sourceFile *ast.SourceFile) checker.TypeFlags {
	callee := expressionOf(call)
	isArrayCall := ast.IsPropertyAccessExpression(callee) &&
		coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "Array", subject.checker) &&
		callee.Name().Text() == "isArray"
	arguments := tsx.Arguments(call)
	if !truthy || !isArrayCall || len(arguments) == 0 {
		return 0
	}
	if matchesSubject(coresyntaxast.WithoutParentheses(arguments[0]), subject, sourceFile) {
		return nullish
	}
	return 0
}

// A missing receiver makes row?.status undefined, so equality with a literal
// proves the receiver exists. A variable of type string can still be undefined.
func optionalMemberEquals(member, expected *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	if !coreresource.IsAccess(member) || accessQuestionDot(member) == nil ||
		Normalized(tsx.Text(sourceFile, coresyntaxast.WithoutParentheses(expressionOf(member)))) != subject.text {
		return false
	}
	if ast.IsPropertyAccessExpression(expected) && expected.QuestionDotToken() == nil && ast.IsIdentifier(expressionOf(expected)) &&
		subject.checker != nil &&
		subject.checker.GetTypeAtLocation(expected).Flags()&checker.TypeFlagsLiteral != 0 {
		declaration := firstDeclaration(subject.checker.GetSymbolAtLocation(expected.Name()))
		if declaration != nil && ast.IsPropertyAssignment(declaration) {
			expected = skipOuterExpressions(declaration.Initializer())
		}
	}
	return ast.IsStringLiteralLike(expected) || expected.Kind == ast.KindNumericLiteral ||
		expected.Kind == ast.KindTrueKeyword || expected.Kind == ast.KindFalseKeyword || expected.Kind == ast.KindBigIntLiteral
}

func comparisonExclusions(value *ast.Node, truthy bool, subject guardSubject, sourceFile *ast.SourceFile) checker.TypeFlags {
	binary := value.AsBinaryExpression()
	kind := binary.OperatorToken.Kind
	left := coresyntaxast.WithoutParentheses(binary.Left)
	right := coresyntaxast.WithoutParentheses(binary.Right)
	if (truthy && kind == ast.KindEqualsEqualsEqualsToken || !truthy && kind == ast.KindExclamationEqualsEqualsToken) &&
		(optionalMemberEquals(left, right, subject, sourceFile) || optionalMemberEquals(right, left, subject, sourceFile)) {
		return nullish
	}
	looseKind, strictKind := ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken
	if truthy {
		looseKind, strictKind = ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken
	}
	loose := kind == looseKind
	if !loose && kind != strictKind {
		return 0
	}
	var compared *ast.Node
	if matchesSubject(left, subject, sourceFile) {
		compared = right
	} else if matchesSubject(right, subject, sourceFile) {
		compared = left
	}
	if compared == nil {
		return 0
	}
	if compared.Kind == ast.KindNullKeyword {
		if loose {
			return nullish
		}
		return checker.TypeFlagsNull
	}
	if coresyntaxast.IsUnshadowedGlobal(compared, "undefined", subject.checker) {
		if loose {
			return nullish
		}
		return checker.TypeFlagsUndefined
	}
	return 0
}

func provesPresence(expression *ast.Node, truthy bool, subject guardSubject, sourceFile *ast.SourceFile) bool {
	return excludedNullish(expression, truthy, subject, sourceFile) == nullish
}

// ExitsEarly ports exitsEarly.
func ExitsEarly(statement *ast.Node) bool {
	if ast.IsBlock(statement) {
		for _, inner := range tsx.Statements(statement) {
			if ExitsEarly(inner) {
				return true
			}
		}
		return false
	}
	if ast.IsTryStatement(statement) {
		try := statement.AsTryStatement()
		if try.FinallyBlock != nil && ExitsEarly(try.FinallyBlock) {
			return true
		}
		return ExitsEarly(try.TryBlock) && (try.CatchClause == nil || ExitsEarly(try.CatchClause.AsCatchClause().Block))
	}
	if ast.IsIfStatement(statement) {
		branch := statement.AsIfStatement()
		return branch.ElseStatement != nil && ExitsEarly(branch.ThenStatement) && ExitsEarly(branch.ElseStatement)
	}
	return ast.IsReturnStatement(statement) ||
		ast.IsThrowStatement(statement) ||
		ast.IsBreakStatement(statement) ||
		ast.IsContinueStatement(statement)
}

// `assert(x)`, `invariant(x)` and `assert.ok(x)` throw when the check fails; nil when undefined.
func assertionCall(statement *ast.Node) *ast.Node {
	if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(expressionOf(statement)) {
		return nil
	}
	call := expressionOf(statement)
	callee := expressionOf(call)
	if ast.IsIdentifier(callee) && assertionFunctions[callee.Text()] {
		return call
	}
	isAssertOk := ast.IsPropertyAccessExpression(callee) && IdentifierNamed(expressionOf(callee), "assert", nil) && callee.Name().Text() == "ok"
	if isAssertOk {
		return call
	}
	return nil
}

// Writes the subject itself (`user = {}`), or for a lookup stores under its key (`map.set(key, value)`).
func setsSubject(node *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		return binary.OperatorToken.Kind == ast.KindEqualsToken && matchesSubject(binary.Left, subject, sourceFile)
	}
	if !ast.IsCallExpression(node) || subject.lookup == nil || !ast.IsPropertyAccessExpression(expressionOf(node)) {
		return false
	}
	callee := expressionOf(node)
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return false
	}
	key := arguments[0]
	return callee.Name().Text() == "set" &&
		Normalized(tsx.Text(sourceFile, expressionOf(callee))) == subject.lookup.receiver &&
		Normalized(tsx.Text(sourceFile, key)) == subject.lookup.keys
}

func establishes(root *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	if ast.IsParenthesizedExpression(root) {
		return establishes(expressionOf(root), subject, sourceFile)
	}
	if ast.IsBlock(root) {
		for _, statement := range tsx.Statements(root) {
			if establishes(statement, subject, sourceFile) {
				return true
			}
		}
		return false
	}
	if ast.IsIfStatement(root) {
		branch := root.AsIfStatement()
		return branch.ElseStatement != nil &&
			(ExitsEarly(branch.ThenStatement) || establishes(branch.ThenStatement, subject, sourceFile)) &&
			(ExitsEarly(branch.ElseStatement) || establishes(branch.ElseStatement, subject, sourceFile))
	}
	if ast.IsExpressionStatement(root) {
		return setsSubject(expressionOf(root), subject, sourceFile)
	}
	return setsSubject(root, subject, sourceFile)
}

// An early exit, or the get-or-create idiom `if (!map.has(key)) map.set(key, value)`.
func ifGuards(statement *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	branch := statement.AsIfStatement()
	condition := tsx.Unreparse(branch.Expression)
	return (provesPresence(condition, false, subject, sourceFile) &&
		(ExitsEarly(branch.ThenStatement) || establishes(branch.ThenStatement, subject, sourceFile))) ||
		(branch.ElseStatement != nil &&
			provesPresence(condition, true, subject, sourceFile) &&
			(ExitsEarly(branch.ElseStatement) || establishes(branch.ElseStatement, subject, sourceFile)))
}

// `cache.get(key) || cache.set(key, value)` and `req.body.user ??= {}` leave the subject present.
func fallbackEstablishes(expression *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	value := coresyntaxast.WithoutParentheses(expression)
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	kind := binary.OperatorToken.Kind
	if kind == ast.KindQuestionQuestionEqualsToken || kind == ast.KindBarBarEqualsToken {
		return matchesSubject(coresyntaxast.WithoutParentheses(binary.Left), subject, sourceFile)
	}
	isFallback := kind == ast.KindBarBarToken || kind == ast.KindQuestionQuestionToken
	return isFallback &&
		matchesSubject(coresyntaxast.WithoutParentheses(binary.Left), subject, sourceFile) &&
		establishes(binary.Right, subject, sourceFile)
}

func guardsLater(statement *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	if ast.IsIfStatement(statement) {
		return ifGuards(statement, subject, sourceFile)
	}
	if ast.IsExpressionStatement(statement) && fallbackEstablishes(expressionOf(statement), subject, sourceFile) {
		return true
	}
	assertion := assertionCall(statement)
	if assertion == nil {
		return false
	}
	arguments := tsx.Arguments(assertion)
	return len(arguments) > 0 && provesPresence(arguments[0], true, subject, sourceFile)
}

func precedingStatementGuards(parent *ast.Node, child *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	if !ast.IsBlock(parent) && !ast.IsSourceFile(parent) && !ast.IsCaseClause(parent) && !ast.IsDefaultClause(parent) {
		return false
	}
	statements := tsx.Statements(parent)
	index := -1
	for position, statement := range statements {
		if statement == child {
			index = position
			break
		}
	}
	for _, statement := range statements[:max(index, 0)] {
		if guardsLater(statement, subject, sourceFile) {
			return true
		}
	}
	return false
}

// Whether `child`, one step below `parent`, only runs when the surrounding condition has looked at
// the subject.
func conditionGuards(parent *ast.Node, child *ast.Node, subject guardSubject, sourceFile *ast.SourceFile) bool {
	if ast.IsIfStatement(parent) {
		branch := parent.AsIfStatement()
		if child != tsx.Unreparse(branch.Expression) {
			return provesPresence(tsx.Unreparse(branch.Expression), child == branch.ThenStatement, subject, sourceFile)
		}
	}
	if ast.IsConditionalExpression(parent) {
		conditional := parent.AsConditionalExpression()
		if child != tsx.Unreparse(conditional.Condition) {
			return provesPresence(tsx.Unreparse(conditional.Condition), child == tsx.Unreparse(conditional.WhenTrue), subject, sourceFile)
		}
	}
	if ast.IsWhileStatement(parent) && child == parent.AsWhileStatement().Statement {
		return provesPresence(expressionOf(parent), true, subject, sourceFile)
	}
	if !ast.IsBinaryExpression(parent) || child != tsx.Unreparse(parent.AsBinaryExpression().Right) {
		return false
	}
	binary := parent.AsBinaryExpression()
	kind := binary.OperatorToken.Kind
	if kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken {
		return provesPresence(binary.Left, kind == ast.KindAmpersandAmpersandToken, subject, sourceFile)
	}
	return false
}

func isCaughtBy(parent *ast.Node, child *ast.Node) bool {
	return ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == child && parent.AsTryStatement().CatchClause != nil
}

// An enclosing try/catch (inside the same function), an enclosing condition that checks the subject, or an
// earlier `if (!subject) return` keeps absent data from reaching the read. For a const alias such as
// `const user = res.data.me`, a guard on `res.data.me` around the declaration covers the alias too.
// aliasDepth is the TS default parameter (0 for a first call).
func IsGuarded(read *ast.Node, subject *ast.Node, sourceFile *ast.SourceFile, typeChecker *checker.Checker, aliasDepth int) bool {
	subjectOfGuard := guardSubjectOf(subject, sourceFile)
	subjectOfGuard.checker = typeChecker
	insideSameFunction := true
	child, parent := read, tsx.Parent(read)
	for parent != nil {
		if insideSameFunction && isCaughtBy(parent, child) {
			return true
		}
		if conditionGuards(parent, child, subjectOfGuard, sourceFile) {
			return true
		}
		if precedingStatementGuards(parent, child, subjectOfGuard, sourceFile) {
			return true
		}
		if ast.IsFunctionLike(parent) {
			insideSameFunction = false
		}
		child, parent = parent, tsx.Parent(parent)
	}
	alias := coresyntaxast.WithoutParentheses(subject)
	if aliasDepth >= coreresource.MAX_ALIAS_DEPTH || !ast.IsIdentifier(alias) {
		return false
	}
	initializer := coreresource.ConstInitializer(alias, typeChecker)
	return initializer != nil && IsGuarded(initializer, initializer, sourceFile, typeChecker, aliasDepth+1)
}

package taintpath

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Guards that leave a value no room for injected text before it is used: an anchored closed regex,
// a literal allowlist, equality with a literal, `typeof value === 'number'`,
// `Number.isInteger(value)`, or a `switch` case over literals. Every guard is recognised from
// project syntax, so it applies the same with or without types.

func isScalarTypeofResult(text string) bool {
	return text == "number" || text == "boolean" || text == "bigint"
}

func isNumberCheckName(name string) bool {
	return name == "isInteger" || name == "isSafeInteger" || name == "isFinite"
}

type conditionTest func(condition *ast.Node) bool

// guard is what a guard needs to recognise the protected value; `filename` is set when the value is used as
// a file name, and `sinkKind` names the sink whose syntax the value must not carry.
type guard struct {
	name      string
	checker   *checker.Checker
	isSubject model.SubjectTest
	filename  bool
	sinkKind  model.SinkKind
}

func isLiteral(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword {
		return true
	}
	if ast.IsPrefixUnaryExpression(value) {
		prefix := value.AsPrefixUnaryExpression()
		return prefix.Operator == ast.KindMinusToken && ast.IsNumericLiteral(prefix.Operand)
	}
	return false
}

// equality is `'equal' | 'unequal' | undefined`; "" is undefined.
type equality string

const (
	equal   equality = "equal"
	unequal equality = "unequal"
)

func equalityKind(operator ast.Kind) equality {
	if operator == ast.KindEqualsEqualsEqualsToken {
		return equal
	}
	if operator == ast.KindExclamationEqualsEqualsToken {
		return unequal
	}
	return ""
}

// createSubject: the guarded value is `root[.path]`, or `String(root[.path])`, and nothing else.
func createSubject(symbol *ast.Symbol, path []string, typeChecker *checker.Checker) model.SubjectTest {
	return func(node *ast.Node) bool {
		operand := seccore.StringConversionOperand(node, typeChecker)
		if operand == nil {
			operand = node
		}
		value := sharedmisc.UnwrapExpression(operand)
		access := seccore.StaticAccessPath(value)
		if access == nil || len(access.Path) != len(path) {
			return false
		}
		if typeChecker.GetSymbolAtLocation(access.Root) != symbol {
			return false
		}
		for index, segment := range access.Path {
			if segment != path[index] {
				return false
			}
		}
		return true
	}
}

// pinningComparison: `value === 'asc'` or `typeof value === 'number'` (either operand order): 'equal' or 'unequal'
// when the comparison pins the value to a scalar, otherwise undefined.
func pinningComparison(condition *ast.Node, isSubject model.SubjectTest) equality {
	if !ast.IsBinaryExpression(condition) {
		return ""
	}
	binary := condition.AsBinaryExpression()
	kind := equalityKind(binary.OperatorToken.Kind)
	if kind == "" {
		return ""
	}
	for _, pair := range [2][2]*ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}} {
		operand, other := pair[0], pair[1]
		if isSubject(operand) && isLiteral(other) {
			return kind
		}
		typeOf := sharedmisc.UnwrapExpression(operand)
		result := sharedmisc.UnwrapExpression(other)
		if ast.IsTypeOfExpression(typeOf) && isSubject(typeOf.Expression()) && ast.IsStringLiteralLike(result) && isScalarTypeofResult(result.Text()) {
			return kind
		}
	}
	return ""
}

// IsBuiltinReference: a name no project code declares: it is the runtime built-in, or has no declaration without types.
// A local `const Number = ...` or `parseInt` function can return anything, so it earns no credit.
func IsBuiltinReference(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.Declarations == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

func isNumberCheck(condition *ast.Node, isSubject model.SubjectTest, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(condition) {
		return false
	}
	arguments := callArguments(condition)
	if len(arguments) != 1 || !isSubject(arguments[0]) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(condition.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	return ast.IsIdentifier(receiver) &&
		receiver.Text() == "Number" &&
		isNumberCheckName(callee.Name().Text()) &&
		IsBuiltinReference(receiver, typeChecker)
}

// checksSubject: `ALLOWED.includes(value)`: the call checks the guarded binding itself, not another one that
// shares its name.
func checksSubject(condition *ast.Node, isSubject model.SubjectTest) bool {
	call := ast.SkipOuterExpressions(condition, ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return false
	}
	arguments := callArguments(call)
	return len(arguments) == 1 && isSubject(arguments[0])
}

// confirms: when `condition` is true, the value is safe.
func confirms(node *ast.Node, guard *guard) bool {
	condition := sharedmisc.UnwrapExpression(node)
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator == ast.KindAmpersandAmpersandToken {
			return confirms(binary.Left, guard) || confirms(binary.Right, guard)
		}
		if operator == ast.KindBarBarToken {
			return confirms(binary.Left, guard) && confirms(binary.Right, guard)
		}
		return pinningComparison(condition, guard.isSubject) == equal
	}
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return rejects(condition.AsPrefixUnaryExpression().Operand, guard)
	}
	if guard.filename {
		// A pattern that is not a filename shape can still close the value for the sink: a class with no
		// path separator (see sink-alphabets), so only a confirmed filename returns early.
		if validation := taint.FilenameValidation(condition, guard.isSubject, guard.checker); validation != nil && *validation {
			return true
		}
	}
	return isNumberCheck(condition, guard.isSubject, guard.checker) ||
		(checksSubject(condition, guard.isSubject) && sinkValidation(condition, guard.name, guard.sinkKind, guard.checker))
}

// rejects: when `condition` is false, the value is safe.
func rejects(node *ast.Node, guard *guard) bool {
	condition := sharedmisc.UnwrapExpression(node)
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator == ast.KindBarBarToken {
			return rejects(binary.Left, guard) || rejects(binary.Right, guard)
		}
		if operator == ast.KindAmpersandAmpersandToken {
			return rejects(binary.Left, guard) && rejects(binary.Right, guard)
		}
		return pinningComparison(condition, guard.isSubject) == unequal
	}
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return confirms(condition.AsPrefixUnaryExpression().Operand, guard)
	}
	return false
}

func exits(statement *ast.Node) bool {
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) || ast.IsBreakStatement(statement) || ast.IsContinueStatement(statement) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	statements := statement.Statements()
	return len(statements) > 0 && exits(statements[len(statements)-1])
}

func precedingGuard(statements []*ast.Node, child *ast.Node, rejected conditionTest) bool {
	// statements.slice(0, statements.findIndex(...)): an index of -1 drops the last statement.
	end := slices.Index(statements, child)
	if end < 0 {
		end = max(len(statements)-1, 0)
	}
	return slices.ContainsFunc(statements[:end], func(statement *ast.Node) bool { return guardsWhatFollows(statement, rejected) })
}

// guardsWhatFollows: an `if` that exits on a rejected value, or a `try` that holds one and is only left past it, since
// its `catch` exits too.
func guardsWhatFollows(statement *ast.Node, rejected conditionTest) bool {
	if ast.IsTryStatement(statement) {
		try := statement.AsTryStatement()
		return (try.CatchClause == nil || exits(try.CatchClause.AsCatchClause().Block)) &&
			slices.ContainsFunc(try.TryBlock.Statements(), func(inner *ast.Node) bool { return guardsWhatFollows(inner, rejected) })
	}
	if !ast.IsIfStatement(statement) {
		return false
	}
	ifStatement := statement.AsIfStatement()
	return ifStatement.ElseStatement == nil && exits(ifStatement.ThenStatement) && rejected(ifStatement.Expression)
}

// literalCase: `case 'a': case 'b': use(value)` in `switch (value)`: every clause that can reach this one is a
// literal case.
func literalCase(clause *ast.Node, guard *guard) bool {
	switchStatement := clause.Parent.Parent
	if !guard.isSubject(switchStatement.AsSwitchStatement().Expression) {
		return false
	}
	clauses := clause.Parent.AsCaseBlock().Clauses.Nodes
	for index := slices.Index(clauses, clause); index >= 0; index-- {
		current := clauses[index]
		if !ast.IsCaseClause(current) || !isLiteral(current.Expression()) {
			return false
		}
		if index == 0 {
			return true
		}
		previousStatements := clauses[index-1].Statements()
		if len(previousStatements) > 0 && exits(previousStatements[len(previousStatements)-1]) {
			return true
		}
	}
	return true
}

func guardedBy(child *ast.Node, parent *ast.Node, accepted conditionTest, rejected conditionTest) bool {
	if ast.IsIfStatement(parent) {
		ifStatement := parent.AsIfStatement()
		if ifStatement.ThenStatement == child {
			return accepted(ifStatement.Expression)
		}
		if ifStatement.ElseStatement == child {
			return rejected(ifStatement.Expression)
		}
	}
	if ast.IsConditionalExpression(parent) {
		conditional := parent.AsConditionalExpression()
		if conditional.WhenTrue == child {
			return accepted(conditional.Condition)
		}
		if conditional.WhenFalse == child {
			return rejected(conditional.Condition)
		}
	}
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == child {
		binary := parent.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
			return accepted(binary.Left)
		}
		if binary.OperatorToken.Kind == ast.KindBarBarToken {
			return rejected(binary.Left)
		}
	}
	return ast.IsBlock(parent) && precedingGuard(parent.Statements(), child, rejected)
}

// IsPathRewrittenBetween is isPathRewrittenBetween.
func IsPathRewrittenBetween(subject *ast.Node, guard *ast.Node, use *ast.Node, typeChecker *checker.Checker) bool {
	access := seccore.StaticAccessPath(subject)
	var symbol *ast.Symbol
	if access != nil {
		symbol = typeChecker.GetSymbolAtLocation(access.Root)
	}
	if access == nil || symbol == nil || guard.End() >= use.Pos() {
		return false
	}
	scope := tsx.FindAncestor(use, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	if scope == nil {
		return false
	}
	return isPathRewritten(scope, symbol, access.Path, typeChecker, pathRewriteOptions{Range: &pathRange{Start: guard.End(), End: use.Pos()}})
}

type guardedPathKey struct {
	symbol   *ast.Symbol
	callback *ast.Node
	depth    int
	path     string
}

var guardedPaths = rule.NewKey[map[guardedPathKey]bool]("taintpath.guardedPaths")

// Cache only whole-scope answers. Ranged queries depend on the individual use's position.
func guardedPathUnchanged(symbol *ast.Symbol, path []string, kind string, callback *ast.Node, typeChecker *checker.Checker) bool {
	scope := tsx.FindAncestor(symbol.ValueDeclaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	if scope == nil {
		return false
	}
	cache := guardedPaths.InChecker(typeChecker, func() map[guardedPathKey]bool { return make(map[guardedPathKey]bool) })
	key := guardedPathKey{symbol: symbol, callback: callback, depth: len(path)}
	if len(path) == 1 {
		key.path = path[0]
	} else if len(path) > 1 {
		// A segment may itself contain dots, so joining with a separator would lose boundaries.
		key.path = jskit.JSONStringify(path)
	}
	if unchanged, known := cache[key]; known {
		return unchanged
	}
	// The empty path already checks reassignment of the binding itself.
	unchanged := (len(path) == 0 || kind == "fixed" || !IsReassigned(scope, symbol, typeChecker, false, nil)) &&
		!isPathRewritten(scope, symbol, path, typeChecker, pathRewriteOptions{Callback: callback})
	cache[key] = unchanged
	return unchanged
}

// IsGuardedUse is isGuardedUse: the use of `subject` runs only after a guard pinned its value, and the value is not
// rewritten in the function. sinkKind "" is the TS `undefined`.
func IsGuardedUse(subject *ast.Node, use *ast.Node, typeChecker *checker.Checker, filename bool, sinkKind model.SinkKind) bool {
	access := seccore.StaticAccessPath(subject)
	if access == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(access.Root)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	kind := ""
	if declaration != nil {
		kind = taint.StableDeclarationKind(declaration)
	}
	if symbol == nil || declaration == nil || kind == "" {
		return false
	}
	fn := tsx.FindAncestor(use, ast.IsFunctionLike)
	if fn == nil || fn.Body() == nil {
		return false
	}
	boundary := taint.GuardBoundary(declaration, fn)
	guardName := access.Root.Text()
	if len(access.Path) > 0 {
		guardName += "." + strings.Join(access.Path, ".")
	}
	current := &guard{
		name:      guardName,
		checker:   typeChecker,
		isSubject: createSubject(symbol, access.Path, typeChecker),
		filename:  filename,
		sinkKind:  sinkKind,
	}
	// The guard is looked for first: the rewrite checks walk the whole function, and most uses have
	// no guard.
	holds := func(guardScope *ast.Node) bool {
		// A sibling closure may mutate a captured object between the guard and the use.
		return guardedPathUnchanged(symbol, access.Path, kind, guardScope, typeChecker)
	}
	for child, parent := use, use.Parent; parent != nil && child != boundary; child, parent = parent, parent.Parent {
		if (ast.IsCaseClause(parent) && literalCase(parent, current)) ||
			guardedBy(
				child,
				parent,
				func(node *ast.Node) bool { return confirms(node, current) },
				func(node *ast.Node) bool { return rejects(node, current) },
			) {
			return holds(tsx.FindAncestor(parent, ast.IsFunctionLike))
		}
	}
	if filename && slices.IndexFunc(taint.ExcludedFilenameParts, func(part string) bool {
		return !IsGuardedByCondition(use, func(condition *ast.Node, truth bool) bool {
			return taint.ExcludesFilenamePart(condition, truth, part, current.isSubject)
		})
	}) < 0 {
		return holds(nil)
	}
	return false
}

func impliesEvidence(node *ast.Node, truth bool, evidence model.EvidenceTest) bool {
	condition := sharedmisc.UnwrapExpression(node)
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return impliesEvidence(condition.AsPrefixUnaryExpression().Operand, !truth, evidence)
	}
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
			left := impliesEvidence(binary.Left, truth, evidence)
			right := impliesEvidence(binary.Right, truth, evidence)
			if truth == (operator == ast.KindAmpersandAmpersandToken) {
				return left || right
			}
			return left && right
		}
	}
	return evidence(condition, truth)
}

// IsGuardedByCondition is isGuardedByCondition: only credit conditions whose truth follows from reaching the use in
// this function invocation.
func IsGuardedByCondition(use *ast.Node, evidence model.EvidenceTest) bool {
	accepted := func(node *ast.Node) bool { return impliesEvidence(node, true, evidence) }
	rejected := func(node *ast.Node) bool { return impliesEvidence(node, false, evidence) }
	for child, parent := use, use.Parent; parent != nil && !ast.IsFunctionLike(child); child, parent = parent, parent.Parent {
		if guardedBy(child, parent, accepted, rejected) {
			return true
		}
	}
	return false
}

// DeclaredValidatorResult is the TS type of the same name: the result a project-declared validator returns for a safe
// argument at `argumentIndex`: true, false, or 'returns' when it throws on an unsafe one. nil when `call` is not such
// a validator.
type DeclaredValidatorResult func(call *ast.Node, argumentIndex int) *model.ValidatorResult

// checkedCall is the `{ call, argumentIndexes }` callOnSubject returns.
type checkedCall struct {
	call            *ast.Node
	argumentIndexes []int
}

// callOnSubject: `isAllowed(value)` or `await isAllowed(value)`: the call and every run-time position the guarded value takes in it.
func callOnSubject(node *ast.Node, isSubject model.SubjectTest) *checkedCall {
	call := sharedmisc.UnwrapExpression(node)
	if ast.IsAwaitExpression(call) {
		call = sharedmisc.UnwrapExpression(call.Expression())
	}
	if !ast.IsCallExpression(call) {
		return nil
	}
	argumentIndexes := subjectPositions(call, isSubject)
	if len(argumentIndexes) == 0 {
		return nil
	}
	return &checkedCall{call: call, argumentIndexes: argumentIndexes}
}

// subjectPositions: a spread of an array literal moves the arguments after it by its length; a spread of any other
// value hides which position every later argument takes, so none of them counts.
func subjectPositions(call *ast.Node, isSubject model.SubjectTest) []int {
	var positions []int
	position := 0
	for _, argument := range callArguments(call) {
		if ast.IsSpreadElement(argument) {
			spread := sharedmisc.UnwrapExpression(argument.Expression())
			if !ast.IsArrayLiteralExpression(spread) || slices.ContainsFunc(spread.Elements(), ast.IsSpreadElement) {
				return positions
			}
			position += len(spread.Elements())
			continue
		}
		if isSubject(argument) {
			positions = append(positions, position)
		}
		position++
	}
	return positions
}

// sameValidatorResult is `===` on `boolean | 'returns'`.
func sameValidatorResult(left model.ValidatorResult, right model.ValidatorResult) bool {
	if left.Returns || right.Returns {
		return left.Returns == right.Returns
	}
	return left.Boolean == right.Boolean
}

func validatorResultAt(checked *checkedCall, validatorResult DeclaredValidatorResult, expected model.ValidatorResult) bool {
	return slices.ContainsFunc(checked.argumentIndexes, func(argumentIndex int) bool {
		result := validatorResult(checked.call, argumentIndex)
		return result != nil && sameValidatorResult(*result, expected)
	})
}

// assertingValidatorCall: `assertAllowed(value); use(value)`: an earlier statement of a block around the use, which
// runs before it and leaves the function by throwing when the value is rejected.
func assertingValidatorCall(use *ast.Node, isSubject model.SubjectTest, validatorResult DeclaredValidatorResult) *ast.Node {
	for child, parent := use, use.Parent; parent != nil && !ast.IsFunctionLike(child); child, parent = parent, parent.Parent {
		if !ast.IsBlock(parent) && !ast.IsSourceFile(parent) {
			continue
		}
		for _, statement := range parent.Statements() {
			if statement == child {
				break
			}
			if !ast.IsExpressionStatement(statement) {
				continue
			}
			checked := callOnSubject(statement.Expression(), isSubject)
			if checked != nil && validatorResultAt(checked, validatorResult, model.ValidatorResult{Returns: true}) {
				return checked.call
			}
		}
	}
	return nil
}

// conditionValidatorCall: a condition can hold several validator calls, and only some of them decide whether the use
// runs, so each candidate is confirmed on its own before it is named as the guard.
func conditionValidatorCall(use *ast.Node, isSubject model.SubjectTest, validatorResult DeclaredValidatorResult) *ast.Node {
	candidates := jskit.NewSet[*ast.Node]()
	accepts := func(only *ast.Node) model.EvidenceTest {
		return func(condition *ast.Node, truth bool) bool {
			checked := callOnSubject(condition, isSubject)
			if checked == nil || (only != nil && checked.call != only) {
				return false
			}
			if !validatorResultAt(checked, validatorResult, model.ValidatorResult{Boolean: truth}) {
				return false
			}
			candidates.Add(checked.call)
			return true
		}
	}
	if !IsGuardedByCondition(use, accepts(nil)) {
		return nil
	}
	for _, candidate := range candidates.Values() {
		if IsGuardedByCondition(use, accepts(candidate)) {
			return candidate
		}
	}
	return nil
}

// isPendingResult: a promise that is not awaited is always truthy and rejects only after the code has moved on, so
// a validator that returns one, even only sometimes, has checked nothing by the time the value is used.
func isPendingResult(call *ast.Node, typeChecker *checker.Checker) bool {
	if !coresyntaxast.MayBeThenableType(typeChecker.GetTypeAtLocation(call), typeChecker) {
		return false
	}
	outer := tsx.Parent(call)
	for ast.IsParenthesizedExpression(outer) {
		outer = tsx.Parent(outer)
	}
	return !ast.IsAwaitExpression(outer)
}

// DeclaredValidatorGuard is declaredValidatorGuard: the call to a project-declared validator that the use of
// `subject` runs behind: a condition that must hold (`if (!isAllowed(value)) return`), or an earlier asserting
// statement. As with the built-in guards, the value must not be rewritten in the function. nil when undefined.
func DeclaredValidatorGuard(subject *ast.Node, use *ast.Node, typeChecker *checker.Checker, validatorResult DeclaredValidatorResult) *ast.Node {
	access := seccore.StaticAccessPath(subject)
	if access == nil {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(access.Root)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	kind := ""
	if declaration != nil {
		kind = taint.StableDeclarationKind(declaration)
	}
	if symbol == nil || declaration == nil || kind == "" {
		return nil
	}
	isSubject := createSubject(symbol, access.Path, typeChecker)
	settledResult := func(call *ast.Node, argumentIndex int) *model.ValidatorResult {
		if isPendingResult(call, typeChecker) {
			return nil
		}
		return validatorResult(call, argumentIndex)
	}
	guardCall := assertingValidatorCall(use, isSubject, settledResult)
	if guardCall == nil {
		guardCall = conditionValidatorCall(use, isSubject, settledResult)
	}
	if guardCall == nil {
		return nil
	}
	if guardedPathUnchanged(symbol, access.Path, kind, tsx.FindAncestor(guardCall, ast.IsFunctionLike), typeChecker) {
		return guardCall
	}
	return nil
}

func samePureExpression(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	a := ast.SkipOuterExpressions(left, ast.OEKAll)
	b := ast.SkipOuterExpressions(right, ast.OEKAll)
	if a.Kind != b.Kind {
		return false
	}
	if ast.IsIdentifier(a) && ast.IsIdentifier(b) {
		return a.Text() == b.Text() && typeChecker.GetSymbolAtLocation(a) == typeChecker.GetSymbolAtLocation(b)
	}
	if ast.IsStringLiteralLike(a) && ast.IsStringLiteralLike(b) {
		return a.Text() == b.Text()
	}
	if ast.IsNumericLiteral(a) && ast.IsNumericLiteral(b) {
		return a.Text() == b.Text()
	}
	if ast.IsPrefixUnaryExpression(a) && ast.IsPrefixUnaryExpression(b) {
		return a.AsPrefixUnaryExpression().Operator == b.AsPrefixUnaryExpression().Operator &&
			samePureExpression(a.AsPrefixUnaryExpression().Operand, b.AsPrefixUnaryExpression().Operand, typeChecker)
	}
	if ast.IsPropertyAccessExpression(a) && ast.IsPropertyAccessExpression(b) {
		return a.Name().Text() == b.Name().Text() && samePureExpression(a.Expression(), b.Expression(), typeChecker)
	}
	if ast.IsElementAccessExpression(a) && ast.IsElementAccessExpression(b) {
		return samePureExpression(a.Expression(), b.Expression(), typeChecker) &&
			samePureExpression(a.AsElementAccessExpression().ArgumentExpression, b.AsElementAccessExpression().ArgumentExpression, typeChecker)
	}
	if ast.IsCallExpression(a) && ast.IsCallExpression(b) {
		leftArguments, rightArguments := callArguments(a), callArguments(b)
		if a.AsCallExpression().QuestionDotToken != nil ||
			b.AsCallExpression().QuestionDotToken != nil ||
			len(leftArguments) != len(rightArguments) ||
			!samePureExpression(a.Expression(), b.Expression(), typeChecker) {
			return false
		}
		for index, argument := range leftArguments {
			if !samePureExpression(argument, rightArguments[index], typeChecker) {
				return false
			}
		}
		return true
	}
	return a.Kind == ast.KindThisKeyword || a.Kind == ast.KindTrueKeyword || a.Kind == ast.KindFalseKeyword || a.Kind == ast.KindNullKeyword
}

// ConditionalAllowlistBranches is conditionalAllowlistBranches: `ALLOWED.includes(expr) ? expr : fallback` (or
// `!ALLOWED.includes(expr) ? fallback : expr`): the allowlisted branch can only hold one of the literal strings.
// sinkKind "" is the TS `undefined`.
func ConditionalAllowlistBranches(expression *ast.Node, typeChecker *checker.Checker, sinkKind model.SinkKind) []*ast.Node {
	conditional := expression.AsConditionalExpression()
	allBranches := []*ast.Node{conditional.WhenTrue, conditional.WhenFalse}
	condition := sharedmisc.UnwrapExpression(conditional.Condition)
	negated := false
	if ast.IsPrefixUnaryExpression(condition) && condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		negated = true
		condition = sharedmisc.UnwrapExpression(condition.AsPrefixUnaryExpression().Operand)
	}
	if !ast.IsCallExpression(condition) || len(callArguments(condition)) != 1 {
		return allBranches
	}
	callee := sharedmisc.UnwrapExpression(condition.Expression())
	if !ast.IsPropertyAccessExpression(callee) || (callee.Name().Text() != "includes" && callee.Name().Text() != "has") {
		return allBranches
	}
	values := seccore.LiteralListValues(callee.Expression(), typeChecker)
	if values == nil {
		return allBranches
	}
	if sinkKind == model.SinkKindPath && slices.ContainsFunc(values, func(item string) bool {
		return item == "" || item == "." || strings.ContainsAny(item, "/\\\x00") || strings.Contains(item, "..")
	}) {
		return allBranches
	}
	guardedBranch := conditional.WhenTrue
	if negated {
		guardedBranch = conditional.WhenFalse
	}
	if !samePureExpression(callArguments(condition)[0], guardedBranch, typeChecker) {
		return allBranches
	}
	if negated {
		return []*ast.Node{conditional.WhenTrue}
	}
	return []*ast.Node{conditional.WhenFalse}
}

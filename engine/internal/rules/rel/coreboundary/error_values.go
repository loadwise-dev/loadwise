package coreboundary

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	resourceRules "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	boundary "github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/loggerconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Rules about what a catch block or a throw does with an error: a replacement error that drops the original, a thrown
// value that is not an Error, and a log line that keeps the message but loses the stack.
type caughtErrorBinding struct {
	name string
	// Undefined without a checker, when references are matched by name.
	symbol *ast.Symbol
}

// Only the built-in error classes: a domain or HTTP error (AppError, NotFoundException) usually translates a failure on
// purpose, while a plain Error thrown from a catch block is just a worse copy of the original.
var builtInError = jsre.MustCompile(`^(?:Error|TypeError|RangeError|SyntaxError|ReferenceError|EvalError|URIError|AggregateError)$`, "")

// A failure level: a warning that drops the stack is usually a deliberate downgrade of an expected failure.
func failureLogMethods(name string) bool {
	return name == "error" || name == "fatal"
}

// Fixtures, end-to-end helpers, test utilities and one-off migrations throw and log loosely on purpose.
var looseFolder = jsre.MustCompile(`(?:^|\/)(?:__fixtures__|__mocks__|fixtures?|e2e|migrations?|tests?|__tests__|testing|test[-_][\w-]*|[\w-]*[-_]tests?)\/`, "i")
var globalObjectName = jsre.MustCompile(`^(?:globalThis|global|window|self)$`, "")
var loggerName = jsre.MustCompile(`^(?:console|_?logger|_?log)$`, "i")

// Statements of the catch block itself, not of callbacks declared inside it.
func ownNodes(block *ast.Node, visit func(*ast.Node)) {
	relmisc.WalkNodes(block, func(node *ast.Node) bool {
		if node != block && !coreresource.InsideNestedFunction(node, block) {
			visit(node)
		}
		return false
	}, nil)
}

func caughtError(clause *ast.Node, typeChecker *checker.Checker) *caughtErrorBinding {
	declaration := clause.AsCatchClause().VariableDeclaration
	if declaration == nil || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	binding := declaration.Name()
	caught := &caughtErrorBinding{name: binding.Text()}
	if typeChecker != nil {
		caught.symbol = typeChecker.GetSymbolAtLocation(binding)
	}
	return caught
}

func isGlobalErrorConstructor(identifier *ast.Node, typeChecker *checker.Checker) bool {
	if coresyntaxast.IsGlobalNamed(identifier, identifier.Text(), typeChecker) {
		return true
	}
	// A merged global interface adds types without introducing a different constructor.
	if typeChecker == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return false
	}
	fromDeclarationFile := func(declaration *ast.Node) bool {
		return ast.GetSourceFileOfNode(declaration).IsDeclarationFile
	}
	found := false
	for _, declaration := range symbol.Declarations {
		if fromDeclarationFile(declaration) {
			found = true
		} else if !ast.IsInterfaceDeclaration(declaration) {
			return false
		}
	}
	return found
}

// With a checker the binding decides, so a parameter, variable or nested catch that reuses the name is another value.
func readsCaughtError(node *ast.Node, caught *caughtErrorBinding, clause *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) || node.Text() != caught.name {
		return false
	}
	if typeChecker != nil && caught.symbol != nil {
		return sharedmisc.SymbolOf(node, typeChecker) == caught.symbol
	}
	parent := tsx.Parent(node)
	isPropertyName := ast.IsPropertyAccessExpression(parent) && parent.Name() == node
	return !isPropertyName && !isShadowedByNestedCatch(node, caught.name, clause)
}

func mentions(clause *ast.Node, caught *caughtErrorBinding, typeChecker *checker.Checker) bool {
	found := false
	relmisc.WalkNodes(clause.AsCatchClause().Block, func(node *ast.Node) bool {
		if readsCaughtError(node, caught, clause, typeChecker) {
			found = true
		}
		return false
	}, nil)
	return found
}

// The built-in error class thrown constructs. Throwing Error('x') constructs the same error as throwing new Error('x').
func builtInErrorConstructed(thrown *ast.Node, typeChecker *checker.Checker) string {
	expression := sharedmisc.UnwrapExpression(thrown)
	if !ast.IsNewExpression(expression) && !ast.IsCallExpression(expression) {
		return ""
	}
	return builtInErrorName(sharedmisc.UnwrapExpression(expression.Expression()), typeChecker)
}

func builtInErrorName(callee *ast.Node, typeChecker *checker.Checker) string {
	if ast.IsIdentifier(callee) {
		if builtInError.Test(callee.Text()) && isGlobalErrorConstructor(callee, typeChecker) {
			return callee.Text()
		}
		return ""
	}
	// Only globalThis.Error is certainly the built-in; domain.Error is a domain constructor.
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return ""
	}
	name, known := coresyntaxast.StaticMemberName(callee)
	owner := sharedmisc.UnwrapExpression(callee.Expression())
	isGlobalObject := ast.IsIdentifier(owner) && globalObjectName.Test(owner.Text()) && coresyntaxast.IsGlobalNamed(owner, owner.Text(), typeChecker)
	if known && builtInError.Test(name) && isGlobalObject {
		return name
	}
	return ""
}

var firstGlobalErrorWrite = rule.NewKey[int]("coreboundary.first-global-error-write")

// A write outside straight-line module code may run before any statement, for
// example inside a hoisted function called earlier in the file.
func possibleErrorWriteStart(target *ast.Node) int {
	assignment := tsx.Parent(target)
	if ast.IsBinaryExpression(assignment) && assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		statement := tsx.Parent(assignment)
		if ast.IsExpressionStatement(statement) && ast.IsSourceFile(tsx.Parent(statement)) {
			return statement.Pos()
		}
	}
	return 0
}

// The checker still resolves the global symbol after a runtime reassignment.
// Neither Error(message) nor new Error(message) then proves the built-in semantics.
func replacesGlobalError(context *rule.Context, clause *ast.Node) bool {
	source := context.File.AsNode()
	firstWrite := firstGlobalErrorWrite.InFile(context, func() int {
		start := source.End()
		relmisc.WalkNodes(source, func(node *ast.Node) bool {
			if !ast.IsIdentifier(node) && !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
				return false
			}
			target := sharedmisc.OutermostExpression(node)
			if (ast.IsAssignmentTarget(target) || ast.IsDeleteExpression(tsx.Parent(target))) && builtInErrorName(node, context.Checker) == "Error" {
				start = min(start, possibleErrorWriteStart(target))
			}
			return start == 0
		}, nil)
		return start
	})
	// A nested catch can run later in a callback or on a subsequent iteration.
	attempt := tsx.Parent(clause)
	return firstWrite < source.End() && (tsx.Parent(attempt) != source || attempt.End() > firstWrite)
}

// new Error('x', { cause: previous }) already keeps a cause, just not the caught one.
func mayCarryCause(thrown *ast.Node, constructorName string) bool {
	expression := sharedmisc.UnwrapExpression(thrown)
	if !ast.IsNewExpression(expression) && !ast.IsCallExpression(expression) {
		return false
	}
	optionsIndex := 1
	if constructorName == "AggregateError" {
		optionsIndex = 2
	}
	// A spread can supply the options or shift a later argument into that position.
	arguments := tsx.Arguments(expression)
	for _, argument := range arguments[:min(len(arguments), optionsIndex+1)] {
		if ast.IsSpreadElement(tsx.Unreparse(argument)) {
			return true
		}
	}
	if len(arguments) <= optionsIndex {
		return false
	}
	options := sharedmisc.UnwrapExpression(arguments[optionsIndex])
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil); name == "cause" {
			return true
		}
	}
	return false
}

// A try that reads a result can lose the underlying read or parse failure. A
// standalone check (for example a credential test) may intentionally mask it.
func readsFallibleResult(node *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsFunctionLike(node) || ast.IsTryStatement(node) {
		return false
	}
	if ast.IsAwaitExpression(node) && !ast.IsExpressionStatement(tsx.Parent(sharedmisc.OutermostExpression(node))) {
		return ast.IsCallExpression(sharedmisc.UnwrapExpression(node.Expression()))
	}
	if ast.IsCallExpression(node) {
		access, ok := coresyntaxast.MemberAccess(sharedmisc.UnwrapExpression(node.Expression()))
		if ok && access.Name == "parse" && ast.IsIdentifier(access.Receiver) &&
			coresyntaxast.IsGlobalNamed(access.Receiver, "JSON", typeChecker) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return readsFallibleResult(child, typeChecker)
	})
}

// canLoseCause reports a try whose failure says more than the replacement: it reads a result or a file, or it cleans up
// after an earlier failure, where the dropped error is the only record of why the cleanup failed.
func canLoseCause(attempt, replacement *ast.Node, typeChecker *checker.Checker) bool {
	block := attempt.AsTryStatement().TryBlock
	if !readsFallibleResult(block, typeChecker) && !readsFile(block) && tsx.FindAncestor(attempt, ast.IsCatchClause) == nil {
		return false
	}
	// A rejected result and a failed read can deliberately share a public message.
	// Preserve the review finding without claiming that the translation was unintended.
	message := sharedmisc.UnwrapExpression(replacement)
	return !ast.IsStringLiteralLike(message) || !throwsSameError(block, message.Text(), typeChecker)
}

func throwsSameError(block *ast.Node, message string, typeChecker *checker.Checker) bool {
	for _, statement := range tsx.Statements(block) {
		if !ast.IsIfStatement(statement) {
			continue
		}
		guard := statement.AsIfStatement()
		rejection := guard.ThenStatement
		if ast.IsBlock(rejection) && len(tsx.Statements(rejection)) == 1 {
			rejection = tsx.Statements(rejection)[0]
		}
		if !ast.IsThrowStatement(rejection) || rejection.Expression() == nil {
			continue
		}
		expression := sharedmisc.UnwrapExpression(rejection.Expression())
		if builtInErrorConstructed(expression, typeChecker) != "Error" || len(tsx.Arguments(expression)) != 1 {
			continue
		}
		value := sharedmisc.UnwrapExpression(tsx.Arguments(expression)[0])
		if ast.IsStringLiteralLike(value) && value.Text() == message && guardsReadResult(guard.Expression, block, typeChecker) {
			return true
		}
	}
	return false
}

func guardsReadResult(node, block *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsIdentifier(node) {
		initializer := sharedmisc.ConstInitializer(node, typeChecker)
		return initializer != nil && initializer.Pos() > block.Pos() && initializer.End() < node.Pos() &&
			ast.GetSourceFileOfNode(initializer) == ast.GetSourceFileOfNode(block) && ast.IsAwaitExpression(initializer)
	}
	return ast.IsAwaitExpression(node) || tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return guardsReadResult(child, block, typeChecker)
	})
}

// readsFile reports `await readFile(path)` whose content is unused: it can fail for more reasons than a missing file.
func readsFile(node *ast.Node) bool {
	if ast.IsFunctionLike(node) || ast.IsTryStatement(node) {
		return false
	}
	if ast.IsCallExpression(node) {
		callee := sharedmisc.UnwrapExpression(node.Expression())
		if ast.IsIdentifier(callee) && callee.Text() == "readFile" {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, readsFile)
}

func checkRethrowWithoutCause(clause *ast.Node, context *rule.Context, file string, supportsErrorOptions bool) *rule.Finding {
	caught := caughtError(clause, context.Checker)
	// An underscore name says the value is unused on purpose; any other use in the block means the code looked at it.
	if caught == nil || strings.HasPrefix(caught.name, "_") || mentions(clause, caught, context.Checker) {
		return nil
	}
	// A block that does anything besides throw (reports to the user, cleans up) is translating the failure on purpose.
	statements := tsx.Statements(clause.AsCatchClause().Block)
	if len(statements) != 1 || !ast.IsThrowStatement(statements[0]) {
		return nil
	}
	statement := statements[0]
	thrown := tsx.Unreparse(statement.Expression())
	if thrown == nil {
		return nil
	}
	created := builtInErrorConstructed(thrown, context.Checker)
	if created == "" || mayCarryCause(thrown, created) || (created == "Error" && context.Checker != nil && replacesGlobalError(context, clause)) {
		return nil
	}
	finding := coreresource.FindingAt(context.File, file, statement, "error-rethrown-without-cause",
		"This throws a new "+created+" from a catch block without the caught error, so the original message and stack are lost. Pass it as `{ cause: "+caught.name+" }`.")
	constructor := sharedmisc.UnwrapExpression(thrown)
	arguments := tsx.Arguments(constructor)
	if created == "Error" && context.Checker != nil && caught.symbol != nil &&
		len(arguments) == 1 && canLoseCause(tsx.Parent(clause), arguments[0], context.Checker) {
		finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.DiscardedCause)
	}
	if created == "Error" && supportsErrorOptions && context.Checker != nil {
		if edit := coreresource2.PlanErrorCause(thrown, caught.name, context.Checker); edit != nil {
			// Keep the catch binding in the same hunk so application rejects a rename after the scan.
			start := tsx.UTF16Offset(context.Text, context.Start(clause))
			finding.SetPlan(coreresource2.ErrorCausePlan, rule.NewObject().
				Set("source", context.Text).
				Set("edit", rule.NewObject().
					Set("start", start).
					Set("end", edit.End).
					Set("text", jskit.Slice(context.Text, start, edit.Start)+edit.Text)))
		}
	}
	return finding
}

func unaryThrowKind(unary *ast.PrefixUnaryExpression, typeChecker *checker.Checker) string {
	switch unary.Operator {
	case ast.KindExclamationToken:
		return "a boolean"
	case ast.KindPlusToken, ast.KindMinusToken, ast.KindTildeToken:
		switch nonErrorValueKind(unary.Operand, typeChecker) {
		case "a number", "a boolean", "a string", "null", "undefined":
			return "a number"
		case "a bigint":
			// Unary plus on a bigint raises TypeError before the throw executes.
			if unary.Operator != ast.KindPlusToken {
				return "a bigint"
			}
		}
	}
	return ""
}

func nonErrorValueKind(expression *ast.Node, typeChecker *checker.Checker) string {
	value := sharedmisc.UnwrapExpression(expression)
	switch {
	case ast.IsStringLiteralLike(value) || ast.IsTemplateExpression(value) || ast.IsTypeOfExpression(value):
		return "a string"
	case ast.IsNumericLiteral(value):
		return "a number"
	case ast.IsBigIntLiteral(value):
		return "a bigint"
	case ast.IsVoidExpression(value):
		return "undefined"
	case ast.IsPrefixUnaryExpression(value):
		return unaryThrowKind(value.AsPrefixUnaryExpression(), typeChecker)
	case ast.IsConditionalExpression(value):
		choice := value.AsConditionalExpression()
		kind := nonErrorValueKind(choice.WhenTrue, typeChecker)
		if kind != "" && kind == nonErrorValueKind(choice.WhenFalse, typeChecker) {
			return kind
		}
	case ast.IsIdentifier(value) && coresyntaxast.IsGlobalNamed(value, "undefined", typeChecker):
		return "undefined"
	case ast.IsObjectLiteralExpression(value):
		if !boundary.PreservesStackOnClonedObject(value, typeChecker) {
			return "an object literal"
		}
	case ast.IsArrayLiteralExpression(value):
		return "an array"
	case value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword:
		return "a boolean"
	case value.Kind == ast.KindNullKeyword:
		return "null"
	case ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken:
		binary := value.AsBinaryExpression()
		if nonErrorValueKind(binary.Left, typeChecker) == "a string" || nonErrorValueKind(binary.Right, typeChecker) == "a string" {
			return "a string"
		}
	}
	return ""
}

func handlesLocalFallback(clause *ast.Node, typeChecker *checker.Checker) bool {
	statements := tsx.Statements(clause.AsCatchClause().Block)
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return false
	}
	if clause.AsCatchClause().VariableDeclaration == nil {
		return true
	}
	binding := caughtError(clause, typeChecker)
	return binding != nil && !mentions(clause, binding, typeChecker)
}

func returnsLocalFallback(node *ast.Node, typeChecker *checker.Checker, fallbackByCatch map[*ast.Node]bool) bool {
	child := node
	for parent := tsx.Parent(node); parent != nil; parent = tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) || ast.IsClassLike(parent) {
			return false
		}
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == child && parent.AsTryStatement().CatchClause != nil {
			clause := parent.AsTryStatement().CatchClause
			if cached, ok := fallbackByCatch[clause]; ok {
				return cached
			}
			accepted := handlesLocalFallback(clause, typeChecker)
			fallbackByCatch[clause] = accepted
			return accepted
		}
		child = parent
	}
	return false
}

// inDefaultClause is a guard for a case that should not happen.
func inDefaultClause(node *ast.Node) bool {
	for parent := tsx.Parent(node); parent != nil && !ast.IsFunctionLike(parent); parent = tsx.Parent(parent) {
		if parent.Kind == ast.KindDefaultClause {
			return true
		}
	}
	return false
}

// throwCheck is what every throw statement of one file is checked with.
type throwCheck struct {
	context         *rule.Context
	file            string
	withProgram     bool
	fallbackByCatch map[*ast.Node]bool
	findings        *[]*rule.Finding
}

var storyFile = jsre.MustCompile(`\.stor(?:y|ies)\.[cm]?[jt]sx?$`, "i")

// writesSentence reports text with words in it. A single token such as 'CANCELLED' can be a signal that the catching
// code compares, while a sentence is written for whoever debugs the failure.
func writesSentence(expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(expression)
	switch {
	case ast.IsStringLiteralLike(value):
		return strings.Contains(value.Text(), " ")
	case ast.IsTemplateExpression(value):
		template := value.AsTemplateExpression()
		return strings.Contains(template.Head.Text(), " ") || slices.ContainsFunc(template.TemplateSpans.Nodes, func(span *ast.Node) bool {
			return strings.Contains(span.AsTemplateSpan().Literal.Text(), " ")
		})
	case ast.IsBinaryExpression(value):
		return writesSentence(value.AsBinaryExpression().Left) || writesSentence(value.AsBinaryExpression().Right)
	}
	return false
}

func checkThrowNonError(node *ast.Node, check throwCheck) {
	context, file, findings := check.context, check.file, check.findings
	expression := sharedmisc.UnwrapExpression(node.Expression())
	if expression == nil {
		return
	}
	kind := nonErrorValueKind(expression, context.Checker)
	if kind == "" || returnsLocalFallback(node, context.Checker, check.fallbackByCatch) {
		return
	}
	uncertain := context.Checker != nil && ast.IsObjectLiteralExpression(expression) && boundary.CopiesUnresolvedError(expression, context.Checker)
	message := "This throws " + kind + ", which has no stack trace and fails `instanceof Error` checks. Throw an Error (or a subclass) instead."
	if uncertain {
		message = "This object copies the original stack property but fails `instanceof Error` checks. Throw an Error if callers rely on its prototype."
	}
	finding := coreresource.FindingAt(context.File, file, node, "throw-non-error", message)
	if kind == "a string" && writesSentence(expression) && !storyFile.Test(file) && !inDefaultClause(node) {
		finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.ThrownSentence)
	}
	if uncertain {
		finding.Set("contextualReason", "The guarded error is typed as any. Check whether the source provides a stack and whether callers need an Error instance.")
	}
	if context.Checker != nil && context.Program != nil && check.withProgram && ast.IsStringLiteralLike(expression) {
		if plan := coreresource2.PlanThrownString(context.FS(), expression, context.Checker, context.Program.TS); plan != nil {
			finding.SetPlan(coreresource2.ThrowStringPlan, throwStringPlanObject(plan))
		}
	}
	*findings = append(*findings, finding)
}

func isFailureLog(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := tsx.Unreparse(node.Expression())
	method, known := coresyntaxast.StaticMemberName(callee)
	if !known || !failureLogMethods(method) {
		return false
	}
	if typeChecker != nil {
		if _, known := loggerconfig.LoggerLibraryOf(callee, typeChecker); known {
			return true
		}
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	for ast.IsPropertyAccessExpression(receiver) {
		if loggerName.Test(receiver.Name().Text()) {
			return true
		}
		receiver = sharedmisc.UnwrapExpression(receiver.Expression())
	}
	return ast.IsIdentifier(receiver) && loggerName.Test(receiver.Text())
}

// err instanceof Error only inspects the value, so it neither logs nor hands the error on.
func isTypeGuard(reference *ast.Node) bool {
	value := resourceRules.OutermostWrapper(reference)
	guard := tsx.Parent(value)
	return ast.IsBinaryExpression(guard) && guard.AsBinaryExpression().OperatorToken.Kind == ast.KindInstanceOfKeyword && tsx.Unreparse(guard.AsBinaryExpression().Left) == value
}

func isMessageRead(reference *ast.Node) bool {
	value := resourceRules.OutermostWrapper(reference)
	access := tsx.Parent(value)
	if !(ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access)) || tsx.Unreparse(access.Expression()) != value {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(access)
	return name == "message"
}

func enclosingFailureLog(reference, block *ast.Node, typeChecker *checker.Checker) *ast.Node {
	for current := reference; current != nil && current != block; current = tsx.Parent(current) {
		if isFailureLog(current, typeChecker) {
			return current
		}
	}
	return nil
}

func isProcessExit(node *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	return name == "exit" && boundary.IsProcess(sharedmisc.UnwrapExpression(callee.Expression()), context, "exit")
}

func isNonZeroLiteral(expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsPrefixUnaryExpression(value) {
		unary := value.AsPrefixUnaryExpression()
		if unary.Operator == ast.KindMinusToken || unary.Operator == ast.KindPlusToken {
			value = sharedmisc.UnwrapExpression(unary.Operand)
		}
	}
	if !ast.IsNumericLiteral(value) {
		return false
	}
	number, valid := jskit.ToNumber(strings.ReplaceAll(value.Text(), "_", ""))
	return !valid || number != 0
}

// Follow assignments in source order. A conditional write can clear a failure status but cannot establish one.
func nextExitCodeFailure(node, block *ast.Node, failure bool, context *rule.Context) (bool, bool) {
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return false, false
	}
	name, _ := coresyntaxast.StaticMemberName(node)
	if name != "exitCode" || !boundary.IsProcess(sharedmisc.UnwrapExpression(node.Expression()), context, "exitCode") {
		return false, false
	}
	target := sharedmisc.OutermostExpression(node)
	if !ast.IsAssignmentTarget(target) {
		return false, false
	}
	// ++, --, destructuring and other writes leave an unknown code.
	assignment := tsx.Parent(target)
	if !ast.IsBinaryExpression(assignment) {
		return false, true
	}
	statement := tsx.Parent(sharedmisc.OutermostExpression(assignment))
	unconditional := ast.IsExpressionStatement(statement) && tsx.Parent(statement) == block
	sets := unconditional && isNonZeroLiteral(assignment.AsBinaryExpression().Right)
	switch assignment.AsBinaryExpression().OperatorToken.Kind {
	case ast.KindEqualsToken:
		return sets, true
	// ||= and ??= never replace a non-zero code; &&= replaces only a non-zero one.
	case ast.KindBarBarEqualsToken:
		return failure || sets, true
	case ast.KindQuestionQuestionEqualsToken:
		return failure, true
	case ast.KindAmpersandAmpersandEqualsToken:
		return failure && sets, true
	default:
		return false, true
	}
}

func alwaysExits(statement *ast.Node, context *rule.Context) bool {
	if ast.IsThrowStatement(statement) {
		return true
	}
	if ast.IsBlock(statement) {
		return slices.ContainsFunc(tsx.Statements(statement), func(child *ast.Node) bool {
			return alwaysExits(child, context)
		})
	}
	if ast.IsIfStatement(statement) {
		branch := statement.AsIfStatement()
		return branch.ElseStatement != nil && alwaysExits(branch.ThenStatement, context) && alwaysExits(branch.ElseStatement, context)
	}
	if !ast.IsExpressionStatement(statement) && !ast.IsReturnStatement(statement) {
		return false
	}
	return statement.Expression() != nil && isProcessExit(sharedmisc.UnwrapExpression(statement.Expression()), context)
}

func leavesFailureStatus(block *ast.Node, context *rule.Context) bool {
	exitCodeFailure := false
	ownNodes(block, func(node *ast.Node) {
		if next, found := nextExitCodeFailure(node, block, exitCodeFailure, context); found {
			exitCodeFailure = next
		}
	})
	return exitCodeFailure
}

// CLI catches may log several known errors and rethrow the rest. Every continuing branch
// must establish its own failure status, independent of writes in sibling branches.
func reportsFailure(statement *ast.Node, context *rule.Context) bool {
	if ast.IsIfStatement(statement) {
		branch := statement.AsIfStatement()
		return branch.ElseStatement != nil && reportsFailure(branch.ThenStatement, context) && reportsFailure(branch.ElseStatement, context)
	}
	if alwaysExits(statement, context) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	for _, child := range tsx.Statements(statement) {
		if !ast.IsExpressionStatement(child) {
			return false
		}
	}
	return leavesFailureStatus(statement, context)
}

func overridesProcessReturn(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	return ast.IsReturnStatement(node) || ast.IsThrowStatement(node) || node.Kind == ast.KindBreakStatement ||
		node.Kind == ast.KindContinueStatement || tsx.ForEachChildUntil(node, overridesProcessReturn)
}

// A numeric return is a failure status only when the private CLI entry forwards it to process.exit.
func returnsProcessFailure(statement *ast.Node, context *rule.Context) bool {
	if !ast.IsReturnStatement(statement) || statement.Expression() == nil || !isNonZeroLiteral(statement.Expression()) {
		return false
	}
	owner := tsx.FindAncestor(statement, ast.IsFunctionLike)
	if owner == nil || !ast.IsFunctionDeclaration(owner) || owner.Name() == nil || !ast.IsSourceFile(tsx.Parent(owner)) ||
		ast.GetCombinedModifierFlags(owner)&ast.ModifierFlagsExport != 0 {
		return false
	}
	entry, ok := requestnode.PrivateProcessEntries(context, context.File).Get(owner.Name().Text())
	if !ok {
		return false
	}
	// An enclosing finally can replace the status, even outside the try that caught the error.
	for child := statement; child != owner; child = tsx.Parent(child) {
		if parent := tsx.Parent(child); ast.IsTryStatement(parent) {
			cleanup := parent.AsTryStatement().FinallyBlock
			if cleanup != nil && cleanup != child && overridesProcessReturn(cleanup) {
				return false
			}
		}
	}
	member := tsx.Parent(tsx.Parent(entry))
	if !ast.IsPropertyAccessExpression(member) || member.Name().Text() != "then" || !ast.IsCallExpression(tsx.Parent(member)) {
		return false
	}
	callbacks := tsx.Arguments(tsx.Parent(member))
	if len(callbacks) == 0 || !ast.IsArrowFunction(callbacks[0]) {
		return false
	}
	parameters := tsx.Parameters(callbacks[0])
	if len(parameters) != 1 || !ast.IsIdentifier(parameters[0].Name()) || parameters[0].AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	exit := callbacks[0].Body()
	if ast.IsBlock(exit) {
		statements := tsx.Statements(exit)
		if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
			return false
		}
		exit = statements[0].Expression()
	}
	if !isProcessExit(exit, context) {
		return false
	}
	args := tsx.Arguments(exit)
	return len(args) == 1 && ast.IsIdentifier(args[0]) && args[0].Text() == parameters[0].Name().Text()
}

func exitsOrThrows(block *ast.Node, context *rule.Context, log *ast.Node) bool {
	// A conditional exit only protects logs in that branch, not a log reached on a continuing path.
	for current := tsx.Parent(log); current != nil; current = tsx.Parent(current) {
		if ast.IsBlock(current) && alwaysExits(current, context) {
			return true
		}
		if current == block || ast.IsFunctionLike(current) {
			break
		}
	}
	statements := tsx.Statements(block)
	if len(statements) > 0 {
		last := statements[len(statements)-1]
		if returnsProcessFailure(last, context) || (ast.IsIfStatement(last) && reportsFailure(last, context)) {
			return true
		}
	}
	return leavesFailureStatus(block, context)
}

// A nested catch that reuses the name declares its own binding, so its references are not the outer error.
func isShadowedByNestedCatch(node *ast.Node, name string, outer *ast.Node) bool {
	for current := node; current != nil && current != outer.AsCatchClause().Block; current = tsx.Parent(current) {
		if ast.IsCatchClause(current) {
			if caught := caughtError(current, nil); caught != nil && caught.name == name {
				return true
			}
		}
	}
	return false
}

// errorLogReceiver reports `logger.error`, `this.logger.error` or the global `console.error`.
func errorLogReceiver(logged *ast.Node, context *rule.Context, file string) bool {
	callee := sharedmisc.UnwrapExpression(logged.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "error" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if ast.IsPropertyAccessExpression(receiver) {
		return receiver.Name().Text() == "logger"
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	// Scripts print a terse console line on purpose: the person running them reads it.
	return receiver.Text() == "logger" || receiver.Text() == "console" && !scriptFile.Test(system.NormalizeSlashes(file)) &&
		coresyntaxast.IsGlobalNamed(receiver, "console", context.Checker)
}

var cacheClient = jsre.MustCompile(`redis|cache$|^cache(?:client|manager|service|store)$`, "i")

func awaitedCall(node *ast.Node) *ast.Node {
	if !ast.IsAwaitExpression(node) {
		return nil
	}
	if call := sharedmisc.UnwrapExpression(node.Expression()); ast.IsCallExpression(call) {
		return call
	}
	return nil
}

// callsCache reports `redis.get(key)` or `this.redisService.getClient().del(key)`: the client is a cache, whatever the
// arguments or a helper such as `initCache()` say.
func callsCache(call *ast.Node) bool {
	receiver := sharedmisc.UnwrapExpression(call.Expression())
	for ast.IsPropertyAccessExpression(receiver) || ast.IsCallExpression(receiver) {
		receiver = sharedmisc.UnwrapExpression(receiver.Expression())
		if ast.IsIdentifier(receiver) && cacheClient.Test(receiver.Text()) ||
			ast.IsPropertyAccessExpression(receiver) && cacheClient.Test(receiver.Name().Text()) {
			return true
		}
	}
	return false
}

// Folders of command line programs, and the file names Node's own test runner picks up (test-*.js, *.test.js).
var scriptFile = jsre.MustCompile(`(?:^|\/)(?:scripts?|bin)\/|(?:^|\/)test-[^\/]*$|\.(?:test|spec)\.[cm]?[jt]sx?$`, "i")

// onlyLogsAndLeaves reports a catch statement that neither handles the failure nor hands the error on: a log call, a
// return of something else, or either of those behind a test of the error's class.
func onlyLogsAndLeaves(statement, clause *ast.Node, caught *caughtErrorBinding, context *rule.Context) bool {
	switch {
	case ast.IsExpressionStatement(statement):
		return isFailureLog(statement.Expression(), context.Checker)
	case ast.IsReturnStatement(statement):
		return statement.Expression() == nil || !containsCaughtRead(statement.Expression(), clause, caught, context.Checker)
	case ast.IsBlock(statement):
		return !slices.ContainsFunc(tsx.Statements(statement), func(child *ast.Node) bool {
			return !onlyLogsAndLeaves(child, clause, caught, context)
		})
	case ast.IsIfStatement(statement):
		branch := statement.AsIfStatement()
		return branch.ElseStatement == nil && testsErrorClass(branch.Expression) &&
			onlyLogsAndLeaves(branch.ThenStatement, clause, caught, context)
	}
	return false
}

func testsErrorClass(condition *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(condition)
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindInstanceOfKeyword:
		return true
	case ast.KindBarBarToken:
		return testsErrorClass(binary.Left) && testsErrorClass(binary.Right)
	}
	return false
}

func containsCaughtRead(node, clause *ast.Node, caught *caughtErrorBinding, typeChecker *checker.Checker) bool {
	return readsCaughtError(node, caught, clause, typeChecker) || tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return containsCaughtRead(child, clause, caught, typeChecker)
	})
}

// A leading rethrow under a separate flag cannot preserve the error on the
// path that reaches the log. A guard on the error itself can select an expected failure.
func rethrowsUnderFlag(statement, clause *ast.Node, caught *caughtErrorBinding, typeChecker *checker.Checker) bool {
	if !ast.IsIfStatement(statement) {
		return false
	}
	branch := statement.AsIfStatement()
	if branch.ElseStatement != nil || containsCaughtRead(branch.Expression, clause, caught, typeChecker) {
		return false
	}
	condition := sharedmisc.UnwrapExpression(branch.Expression)
	if ast.IsBinaryExpression(condition) {
		binary := condition.AsBinaryExpression()
		if binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken && binary.OperatorToken.Kind != ast.KindExclamationEqualsEqualsToken {
			return false
		}
		if !ast.IsStringLiteralLike(binary.Right) && !ast.IsBooleanLiteral(binary.Right) {
			return false
		}
		condition = sharedmisc.UnwrapExpression(binary.Left)
	}
	if !ast.IsIdentifier(condition) && !ast.IsPropertyAccessExpression(condition) {
		return false
	}
	body := branch.ThenStatement
	if ast.IsBlock(body) && len(tsx.Statements(body)) == 1 {
		body = tsx.Statements(body)[0]
	}
	return ast.IsThrowStatement(body) && readsCaughtError(sharedmisc.UnwrapExpression(body.Expression()), caught, clause, typeChecker)
}

func awaitedAssignmentTarget(statement *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
		return nil
	}
	assignment := statement.Expression().AsBinaryExpression()
	if assignment.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(assignment.Left) || awaitedCall(assignment.Right) == nil {
		return nil
	}
	return sharedmisc.SymbolOf(assignment.Left, typeChecker)
}

// The inner catch handles the first call, but its own awaited replacement can
// still reject into the outer catch. Require both calls to fill the same binding.
func hasAwaitedReplacement(statement *ast.Node, typeChecker *checker.Checker) bool {
	attempt := statement.AsTryStatement()
	if typeChecker == nil || attempt.CatchClause == nil || attempt.FinallyBlock != nil {
		return false
	}
	primary := tsx.Statements(attempt.TryBlock)
	fallback := tsx.Statements(attempt.CatchClause.AsCatchClause().Block)
	if len(primary) != 1 || len(fallback) == 0 {
		return false
	}
	for _, step := range fallback[:len(fallback)-1] {
		if !ast.IsExpressionStatement(step) || !ast.IsCallExpression(step.Expression()) {
			return false
		}
		method, known := coresyntaxast.StaticMemberName(step.Expression().Expression())
		if !known || (method != "error" && method != "warn") {
			return false
		}
	}
	target := awaitedAssignmentTarget(primary[0], typeChecker)
	return target != nil && target == awaitedAssignmentTarget(fallback[len(fallback)-1], typeChecker)
}

func retryLiteral(node *ast.Node) (uint64, bool) {
	if node == nil || !ast.IsNumericLiteral(node) {
		return 0, false
	}
	value, err := strconv.ParseUint(node.Text(), 10, 32)
	return value, err == nil
}

// Prove the log runs on the last pass of a bounded retry loop. Requiring
// a local counter and a single use in the body excludes resets and shadowing.
func finalRetryGuard(body, condition *ast.Node) bool {
	if !ast.IsBlock(body) || len(tsx.Statements(body)) != 1 || !ast.IsForStatement(body.Parent) || !ast.IsBinaryExpression(condition) {
		return false
	}
	loop := body.Parent.AsForStatement()
	if loop.Initializer == nil || !ast.IsVariableDeclarationList(loop.Initializer) || loop.Initializer.LoadFlags()&ast.NodeFlagsLet == 0 ||
		loop.Condition == nil || !ast.IsBinaryExpression(loop.Condition) || loop.Incrementor == nil || !ast.IsPostfixUnaryExpression(loop.Incrementor) {
		return false
	}
	declarations := loop.Initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) {
		return false
	}
	counter := declarations[0].Name().Text()
	isCounter := func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == counter }
	bound, guard, step := loop.Condition.AsBinaryExpression(), condition.AsBinaryExpression(), loop.Incrementor.AsPostfixUnaryExpression()
	if !isCounter(bound.Left) || !isCounter(guard.Left) || !isCounter(step.Operand) ||
		guard.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || step.Operator != ast.KindPlusPlusToken {
		return false
	}
	start, startOK := retryLiteral(declarations[0].Initializer())
	limit, limitOK := retryLiteral(bound.Right)
	last, lastOK := retryLiteral(guard.Right)
	if !startOK || !limitOK || !lastOK || start >= last {
		return false
	}
	lastPass := bound.OperatorToken.Kind == ast.KindLessThanToken && last+1 == limit ||
		bound.OperatorToken.Kind == ast.KindLessThanEqualsToken && last == limit
	if !lastPass {
		return false
	}
	var otherUse func(*ast.Node) bool
	otherUse = func(node *ast.Node) bool {
		return node != guard.Left && isCounter(node) || tsx.ForEachChildUntil(node, otherUse)
	}
	return !otherUse(body)
}

// A delay between attempts cannot recover a failure on the path that
// logs and returns. Both success and the final failure must leave immediately.
func logsFinalRetry(clause, logged *ast.Node) bool {
	failure := tsx.Statements(clause.AsCatchClause().Block)
	if len(failure) == 0 || len(failure) > 2 || !ast.IsIfStatement(failure[0]) ||
		len(failure) == 2 && (!ast.IsExpressionStatement(failure[1]) || awaitedCall(failure[1].Expression()) == nil) {
		return false
	}
	branch := failure[0].AsIfStatement()
	if branch.ElseStatement != nil || !ast.IsBlock(branch.ThenStatement) {
		return false
	}
	success := tsx.Statements(clause.Parent.AsTryStatement().TryBlock)
	terminal := tsx.Statements(branch.ThenStatement)
	for _, path := range [][]*ast.Node{success, terminal} {
		if len(path) != 2 || !ast.IsExpressionStatement(path[0]) || !ast.IsReturnStatement(path[1]) || path[1].Expression() != nil {
			return false
		}
	}
	call := awaitedCall(success[0].Expression())
	return call != nil && !ast.IsOptionalChain(call) && terminal[0].Expression() == logged &&
		finalRetryGuard(clause.Parent.Parent, branch.Expression)
}

// Keep deliberate validation failures, recovery logic and script output contextual. A catch that only logs the
// message of an awaited operation's failure drops the error for good.
func dropsStackAfterAwait(clause, logged *ast.Node, caught *caughtErrorBinding, context *rule.Context, file string) bool {
	attempt := tsx.Parent(clause).AsTryStatement()
	if attempt.FinallyBlock != nil || !errorLogReceiver(logged, context, file) {
		return false
	}
	statements := tsx.Statements(clause.AsCatchClause().Block)
	if len(statements) > 1 && rethrowsUnderFlag(statements[0], clause, caught, context.Checker) {
		statements = statements[1:]
	}
	if slices.ContainsFunc(statements, func(statement *ast.Node) bool {
		return !onlyLogsAndLeaves(statement, clause, caught, context)
	}) && (!logsFinalRetry(clause, logged) || scriptFile.Test(system.NormalizeSlashes(file))) {
		return false
	}
	awaited := false
	var ambiguous func(*ast.Node) bool
	ambiguous = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return false
		}
		// The code's own throw carries a message written to be logged alone.
		if ast.IsThrowStatement(node) || ast.IsTryStatement(node) &&
			(tsx.Parent(node) != attempt.TryBlock || !hasAwaitedReplacement(node, context.Checker)) {
			return true
		}
		if call := awaitedCall(node); call != nil {
			// A cache that is down is an expected, degraded mode: its message is the diagnosis.
			if callsCache(call) {
				return true
			}
			awaited = true
		}
		return tsx.ForEachChildUntil(node, ambiguous)
	}
	return !ambiguous(attempt.TryBlock) && awaited
}

func checkLoggedWithoutStack(clause *ast.Node, context *rule.Context, file string, findings *[]*rule.Finding) {
	caught := caughtError(clause, context.Checker)
	if caught == nil {
		return
	}
	block := clause.AsCatchClause().Block
	var references []*ast.Node
	relmisc.WalkNodes(block, func(node *ast.Node) bool {
		if readsCaughtError(node, caught, clause, context.Checker) {
			references = append(references, node)
		}
		return false
	}, nil)
	var logReads []*ast.Node
	for _, reference := range references {
		if !isTypeGuard(reference) && !ast.IsThrowStatement(tsx.Parent(resourceRules.OutermostWrapper(reference))) {
			if !isMessageRead(reference) {
				return
			}
			logReads = append(logReads, reference)
		}
	}
	checked := map[*ast.Node]bool{}
	for _, reference := range logReads {
		logged := enclosingFailureLog(reference, block, context.Checker)
		if logged == nil || checked[logged] {
			continue
		}
		checked[logged] = true
		if exitsOrThrows(block, context, logged) {
			continue
		}
		finding := coreresource.FindingAt(context.File, file, logged, "error-logged-without-stack",
			"This catch block logs only "+caught.name+".message and carries on, so the stack trace and any cause are lost. Log the error itself (for example `logger.error({ err: "+caught.name+" }, ...)`) or rethrow it.")
		if dropsStackAfterAwait(clause, logged, caught, context, file) {
			finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.DroppedStack)
		}
		*findings = append(*findings, finding)
		return
	}
}

// The logged argument that carries reference: the reference itself, or an object or array
// literal that holds it as a value ({ err }, { ...{ err } }, [err], [...[err]]).
func loggedArgumentOf(reference *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := resourceRules.OutermostWrapper(reference)
	var activeProperty *ast.Node
	var activeKey string
	options := &coresyntaxast.EffectivePropertyOptions{Checker: typeChecker}
	for {
		parent := tsx.Parent(value)
		switch {
		case (ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == value) || ast.IsShorthandPropertyAssignment(parent):
			object := tsx.Parent(parent)
			key, known := coresyntaxast.StaticPropertyName(parent.Name(), typeChecker)
			if !known {
				return value
			}
			property, unknown := coresyntaxast.EffectiveProperty(object, key, options, 0)
			if property != parent && !unknown {
				return value
			}
			activeProperty = parent
			activeKey = key
			value = resourceRules.OutermostWrapper(object)
		case ast.IsSpreadAssignment(parent) && ast.IsObjectLiteralExpression(tsx.Parent(parent)):
			if activeProperty == nil {
				return value
			}
			outer := tsx.Parent(parent)
			property, unknown := coresyntaxast.EffectiveProperty(outer, activeKey, options, 0)
			if property != activeProperty && !unknown {
				return value
			}
			value = resourceRules.OutermostWrapper(outer)
		case ast.IsArrayLiteralExpression(parent) || (ast.IsSpreadElement(parent) && ast.IsArrayLiteralExpression(tsx.Parent(parent))):
			activeProperty = nil
			activeKey = ""
			if ast.IsSpreadElement(parent) {
				parent = tsx.Parent(parent)
			}
			value = resourceRules.OutermostWrapper(parent)
		default:
			return value
		}
	}
}

func isStringMessage(message *ast.Node, typeChecker *checker.Checker) bool {
	if message == nil {
		return false
	}
	value := sharedmisc.UnwrapExpression(message)
	if ast.IsStringLiteralLike(value) || ast.IsTemplateExpression(value) {
		return true
	}
	messageType := typeChecker.GetTypeAtLocation(value)
	if !messageType.IsUnion() {
		return messageType.Flags()&checker.TypeFlagsStringLike != 0
	}
	return slices.ContainsFunc(messageType.Types(), func(member *checker.Type) bool {
		return member.Flags()&checker.TypeFlagsStringLike != 0
	})
}

type stackSearchContext struct {
	caught  *caughtErrorBinding
	clause  *ast.Node
	checker *checker.Checker
}

func isCaughtStackAccess(expression *ast.Node, context stackSearchContext) bool {
	if ast.IsPropertyAccessExpression(expression) && expression.Name().Text() == "stack" &&
		readsCaughtError(sharedmisc.UnwrapExpression(expression.Expression()), context.caught, context.clause, context.checker) {
		return true
	}
	if !ast.IsElementAccessExpression(expression) {
		return false
	}
	argument := tsx.Unreparse(expression.AsElementAccessExpression().ArgumentExpression)
	return ast.IsStringLiteralLike(argument) && argument.Text() == "stack" &&
		readsCaughtError(sharedmisc.UnwrapExpression(expression.Expression()), context.caught, context.clause, context.checker)
}

const maxStackSearchDepth = 6

func serializesObjectStack(expression *ast.Node, context stackSearchContext, depth int, visited map[*ast.Node]bool, seenKeys map[string]bool) bool {
	if depth > maxStackSearchDepth {
		return false
	}
	for _, property := range slices.Backward(expression.Properties()) {
		if ast.IsSpreadAssignment(property) {
			operand := tsx.Unreparse(property.Expression())
			spread := maintanalysis.StableConstValue(operand, context.checker, nil)
			if spread == nil {
				spread = sharedmisc.UnwrapExpression(operand)
			}
			if ast.IsObjectLiteralExpression(spread) && serializesObjectStack(spread, context, depth+1, visited, seenKeys) {
				return true
			}
			continue
		}
		if key, known := coresyntaxast.StaticPropertyName(property.Name(), context.checker); known {
			if seenKeys[key] {
				continue
			}
			seenKeys[key] = true
		}
		var propValue *ast.Node
		switch {
		case ast.IsPropertyAssignment(property):
			propValue = tsx.Unreparse(property.Initializer())
		case ast.IsShorthandPropertyAssignment(property):
			propValue = property.Name()
		default:
			propValue = coresyntaxast.DirectGetterValue(property)
		}
		if propValue != nil && serializesCaughtStack(propValue, context, depth+1, visited) {
			return true
		}
	}
	return false
}

func serializesCaughtStack(node *ast.Node, context stackSearchContext, depth int, visited map[*ast.Node]bool) bool {
	if depth > maxStackSearchDepth || visited[node] || !ast.IsExpression(node) {
		return false
	}
	visited[node] = true
	defer delete(visited, node)
	expression := sharedmisc.UnwrapExpression(node)
	if isCaughtStackAccess(expression, context) {
		return true
	}
	if ast.IsIdentifier(expression) {
		initializer := sharedmisc.ConstInitializer(expression, context.checker)
		return initializer != nil && serializesCaughtStack(initializer, context, depth+1, visited)
	}
	if ast.IsObjectLiteralExpression(expression) {
		return serializesObjectStack(expression, context, depth, visited, map[string]bool{})
	}
	if !ast.IsArrayLiteralExpression(expression) {
		return false
	}
	return slices.ContainsFunc(expression.Elements(), func(element *ast.Node) bool {
		target := tsx.Unreparse(element)
		if ast.IsSpreadElement(target) {
			operand := tsx.Unreparse(target.Expression())
			target = maintanalysis.StableConstValue(operand, context.checker, nil)
			if target == nil {
				target = sharedmisc.UnwrapExpression(operand)
			}
		}
		return serializesCaughtStack(target, context, depth+1, visited)
	})
}

func isCaughtStackString(node *ast.Node, context stackSearchContext, depth int, visited map[*ast.Node]bool) bool {
	if depth > maxStackSearchDepth || visited[node] || !ast.IsExpression(node) {
		return false
	}
	visited[node] = true
	defer delete(visited, node)
	expression := sharedmisc.UnwrapExpression(node)
	if isCaughtStackAccess(expression, context) {
		return true
	}
	if !ast.IsIdentifier(expression) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(expression, context.checker)
	return initializer != nil && isCaughtStackString(initializer, context, depth+1, visited)
}

var stackPlaceholder = jsre.MustCompile(`%([%sdifjoO])`, "g")

// Object-serializing Pino placeholders (%j, %o, %O) write the argument's own properties
// into msg, so an object literal that serializes the caught error's .stack preserves it there;
// %s preserves a direct .stack string. A stable message or a template expression evaluates to the
// same format string, and a ${error.stack} substitution already writes the stack into msg.
func hasInterpolatedStack(arguments []*ast.Node, context stackSearchContext) bool {
	if len(arguments) == 0 {
		return false
	}
	node := sharedmisc.UnwrapExpression(arguments[0])
	for depth := 0; depth < maxStackSearchDepth && ast.IsIdentifier(node); depth++ {
		resolved := sharedmisc.ConstInitializer(node, context.checker)
		if resolved == nil {
			break
		}
		node = sharedmisc.UnwrapExpression(resolved)
	}
	var text string
	if ast.IsTemplateExpression(node) {
		template := node.AsTemplateExpression()
		var format strings.Builder
		format.WriteString(template.Head.Text())
		for _, span := range template.TemplateSpans.Nodes {
			if isCaughtStackString(tsx.Unreparse(span.AsTemplateSpan().Expression), context, 0, map[*ast.Node]bool{}) {
				return true
			}
			format.WriteString(span.AsTemplateSpan().Literal.Text())
		}
		text = format.String()
	} else if ast.IsStringLiteralLike(node) {
		text = node.Text()
	} else {
		return false
	}
	placeholderIndex := 0
	for _, match := range stackPlaceholder.All(text) {
		specifier := match.Groups[1]
		if specifier == "%" {
			continue
		}
		placeholderIndex++
		if placeholderIndex >= len(arguments) {
			break
		}
		value := tsx.Unreparse(arguments[placeholderIndex])
		if specifier == "s" && isCaughtStackString(value, context, 0, map[*ast.Node]bool{}) {
			return true
		}
		if (specifier == "j" || specifier == "o" || specifier == "O") && serializesCaughtStack(value, context, 0, map[*ast.Node]bool{}) {
			return true
		}
	}
	return false
}

// pino reads a string first argument as the message and uses later arguments only as values for its
// format placeholders, which drop an error or turn it into text (%s, %j, %o), so
// logger.error('failed', err) and logger.error('failed: %o', { err }) lose the stack. A logger
// built with hooks, or with options that cannot be read, may rewrite the arguments
// (hooks.logMethod), so it is left alone.
func pinoDroppedError(reference *ast.Node, context stackSearchContext) *ast.Node {
	value := loggedArgumentOf(reference, context.checker)
	call := tsx.Parent(value)
	if !ast.IsCallExpression(call) {
		return nil
	}
	arguments := tsx.Arguments(call)
	argumentIndex := slices.IndexFunc(arguments, func(argument *ast.Node) bool {
		return tsx.Unreparse(argument) == value
	})
	if argumentIndex < 1 {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !failureLogMethods(callee.Name().Text()) {
		return nil
	}
	if !isStringMessage(arguments[0], context.checker) {
		return nil
	}
	library, _ := loggerconfig.LoggerLibraryOf(callee, context.checker)
	if library != "pino" || loggerconfig.CreatedWithOption(tsx.Unreparse(callee.Expression()), "hooks", context.checker) {
		return nil
	}
	if hasInterpolatedStack(arguments, context) {
		return nil
	}
	return call
}

func checkPinoArgumentOrder(clause *ast.Node, context *rule.Context, file string, findings *[]*rule.Finding) {
	if context.Checker == nil {
		return
	}
	caught := caughtError(clause, context.Checker)
	if caught == nil {
		return
	}
	search := stackSearchContext{caught: caught, clause: clause, checker: context.Checker}
	var dropped *ast.Node
	block := clause.AsCatchClause().Block
	relmisc.WalkNodes(block, func(node *ast.Node) bool {
		if dropped == nil && readsCaughtError(node, caught, clause, context.Checker) {
			dropped = pinoDroppedError(node, search)
		}
		return false
	}, nil)
	if dropped == nil || exitsOrThrows(block, context, dropped) {
		return
	}
	*findings = append(*findings, coreresource.FindingAt(context.File, file, dropped, "error-logged-without-stack",
		"pino uses arguments after a string message only as values for its format placeholders, which drop "+caught.name+" or turn it into text, so its stack is lost from this log line. Pass the error first: `logger.error({ err: "+caught.name+" }, '...')`."))
}

// Without a checker, names stand for their globals and catch-variable references are matched by name.
func CheckErrorValues(context *rule.Context, file string, supportsErrorOptions bool, withProgram bool) []*rule.Finding {
	if coreresource.IsIgnoredSource(context.FS(), context.File, file) || looseFolder.Test(system.NormalizeSlashes(file)) {
		return []*rule.Finding{}
	}
	// Keep escaped keywords on the normal path for parser recovery.
	if !strings.Contains(context.Text, "catch") && !strings.Contains(context.Text, "throw") && !strings.Contains(context.Text, "\\") {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	fallbackByCatch := make(map[*ast.Node]bool)
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if ast.IsCatchClause(node) {
			if rethrow := checkRethrowWithoutCause(node, context, file, supportsErrorOptions); rethrow != nil {
				findings = append(findings, rethrow)
			}
			checkLoggedWithoutStack(node, context, file, &findings)
			checkPinoArgumentOrder(node, context, file, &findings)
		} else if ast.IsThrowStatement(node) {
			checkThrowNonError(node, throwCheck{context, file, withProgram, fallbackByCatch, &findings})
		}
		return false
	}, nil)
	return findings
}

// throwStringPlanObject is the plan under the keys the TypeScript's throwStringPlan has, which Node reads after the
// plan crosses the process boundary as JSON.
func throwStringPlanObject(plan *coreresource2.ThrowStringPlanValue) *rule.Object {
	snapshot := rule.NewObject()
	files := plan.Snapshot.Files
	if files == nil {
		files = []string{}
	}
	snapshot.Set("files", files)
	snapshot.Set("hash", plan.Snapshot.Hash)
	if plan.Snapshot.Membership != nil {
		snapshot.Set("membership", rule.NewObject().
			Set("root", plan.Snapshot.Membership.Root).
			Set("hash", plan.Snapshot.Membership.Hash))
	}
	return rule.NewObject().
		Set("source", rule.NewObject().Set("text", plan.Source.Text).Set("fileName", plan.Source.FileName)).
		Set("snapshot", snapshot).
		Set("edit", rule.NewObject().Set("start", plan.Edit.Start).Set("end", plan.Edit.End).Set("text", plan.Edit.Text))
}

package requestnode2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxTupleFields = 8
const untypedFlags = checker.TypeFlagsAny | checker.TypeFlagsUnknown
const jsonScalarFlags = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike | checker.TypeFlagsNull | checker.TypeFlagsUndefined

func isJsonScalar(valueType *checker.Type) bool {
	if valueType.IsUnion() {
		members := valueType.Types()
		for _, member := range members {
			if !isJsonScalar(member) {
				return false
			}
		}
		return len(members) > 0
	}
	return valueType.Flags()&jsonScalarFlags != 0
}

func returnsSortedMapItem(call, loop *ast.Node) bool {
	arguments := tsx.Arguments(loop)
	if len(arguments) == 0 {
		return false
	}
	callback := tsx.Unreparse(arguments[0])
	if !ast.IsArrowFunction(callback) || sharedmisc.UnwrapExpression(callback.Body()) != call {
		return false
	}
	sort := tsx.Parent(loop)
	if !ast.IsPropertyAccessExpression(sort) || tsx.Unreparse(sort.Expression()) != loop || sort.Name().Text() != "sort" {
		return false
	}
	parent := tsx.Parent(sort)
	return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == sort && len(tsx.Arguments(parent)) == 0
}

func isOuterParameter(receiver, loop *ast.Node, typeChecker *checker.Checker) bool {
	symbol := requestsql.ValueSymbol(receiver, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	parameter := symbol.ValueDeclaration
	if ast.IsBindingElement(parameter) && ast.IsObjectBindingPattern(tsx.Parent(parameter)) {
		parameter = tsx.Parent(tsx.Parent(parameter))
	}
	return ast.IsParameterDeclaration(parameter) && parameter.Pos() < loop.Pos()
}

// An untyped map can support contextual advice. Other unsupported calls keep the ordinary warning.
func sortedMapUsesStandardArray(call, loop *ast.Node, typeChecker *checker.Checker) (standard, ok bool) {
	if !ast.IsCallExpression(loop) {
		return false, false
	}
	callee := tsx.Unreparse(loop.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "map" || !returnsSortedMapItem(call, loop) {
		return false, false
	}
	owner, _ := collections.StandardInterface(loop, typeChecker)
	if owner == "Array" || owner == "ReadonlyArray" {
		return true, true
	}
	return false, owner == "" && typeChecker.GetTypeAtLocation(tsx.Unreparse(callee.Expression())).Flags()&untypedFlags != 0
}

// Fixed tuples returned from a sorted map commonly encode each item's identity.
func sortedTupleOutput(call, value, loop *ast.Node, typeChecker *checker.Checker) string {
	tuple := sharedmisc.UnwrapExpression(value)
	if !ast.IsArrayLiteralExpression(tuple) || len(tuple.Elements()) > maxTupleFields || len(tsx.Arguments(call)) != 1 {
		return ""
	}
	standardArray, ok := sortedMapUsesStandardArray(call, loop, typeChecker)
	if !ok {
		return ""
	}
	itemFields, outerFields := 0, 0
	needsReview := !standardArray
	for _, component := range tuple.Elements() {
		field := sharedmisc.UnwrapExpression(component)
		if ast.IsBinaryExpression(field) {
			binary := field.AsBinaryExpression()
			if binary.OperatorToken.Kind == ast.KindQuestionQuestionToken && tsx.Unreparse(binary.Right).Kind == ast.KindNullKeyword {
				field = sharedmisc.UnwrapExpression(binary.Left)
			}
		}
		if requestwebhook.IsLiteralScalar(field) {
			continue
		}
		if !ast.IsPropertyAccessExpression(field) || !ast.IsIdentifier(tsx.Unreparse(field.Expression())) {
			return ""
		}
		itemField := requestwebhook.IsDirectIterationValue(field, loop, typeChecker, nil)
		if itemField {
			itemFields++
		}
		fieldType := typeChecker.GetTypeAtLocation(field)
		if !isJsonScalar(fieldType) {
			if fieldType.Flags()&untypedFlags == 0 {
				return ""
			}
			needsReview = true
		}
		if itemField {
			continue
		}
		if !isOuterParameter(tsx.Unreparse(field.Expression()), loop, typeChecker) {
			return ""
		}
		outerFields++
		if outerFields > 1 {
			return ""
		}
		needsReview = true
	}
	if itemFields == 0 {
		return ""
	}
	if needsReview {
		return "contextual"
	}
	return "scalar"
}

func isStreamedItemFrame(call, value, loop *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsForOfStatement(loop) || loop.AsForInOrOfStatement().AwaitModifier == nil || len(tsx.Arguments(call)) != 1 {
		return false
	}
	frame := requestwebhook.EnclosingText(call)
	write := tsx.Parent(frame)
	if !ast.IsTemplateExpression(frame) {
		return false
	}
	template := frame.AsTemplateExpression()
	spans := template.TemplateSpans.Nodes
	if template.Head.Text() != "data: " || len(spans) != 1 || spans[0].AsTemplateSpan().Literal.Text() != "\n\n" ||
		!ast.IsCallExpression(write) || len(tsx.Arguments(write)) == 0 || tsx.Unreparse(tsx.Arguments(write)[0]) != frame {
		return false
	}
	callee := tsx.Unreparse(write.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "write" {
		return false
	}
	frameDepth := 0
	return requestwebhook.IsDirectIterationValue(value, loop, typeChecker, &frameDepth)
}

// A `for` initializer and a `for...of` iterable are evaluated once, before the first pass.
func runsOncePerLoop(node, loop *ast.Node) bool {
	var setup *ast.Node
	if ast.IsForStatement(loop) {
		setup = tsx.Unreparse(loop.AsForStatement().Initializer)
	} else if ast.IsForOfStatement(loop) {
		setup = tsx.Unreparse(loop.Expression())
	}
	return setup != nil && node.Pos() >= setup.Pos() && node.End() <= setup.End()
}

func isEscapingThrow(node, loop *ast.Node) bool {
	// A throw ends a synchronous array callback's whole iteration; an async callback only rejects that item.
	if ast.IsCallExpression(loop) && coresyntaxast.IsAsyncFunction(tsx.Unreparse(tsx.Arguments(loop)[0])) {
		return false
	}
	statement := tsx.FindAncestor(node, func(ancestor *ast.Node) bool { return ast.IsThrowStatement(ancestor) || ast.IsFunctionLike(ancestor) })
	if statement == nil || !ast.IsThrowStatement(statement) {
		return false
	}
	for child := statement; tsx.Parent(child) != nil && !ast.IsFunctionLike(child); child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if !ast.IsTryStatement(parent) {
			continue
		}
		enclosingTry := parent.AsTryStatement()
		if (enclosingTry.TryBlock == child && enclosingTry.CatchClause != nil) || (enclosingTry.FinallyBlock != nil && enclosingTry.FinallyBlock != child) {
			return false
		}
	}
	return true
}

// In `for (let attempt = 0; attempt <= max; attempt++)`, code after `if (attempt < max) { ...; continue; }`
// runs only on the last attempt, so it executes once however many retries happen.
func runsOnlyOnFinalAttempt(call, loop *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsForStatement(loop) || loop.AsForStatement().Condition == nil {
		return false
	}
	condition := sharedmisc.UnwrapExpression(loop.AsForStatement().Condition)
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	comparison := condition.AsBinaryExpression()
	counter := tsx.Unreparse(comparison.Left)
	if comparison.OperatorToken.Kind != ast.KindLessThanEqualsToken || !ast.IsIdentifier(counter) {
		return false
	}
	limit := sharedmisc.UnwrapExpression(comparison.Right)
	if !ast.IsNumericLiteral(limit) && !(ast.IsIdentifier(limit) && sharedmisc.ConstInitializer(limit, typeChecker) != nil) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(counter, loop.AsForStatement().Statement, typeChecker) {
		if ast.IsAssignmentTarget(sharedmisc.OutermostExpression(reference)) {
			return false
		}
	}
	isRetryGuard := func(statement *ast.Node) bool {
		if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
			return false
		}
		test := sharedmisc.UnwrapExpression(statement.Expression())
		if !ast.IsBinaryExpression(test) {
			return false
		}
		guard := test.AsBinaryExpression()
		left := tsx.Unreparse(guard.Left)
		file := ast.GetSourceFileOfNode(statement)
		if guard.OperatorToken.Kind != ast.KindLessThanToken || !ast.IsIdentifier(left) ||
			requestsql.ValueSymbol(left, typeChecker) != requestsql.ValueSymbol(counter, typeChecker) ||
			tsx.Text(file, tsx.Unreparse(guard.Right)) != tsx.Text(file, tsx.Unreparse(comparison.Right)) {
			return false
		}
		taken := statement.AsIfStatement().ThenStatement
		if ast.IsBlock(taken) {
			statements := tsx.Statements(taken)
			if len(statements) == 0 {
				return false
			}
			taken = statements[len(statements)-1]
		}
		return ast.IsContinueStatement(taken) && taken.AsContinueStatement().Label == nil
	}
	for child := call; tsx.Parent(child) != nil && child != loop; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if ast.IsFunctionLike(parent) {
			return false
		}
		if !ast.IsBlock(parent) {
			continue
		}
		statements := tsx.Statements(parent)
		index := slices.Index(statements, child)
		if index > 0 && slices.ContainsFunc(statements[:index], isRetryGuard) {
			return true
		}
	}
	return false
}

func continuesLoop(node *ast.Node) bool {
	if ast.IsContinueStatement(node) {
		return true
	}
	if ast.IsFunctionLike(node) {
		return false
	}
	return tsx.ForEachChildUntil(node, continuesLoop)
}

// A catch block that always returns or throws ends the loop, so its work happens once.
func inLoopEndingCatch(call, loop *ast.Node) bool {
	if ast.IsCallExpression(loop) {
		return false
	}
	clause := tsx.FindAncestor(call, func(node *ast.Node) bool { return node == loop || ast.IsFunctionLike(node) || ast.IsCatchClause(node) })
	if clause == nil || !ast.IsCatchClause(clause) {
		return false
	}
	block := clause.AsCatchClause().Block
	statements := tsx.Statements(block)
	if len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	return (ast.IsReturnStatement(last) || ast.IsThrowStatement(last)) && !continuesLoop(block)
}

const maxTinyLiteralNodes = 8

// A fixed literal of a few scalars costs almost nothing to serialize, even though it could be hoisted.
func isTinyConstantLiteral(value *ast.Node) bool {
	nodes := 0
	var constant func(*ast.Node) bool
	constant = func(expression *ast.Node) bool {
		literal := sharedmisc.UnwrapExpression(expression)
		nodes++
		if nodes > maxTinyLiteralNodes {
			return false
		}
		if requestwebhook.IsLiteralScalar(literal) {
			return true
		}
		if ast.IsArrayLiteralExpression(literal) {
			for _, element := range literal.Elements() {
				if !constant(element) {
					return false
				}
			}
			return true
		}
		if !ast.IsObjectLiteralExpression(literal) {
			return false
		}
		for _, property := range literal.Properties() {
			if !ast.IsPropertyAssignment(property) {
				return false
			}
			if _, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); !ok || !constant(property.Initializer()) {
				return false
			}
		}
		return true
	}
	literal := sharedmisc.UnwrapExpression(value)
	return (ast.IsArrayLiteralExpression(literal) || ast.IsObjectLiteralExpression(literal)) && constant(literal)
}

func diagnosticPrecedesEscapingThrow(call, loop *ast.Node, typeChecker *checker.Checker) bool {
	diagnostic := requestwebhook.ConsoleDiagnosticCall(call, typeChecker)
	if diagnostic == nil {
		return false
	}
	statement := tsx.Parent(diagnostic)
	if !ast.IsExpressionStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	next := slices.Index(siblings, statement) + 1
	return next < len(siblings) && ast.IsThrowStatement(siblings[next]) && isEscapingThrow(siblings[next], loop)
}

func isJsonEquality(call *ast.Node) bool {
	parent := tsx.Parent(requestwebhook.EnclosingText(call))
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	switch parent.AsBinaryExpression().OperatorToken.Kind {
	case ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsEqualsToken, ast.KindEqualsEqualsToken, ast.KindExclamationEqualsToken:
		return true
	}
	return false
}

var migrationDirectory = jsre.MustCompile(`(?:^|[/\\])migrations?[/\\]`, "i")

// A migration may append a new entry to a decoded row column before storing it,
// sometimes via a packing helper. A shared spread can still be expensive.
func spreadsRowColumn(value, call, loop *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) && len(tsx.Arguments(value)) == 1 {
		value = sharedmisc.UnwrapExpression(tsx.Arguments(value)[0])
	}
	if ast.IsIdentifier(value) {
		value = requestsql.ConstSource(value, typeChecker)
	}
	if value == nil || !ast.IsArrayLiteralExpression(value) {
		return false
	}
	spread := false
	for _, element := range value.Elements() {
		if !ast.IsSpreadElement(element) {
			continue
		}
		if !requestwebhook.DependsOnIteration(element.Expression(), call, loop, typeChecker, requestwebhook.EvidenceKindMigration) {
			return false
		}
		spread = true
	}
	return spread
}

// An update can serialize a fresh row-local accumulator whose mutations defeat
// immutable alias tracing. Keep shared values and constants at default priority.
func migrationRecord(fileSystem vfs.FS, call, value, loop *ast.Node, typeChecker *checker.Checker) bool {
	if len(tsx.Arguments(call)) != 1 {
		return false
	}
	parent := tsx.Parent(call)
	if ast.IsCallExpression(parent) && requestsql.IsGlobalMethodCall(parent, "Buffer", "from", typeChecker) &&
		len(tsx.Arguments(parent)) > 0 && tsx.Arguments(parent)[0] == call {
		parent = tsx.Parent(parent)
	}
	property := ast.IsPropertyAssignment(parent)
	if !property && !(ast.IsArrayLiteralExpression(parent) && ast.IsCallExpression(tsx.Parent(parent))) {
		return false
	}
	if !migrationDirectory.Test(requestnode.RelativeToProject(fileSystem, ast.GetSourceFileOfNode(call).FileName(), true)) {
		return false
	}
	if spreadsRowColumn(value, call, loop, typeChecker) {
		return true
	}
	if !property || !ast.IsIdentifier(value) {
		return false
	}
	symbol := requestsql.ValueSymbol(value, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	binding := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(binding) || tsx.FindAncestor(binding, func(node *ast.Node) bool { return node == loop }) == nil {
		return false
	}
	body := loop
	if ast.IsCallExpression(loop) {
		body = tsx.Unreparse(tsx.Arguments(loop)[0])
	}
	readsRow := func(input *ast.Node) bool {
		return requestsql.ContainsMatchingNode(input, func(node *ast.Node) bool {
			return ast.IsIdentifier(node) && requestwebhook.DependsOnIteration(node, call, loop, typeChecker, requestwebhook.EvidenceKindOutput)
		}, true)
	}
	assignedFromRow := func(target *ast.Node) bool {
		symbol := requestsql.ValueSymbol(target, typeChecker)
		if symbol == nil {
			return false
		}
		assigned := false
		unrelated := requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
			if node.End() > call.Pos() || !ast.IsBinaryExpression(node) {
				return false
			}
			binary := node.AsBinaryExpression()
			left := tsx.Unreparse(binary.Left)
			if binary.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(left) || requestsql.ValueSymbol(left, typeChecker) != symbol {
				return false
			}
			right := tsx.Unreparse(binary.Right)
			if requestwebhook.IsCheapFallback(right) {
				return false
			}
			assigned = true
			return !readsRow(right)
		}, true)
		return assigned && !unrelated
	}
	source := tsx.Unreparse(binding.Initializer())
	if source == nil {
		return assignedFromRow(value)
	}
	if ast.IsCallExpression(source) {
		callee := tsx.Unreparse(source.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "reduce" {
			input := tsx.Unreparse(callee.Expression())
			if !ast.IsCallExpression(input) || !requestsql.IsGlobalMethodCall(input, "Object", "keys", typeChecker) || len(tsx.Arguments(input)) != 1 {
				return false
			}
			argument := tsx.Unreparse(tsx.Arguments(input)[0])
			return ast.IsIdentifier(argument) && assignedFromRow(argument)
		}
	}
	if !ast.IsArrayLiteralExpression(source) || len(source.Elements()) != 0 {
		return false
	}
	return requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
		if node.End() > call.Pos() || !ast.IsCallExpression(node) {
			return false
		}
		callee := tsx.Unreparse(node.Expression())
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "push" {
			return false
		}
		receiver := tsx.Unreparse(callee.Expression())
		if !ast.IsIdentifier(receiver) {
			return false
		}
		receiverSymbol := requestsql.ValueSymbol(receiver, typeChecker)
		if receiverSymbol == nil || receiverSymbol.ValueDeclaration != binding {
			return false
		}
		for _, argument := range tsx.Arguments(node) {
			if readsRow(tsx.Unreparse(argument)) {
				return true
			}
		}
		inner := requestsql.EnclosingLoop(node)
		return inner != nil && inner != loop && ast.IsForOfStatement(inner) &&
			requestwebhook.DependsOnIteration(tsx.Unreparse(inner.Expression()), call, loop, typeChecker, requestwebhook.EvidenceKindMigration)
	}, true)
}

func encodesField(call, value, loop *ast.Node, typeChecker *checker.Checker) bool {
	assignment := tsx.Parent(call)
	if !ast.IsBinaryExpression(assignment) {
		return false
	}
	binary := assignment.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken || tsx.Unreparse(binary.Right) != call {
		return false
	}
	left := tsx.Unreparse(binary.Left)
	if ast.IsElementAccessExpression(left) &&
		requestwebhook.IsDirectIterationValue(tsx.Unreparse(left.AsElementAccessExpression().ArgumentExpression), loop, typeChecker, nil) &&
		requestwebhook.DependsOnIteration(value, call, loop, typeChecker, requestwebhook.EvidenceKindContext) {
		return true
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := requestsql.ValueSymbol(value, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil ||
		tsx.FindAncestor(declaration, func(node *ast.Node) bool { return node == loop }) == nil {
		return false
	}
	// The assignment receiving the serialized text happens after its argument is evaluated.
	for _, reference := range coresyntaxast.ReferencesOf(value, loop, typeChecker) {
		if reference.Pos() >= declaration.End() && reference.End() <= assignment.Pos() && ast.IsAssignmentTarget(sharedmisc.OutermostExpression(reference)) {
			return false
		}
	}
	initial := sharedmisc.UnwrapExpression(declaration.Initializer())
	if ast.IsIdentifier(left) && requestsql.ValueSymbol(left, typeChecker) == symbol {
		return ast.IsElementAccessExpression(initial) && requestwebhook.IsDirectIterationValue(tsx.Unreparse(initial.AsElementAccessExpression().ArgumentExpression), loop, typeChecker, nil)
	}
	if !ast.IsElementAccessExpression(left) || !ast.IsArrayLiteralExpression(initial) {
		return false
	}
	for _, element := range initial.Elements() {
		entry := tsx.Unreparse(element)
		if ast.IsObjectLiteralExpression(entry) && requestwebhook.DependsOnIteration(entry, call, loop, typeChecker, requestwebhook.EvidenceKindOutput) {
			return true
		}
	}
	return false
}

// Composite lookup keys often pair an item identifier with another scalar or a flag.
// Keep full warnings for shared inputs, spreads, and fields of unknown size.
func isItemTuple(value, loop *ast.Node, typeChecker *checker.Checker) bool {
	tuple := sharedmisc.UnwrapExpression(value)
	if !ast.IsArrayLiteralExpression(tuple) || len(tuple.Elements()) > maxTupleFields {
		return false
	}
	hasItem := false
	for _, element := range tuple.Elements() {
		field := sharedmisc.UnwrapExpression(element)
		if requestwebhook.IsLiteralScalar(field) {
			continue
		}
		if ast.IsBinaryExpression(field) {
			comparison := field.AsBinaryExpression()
			operator := comparison.OperatorToken.Kind
			if (!ast.IsRelationalOperator(operator) && !ast.IsEqualityOperator(operator)) ||
				!requestwebhook.IsLiteralScalar(sharedmisc.UnwrapExpression(comparison.Right)) {
				return false
			}
			field = sharedmisc.UnwrapExpression(comparison.Left)
		}
		if !requestwebhook.IsDirectIterationValue(field, loop, typeChecker, nil) || !isJsonScalar(typeChecker.GetTypeAtLocation(field)) {
			return false
		}
		hasItem = true
	}
	return hasItem
}

// A projection of a row's own collection can vary per row. A shared receiver or
// a callback that ignores its input can still repeat the same serialization.
func projectsItemFields(value, loop *ast.Node, typeChecker *checker.Checker) bool {
	projection := sharedmisc.UnwrapExpression(value)
	if !ast.IsCallExpression(projection) || len(tsx.Arguments(projection)) != 1 {
		return false
	}
	member, known := coresyntaxast.MemberAccess(sharedmisc.UnwrapExpression(projection.Expression()))
	if !known || member.Name != "map" || !collections.IsStandardArrayCall(projection, typeChecker) {
		return false
	}
	callback := sharedmisc.UnwrapExpression(tsx.Arguments(projection)[0])
	return ast.IsArrowFunction(callback) && !ast.IsAsyncFunction(callback) && !ast.IsBlock(callback.Body()) &&
		requestwebhook.IsDirectIterationValue(callback.Body(), projection, typeChecker, nil) &&
		requestwebhook.DependsOnIteration(member.Receiver, projection, loop, typeChecker, requestwebhook.EvidenceKindOutput)
}

// Each shorthand field must come from a const destructuring of this item.
// A default expression or a mixed-in accumulator could reference shared data.
func destructuredItemRecord(value, loop *ast.Node, typeChecker *checker.Checker) bool {
	record := sharedmisc.UnwrapExpression(value)
	if !ast.IsObjectLiteralExpression(record) || len(record.Properties()) == 0 {
		return false
	}
	for _, property := range record.Properties() {
		if !ast.IsShorthandPropertyAssignment(property) || property.Name().Text() == "toJSON" || property.Name().Text() == "__proto__" {
			return false
		}
		field := property.Name()
		for depth := 0; !requestwebhook.IsDirectIterationValue(field, loop, typeChecker, nil); depth++ {
			if depth >= requestsql.MAX_SOURCE_DEPTH || !ast.IsIdentifier(field) {
				return false
			}
			symbol := requestsql.ValueSymbol(field, typeChecker)
			if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsBindingElement(symbol.ValueDeclaration) ||
				symbol.ValueDeclaration.Initializer() != nil {
				return false
			}
			field = requestsql.ConstSource(field, typeChecker)
			if field == nil || !(ast.IsIdentifier(field) || ast.IsPropertyAccessExpression(field) || ast.IsElementAccessExpression(field)) {
				return false
			}
		}
	}
	return true
}

var jsonEncodingOutput = jsre.MustCompile(`^(?:fsWriteFile|writeFile(?:Sync)?|\$executeRawUnsafe|btoa)$`, "")
var jsonEncodingHash = jsre.MustCompile(`hash|digest|checksum`, "i")

// Hoisting the serialization would reuse the first item's data. Keep the cost
// visible for large payloads and preserve warnings for composite JSON clones or a custom
// replacer, which may do substantial work even on small records.
func itemEncoding(call, value, loop *ast.Node, typeChecker *checker.Checker) bool {
	if requestwebhook.IsDirectIterationValue(value, loop, typeChecker, nil) {
		return true
	}
	parent := tsx.Parent(sharedmisc.OutermostExpression(call))
	if ast.IsCallExpression(parent) && requestsql.IsGlobalMethodCall(parent, "JSON", "parse", typeChecker) {
		return false
	}
	if encodesField(call, value, loop, typeChecker) ||
		isItemTuple(value, loop, typeChecker) || projectsItemFields(value, loop, typeChecker) ||
		destructuredItemRecord(value, loop, typeChecker) {
		return true
	}
	if !requestwebhook.DependsOnIteration(value, call, loop, typeChecker, requestwebhook.EvidenceKindOutput) {
		return false
	}
	if ast.IsPropertyAssignment(parent) || ast.IsTemplateSpan(parent) || ast.IsConditionalExpression(parent) {
		return true
	}
	if !ast.IsCallExpression(parent) {
		return false
	}
	callee := tsx.Unreparse(parent.Expression())
	var name string
	if ast.IsIdentifier(callee) {
		name = callee.Text()
	} else {
		name, _ = coresyntaxast.StaticMemberName(callee)
	}
	return name != "" && (jsonEncodingOutput.Test(name) || jsonEncodingHash.Test(name))
}

func hasJsonReplacer(argument *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if coresyntaxast.StaticNullish(value, typeChecker) {
		return false
	}
	if !ast.IsIdentifier(value) || depth >= requestsql.MAX_SOURCE_DEPTH {
		return true
	}
	initial := sharedmisc.ConstInitializer(value, typeChecker)
	return initial == nil || hasJsonReplacer(initial, typeChecker, depth+1)
}

// An exit following the encoding can limit it to a single iteration, even
// when other paths through the loop continue without serializing anything.
func serializationEndsLoop(value, loop *ast.Node) bool {
	for node := value; node != nil && node != loop; node = tsx.Parent(node) {
		if ast.IsReturnStatement(node) {
			return true
		}
		block := tsx.Parent(node)
		if !ast.IsBlock(block) && !ast.IsCaseClause(block) && !ast.IsDefaultClause(block) {
			continue
		}
		for _, statement := range tsx.Statements(block) {
			if statement.End() <= node.End() {
				continue
			}
			if ast.IsReturnStatement(statement) || ast.IsBreakStatement(statement) && collections.BreaksOutOf(statement, loop) ||
				ast.IsThrowStatement(statement) && isEscapingThrow(statement, loop) {
				return true
			}
			if continuesLoop(statement) {
				return false
			}
		}
	}
	return false
}

// A const binding alone does not make an array immutable. Require a private
// module literal whose only readers are plain JSON.stringify calls.
func repeatedLiteralList(value, loop *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsForOfStatement(loop) || !ast.IsIdentifier(value) {
		return false
	}
	symbol := requestsql.ValueSymbol(value, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	binding := symbol.ValueDeclaration
	file := ast.GetSourceFileOfNode(value)
	if file.ExternalModuleIndicator == nil || !ast.IsVariableDeclaration(binding) || !ast.IsIdentifier(binding.Name()) ||
		binding.Parent.Flags&ast.NodeFlagsConst == 0 || binding.Parent.Parent.Parent != file.AsNode() ||
		ast.GetCombinedModifierFlags(binding)&ast.ModifierFlagsExport != 0 || binding.Initializer() == nil {
		return false
	}
	list := sharedmisc.UnwrapExpression(binding.Initializer())
	if !ast.IsArrayLiteralExpression(list) || len(list.Elements()) <= collections.SmallLiteralLimit {
		return false
	}
	for _, element := range list.Elements() {
		if !requestwebhook.IsLiteralScalar(element) {
			return false
		}
	}
	records := loop.AsForInOrOfStatement().Expression
	if !ast.IsIdentifier(records) || !collections.IsArrayType(typeChecker.GetTypeAtLocation(records), typeChecker) {
		return false
	}
	rows := requestsql.ValueSymbol(records, typeChecker)
	if rows == nil || rows.ValueDeclaration == nil || !ast.IsParameterDeclaration(rows.ValueDeclaration) ||
		rows.ValueDeclaration.Initializer() != nil || rows.ValueDeclaration.Parent.Body() == nil ||
		collections.MayChange(rows, rows.ValueDeclaration.Parent.Body(), typeChecker) {
		return false
	}
	references := coresyntaxast.ReferencesOf(binding.Name(), file.AsNode(), typeChecker)
	for _, reference := range references {
		call := tsx.Parent(reference)
		if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 || tsx.Arguments(call)[0] != reference ||
			!requestsql.IsGlobalMethodCall(call, "JSON", "stringify", typeChecker) {
			return false
		}
		global := sharedmisc.UnwrapExpression(sharedmisc.UnwrapExpression(call.Expression()).Expression())
		json := typeChecker.GetSymbolAtLocation(global)
		if json == nil || collections.MayChange(json, file.AsNode(), typeChecker) {
			return false
		}
	}
	return slices.Contains(references, value) && collections.FindRepeatOwner(value, typeChecker) == loop &&
		!serializationEndsLoop(value, loop)
}

func checkJsonStringifyInLoop(call *ast.Node, context *rule.Context, checks *phase5ChecksForFile) {
	const ruleID = "json-stringify-in-loop"
	typeChecker := context.Checker
	proofOnly := context.Scan.ProofOnly(ruleID)
	arguments := tsx.Arguments(call)
	if proofOnly && (checks.cliReason != "" || len(arguments) != 1 || !ast.IsIdentifier(arguments[0])) {
		return
	}
	if !requestsql.IsGlobalMethodCall(call, "JSON", "stringify", typeChecker) {
		return
	}
	loop := requestsql.EnclosingLoop(call)
	for loop != nil && runsOncePerLoop(call, loop) {
		loop = requestsql.EnclosingLoop(loop)
	}
	if loop == nil || isEscapingThrow(call, loop) || diagnosticPrecedesEscapingThrow(call, loop, typeChecker) {
		return
	}
	if runsOnlyOnFinalAttempt(call, loop, typeChecker) || inLoopEndingCatch(call, loop) {
		return
	}
	cliReason := checks.runtimeReason(context)
	if cliReason == "" && len(arguments) == 1 && repeatedLiteralList(arguments[0], loop, typeChecker) &&
		!requestnode.IsSeedSource(context.FS(), ast.GetSourceFileOfNode(call).FileName()) {
		details := rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.RepeatedLiteralList)
		context.Report(call, ruleID, "Serialize this unchanged array once before the loop and reuse the JSON string.", "", details)
		return
	}
	if proofOnly {
		return
	}
	var value *ast.Node
	if len(arguments) > 0 {
		value = tsx.Unreparse(arguments[0])
	}
	hasReplacer := len(arguments) > 1 && hasJsonReplacer(tsx.Unreparse(arguments[1]), typeChecker, 0)
	if value != nil {
		if isStreamedItemFrame(call, value, loop, typeChecker) {
			return
		}
		if ((!hasReplacer && requestwebhook.IsPerItemOutput(call, loop, typeChecker, func() bool {
			return requestwebhook.IsDirectIterationValue(value, loop, typeChecker, nil)
		})) || isJsonEquality(call)) && requestwebhook.DependsOnIteration(value, call, loop, typeChecker, requestwebhook.EvidenceKindOutput) {
			return
		}
		switch sortedTupleOutput(call, value, loop, typeChecker) {
		case "scalar":
			return
		case "contextual":
			context.Report(call, ruleID,
				"Each item is serialized into its own fixed-length tuple before sorting. Check whether its fields are small scalar values.",
				"The tuple contains item fields alongside an outer value or a value whose type could not be verified.", nil)
			return
		}
		if migrationRecord(context.FS(), call, value, loop, typeChecker) {
			context.Report(call, ruleID,
				"A migration serializes a local value into an output record. Check whether the payload varies by row before moving serialization outside the loop.",
				"The payload is assembled within a migration loop. Measure backfill cost for large tables.", nil)
			return
		}
		if !hasReplacer && itemEncoding(call, value, loop, typeChecker) {
			context.Report(call, ruleID,
				"The serialized value depends on the current item. For large payloads, measure encoding cost and avoid serializing the same item twice.",
				"Each iteration can produce a different JSON value. Moving serialization outside the loop may change the output.", nil)
			return
		}
		if !hasReplacer && isTinyConstantLiteral(value) {
			context.Report(call, ruleID,
				"JSON.stringify serializes the same small literal on every pass. Move it into a constant outside the loop if the loop is hot.",
				"The serialized value is a fixed literal of a few scalars, so each pass costs very little.", nil)
			return
		}
	}
	message := "JSON.stringify runs inside a loop; serialize once outside the loop or stream the output."
	if hasReplacer {
		message = "JSON.stringify uses a replacer inside a loop. Measure the cost of applying it to each item and avoid repeating work that does not depend on the item."
	}
	if cliReason == "" && requestnode.IsSeedSource(context.FS(), ast.GetSourceFileOfNode(call).FileName()) {
		cliReason = requestnode.SEED_REASON
	}
	context.Report(call, ruleID, message, cliReason, nil)
}

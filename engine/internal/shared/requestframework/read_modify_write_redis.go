// Redis read-modify-write evidence, including transaction execution, WATCH and stable key identity.
package requestframework

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The tables below are read-only after initialisation.
var redisPackages = []string{"ioredis", "redis", "@redis/client"}

// redisWrite is the read command of a write command, with the number of leading key arguments both take.
type redisWrite struct {
	read     string
	keyCount int
}

var redisWrites = map[string]redisWrite{
	"set":  {read: "get", keyCount: 1},
	"hset": {read: "hget", keyCount: 2},
}

// Commands that queue the writes after them; without WATCH the queued write still uses the stale read.
var redisQueues = map[string]bool{"multi": true, "pipeline": true}
var numberParsers = map[string]bool{"Number": true, "parseInt": true, "parseFloat": true}
var stringConverters = map[string]bool{"String": true}

// calledName returns "" where the TS returns undefined.
func calledName(call *ast.Node) string {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	return ""
}

// `Number(v)`, `parseInt(v ?? '0', 10)` or `+v`: the variable a numeric conversion parses, or the read
// itself in `Number(await redis.get(key))`. The result is an Identifier or a CallExpression, nil where the TS
// returns undefined.
func parsedValue(expression *ast.Node) *ast.Node {
	value := callsyntax.SkipOuterExpressions(expression)
	var parsed *ast.Node
	if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindPlusToken {
		parsed = value.AsPrefixUnaryExpression().Operand
	} else if ast.IsCallExpression(value) && numberParsers[calledName(value)] {
		if arguments := value.Arguments(); len(arguments) > 0 {
			parsed = arguments[0]
		}
	}
	if parsed == nil {
		return nil
	}
	parsed = callsyntax.SkipOuterExpressions(parsed)
	if ast.IsBinaryExpression(parsed) &&
		(parsed.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken ||
			parsed.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken) {
		parsed = callsyntax.SkipOuterExpressions(parsed.AsBinaryExpression().Left)
	}
	if ast.IsIdentifier(parsed) {
		return parsed
	}
	var read *ast.Node
	if ast.IsAwaitExpression(parsed) {
		read = callsyntax.SkipOuterExpressions(parsed.Expression())
	}
	if read != nil && ast.IsCallExpression(read) {
		return read
	}
	return nil
}

// `String(n)` and `n.toString()` only format the number written.
func unwrapStringConversion(expression *ast.Node) *ast.Node {
	value := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsCallExpression(value) {
		return value
	}
	if stringConverters[calledName(value)] && len(value.Arguments()) > 0 {
		return callsyntax.SkipOuterExpressions(value.Arguments()[0])
	}
	callee := PropertyAccessCallee(value)
	if callee != nil && callee.Name().Text() == "toString" && len(value.Arguments()) == 0 {
		return callsyntax.SkipOuterExpressions(callee.Expression())
	}
	return value
}

// A key with a call in it (`nextKey()`) may differ between the read and the write.
func containsCall(node *ast.Node) bool {
	return ast.IsCallExpression(node) || tsx.ForEachChildUntil(node, containsCall)
}

func isAssignmentTo(node *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	var target *ast.Node
	if ast.IsBinaryExpression(node) &&
		node.AsBinaryExpression().OperatorToken.Kind >= ast.KindFirstAssignment &&
		node.AsBinaryExpression().OperatorToken.Kind <= ast.KindLastAssignment {
		target = node.AsBinaryExpression().Left
	} else if ast.IsPrefixUnaryExpression(node) &&
		(node.AsPrefixUnaryExpression().Operator == ast.KindPlusPlusToken || node.AsPrefixUnaryExpression().Operator == ast.KindMinusMinusToken) {
		target = node.AsPrefixUnaryExpression().Operand
	} else if ast.IsPostfixUnaryExpression(node) &&
		(node.AsPostfixUnaryExpression().Operator == ast.KindPlusPlusToken || node.AsPostfixUnaryExpression().Operator == ast.KindMinusMinusToken) {
		target = node.AsPostfixUnaryExpression().Operand
	}
	return target != nil && ast.IsIdentifier(target) && typeChecker.GetSymbolAtLocation(target) == symbol
}

func isAssignedIn(node *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	return isAssignmentTo(node, symbol, typeChecker) ||
		// `[key] = next` and `({ key } = next)` rebind without an assignment whose target is the name itself.
		(ast.IsIdentifier(node) && ast.IsAssignmentTarget(node) && sharedmisc.SymbolOf(node, typeChecker) == symbol) ||
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return isAssignedIn(child, symbol, typeChecker) })
}

// A `const` or a parameter the function never reassigns names the same value at the read and the
// write; a `let` such as `key = 'snapshot'` in between may not.
func isStableBinding(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	// A destructured element is as stable as the declaration or parameter it reads from.
	for ast.IsBindingElement(declaration) {
		declaration = declaration.Parent.Parent
	}
	if ast.IsVariableDeclaration(declaration) {
		return ast.IsVariableDeclarationList(declaration.Parent) && declaration.Parent.Flags&ast.NodeFlagsConst != 0
	}
	if !ast.IsParameterDeclaration(declaration) {
		return false
	}
	return !isAssignedIn(declaration.Parent, symbol, typeChecker)
}

// Every variable in the key (`points:${userId}`) is stable; property names (`config.prefix`) are not
// variables.
func hasStableBindings(key *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(key) {
		return isStableBinding(key, typeChecker)
	}
	if ast.IsPropertyAccessExpression(key) {
		return hasStableBindings(key.Expression(), typeChecker)
	}
	return !tsx.ForEachChildUntil(key, func(child *ast.Node) bool { return !hasStableBindings(child, typeChecker) })
}

// The variables an expression reads, in order; property names (`config.prefix`) are not variables. `found` is
// the accumulator the TS threads through its default parameter.
func referencedVariables(node *ast.Node, found []*ast.Node) []*ast.Node {
	if ast.IsIdentifier(node) {
		found = append(found, node)
	} else if ast.IsPropertyAccessExpression(node) {
		found = referencedVariables(node.Expression(), found)
	} else {
		tsx.ForEachChild(node, func(child *ast.Node) { found = referencedVariables(child, found) })
	}
	return found
}

// Same text and every variable resolving to the same declaration, so a shadowing `key` in an inner
// block or a second client named alike does not match.
func sameExpression(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	leftValue := callsyntax.SkipOuterExpressions(left)
	rightValue := callsyntax.SkipOuterExpressions(right)
	if tsx.Text(ast.GetSourceFileOfNode(leftValue), leftValue) != tsx.Text(ast.GetSourceFileOfNode(rightValue), rightValue) {
		return false
	}
	leftVariables := referencedVariables(leftValue, nil)
	rightVariables := referencedVariables(rightValue, nil)
	if len(leftVariables) != len(rightVariables) {
		return false
	}
	for index, variable := range leftVariables {
		symbol := typeChecker.GetSymbolAtLocation(variable)
		if symbol == nil || symbol != typeChecker.GetSymbolAtLocation(rightVariables[index]) {
			return false
		}
	}
	return true
}

func sameKeys(left []*ast.Node, right []*ast.Node, count int, typeChecker *checker.Checker) bool {
	if len(left) < count || len(right) < count {
		return false
	}
	for index := 0; index < count; index++ {
		leftKey := callsyntax.SkipOuterExpressions(left[index])
		if containsCall(leftKey) || !sameExpression(leftKey, right[index], typeChecker) {
			return false
		}
		if !hasStableBindings(leftKey, typeChecker) {
			return false
		}
	}
	return true
}

// A stable object binding does not keep its property values unchanged through WATCH and GET.
func hasImmutableWatchProperties(key *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(key) && !ast.IsElementAccessExpression(key) {
		return !tsx.ForEachChildUntil(key, func(child *ast.Node) bool { return !hasImmutableWatchProperties(child, typeChecker) })
	}
	name, hasName := coresyntaxast.StaticMemberName(key)
	receiver := callsyntax.SkipOuterExpressions(key.Expression())
	var initializer *ast.Node
	if ast.IsIdentifier(receiver) {
		initializer = sharedmisc.ConstInitializer(receiver, typeChecker)
	}
	if !hasName || initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	freeze := PropertyAccessCallee(initializer)
	if freeze == nil || freeze.Name().Text() != "freeze" || !coresyntaxast.IsUnshadowedGlobal(freeze.Expression(), "Object", typeChecker) {
		return false
	}
	var object *ast.Node
	if arguments := initializer.Arguments(); len(arguments) > 0 {
		object = callsyntax.SkipOuterExpressions(arguments[0])
	}
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return false
	}
	property, unknown := coresyntaxast.EffectiveProperty(object, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	return property != nil &&
		!unknown &&
		ast.IsPropertyAssignment(property) &&
		ast.IsStringLiteralLike(callsyntax.SkipOuterExpressions(property.Initializer()))
}

func isRedisCommand(callee *ast.Node, typeChecker *checker.Checker) bool {
	return declaredInMatchingPackage(callee, typeChecker, func(name string) bool {
		for _, candidate := range redisPackages {
			if candidate == name {
				return true
			}
		}
		return false
	})
}

// localFunction returns an ArrowFunction, FunctionExpression or FunctionDeclaration, nil where the TS returns
// undefined.
func localFunction(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	name := callsyntax.SkipOuterExpressions(call.Expression())
	if call.QuestionDotToken() != nil || !ast.IsIdentifier(name) {
		return nil
	}
	initializer := sharedmisc.ConstInitializer(name, typeChecker)
	var symbol *ast.Symbol
	if initializer == nil {
		symbol = typeChecker.GetSymbolAtLocation(name)
	}
	target := initializer
	if target == nil && symbol != nil {
		target = symbol.ValueDeclaration
	}
	if target == nil || ast.GetSourceFileOfNode(target) != ast.GetSourceFileOfNode(call) {
		return nil
	}
	if ast.IsArrowFunction(target) {
		return target
	}
	if ast.IsFunctionExpression(target) && target.BodyData().AsteriskToken == nil {
		return target
	}
	if symbol != nil &&
		ast.IsFunctionDeclaration(target) &&
		target.Body() != nil &&
		target.BodyData().AsteriskToken == nil &&
		!isAssignedIn(tsx.Parent(target), symbol, typeChecker) {
		return target
	}
	return nil
}

func replacesValue(expression *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	value := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsBinaryExpression(value) || value.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken || !isAssignmentTo(value, symbol, typeChecker) {
		return false
	}
	for _, reference := range referencedVariables(value.AsBinaryExpression().Right, nil) {
		if typeChecker.GetSymbolAtLocation(reference) == symbol {
			return false
		}
	}
	return true
}

func definitelyReplaces(statement *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if ast.IsIfStatement(statement) {
		ifStatement := statement.AsIfStatement()
		return ifStatement.ElseStatement != nil &&
			definitelyReplaces(ifStatement.ThenStatement, symbol, typeChecker) &&
			definitelyReplaces(ifStatement.ElseStatement, symbol, typeChecker)
	}
	if ast.IsBlock(statement) && len(tsx.Statements(statement)) == 1 {
		return definitelyReplaces(tsx.Statements(statement)[0], symbol, typeChecker)
	}
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	expression := callsyntax.SkipOuterExpressions(statement.Expression())
	if replacesValue(expression, symbol, typeChecker) {
		return true
	}
	awaited := ast.IsAwaitExpression(expression)
	call := expression
	if awaited {
		call = callsyntax.SkipOuterExpressions(expression.Expression())
	}
	var helper *ast.Node
	if ast.IsCallExpression(call) {
		helper = localFunction(call, typeChecker)
	}
	if helper == nil || helper.Body() == nil {
		return false
	}
	if !awaited && ast.HasSyntacticModifier(helper, ast.ModifierFlagsAsync) {
		return false
	}
	if !ast.IsBlock(helper.Body()) {
		return replacesValue(helper.Body(), symbol, typeChecker)
	}
	statements := tsx.Statements(helper.Body())
	return len(statements) == 1 &&
		ast.IsExpressionStatement(statements[0]) &&
		replacesValue(statements[0].Expression(), symbol, typeChecker)
}

// `const value = await redis.get(key)`, the read the write parsed. The result is a CallExpression, nil where the
// TS returns undefined.
func redisReadOf(variable *ast.Node, typeChecker *checker.Checker) *ast.Node {
	// Only a replacement on the path to this use can exclude the original GET value.
	symbol := typeChecker.GetSymbolAtLocation(variable)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if symbol == nil || declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	if !isStableBinding(variable, typeChecker) {
		block := tsx.FindAncestor(declaration, ast.IsBlock)
		if block == nil || declaration.End() >= variable.Pos() || variable.End() > block.End() {
			return nil
		}
		if replacedOnPath(variable, block, declaration.End(), symbol, typeChecker) {
			return nil
		}
	}
	if declaration.Initializer() == nil {
		return nil
	}
	initializer := callsyntax.SkipOuterExpressions(declaration.Initializer())
	if !ast.IsAwaitExpression(initializer) {
		return nil
	}
	read := callsyntax.SkipOuterExpressions(initializer.Expression())
	if ast.IsCallExpression(read) {
		return read
	}
	return nil
}

// replacedOnPath reports whether a statement between the declaration and the use replaces the value on every path.
func replacedOnPath(variable *ast.Node, block *ast.Node, declarationEnd int, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	for current := variable; current != block && !ast.IsFunctionLike(current); current = tsx.Parent(current) {
		if !ast.IsStatement(current) || !ast.IsBlock(tsx.Parent(current)) {
			continue
		}
		for _, statement := range tsx.Statements(tsx.Parent(current)) {
			if statement.Pos() >= declarationEnd &&
				statement.End() <= current.Pos() &&
				definitelyReplaces(statement, symbol, typeChecker) {
				return true
			}
		}
	}
	return false
}

// Find the Redis client and whether the write is queued by MULTI or a non-transactional pipeline. The result is
// a PropertyAccessExpression, nil where the TS returns undefined.
func redisQueue(receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := callsyntax.SkipOuterExpressions(receiver)
	current := value
	if ast.IsIdentifier(value) {
		current = perfanalysis.InitializerOf(value, typeChecker)
	}
	if current == nil {
		return nil
	}
	for ast.IsCallExpression(current) {
		callee := PropertyAccessCallee(current)
		if callee == nil {
			return nil
		}
		if redisQueues[jskit.ToLowerCase(callee.Name().Text())] && isRedisCommand(callee, typeChecker) {
			return callee
		}
		current = callsyntax.SkipOuterExpressions(callee.Expression())
	}
	return nil
}

func queuedExecution(write *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := write
	for ast.IsPropertyAccessExpression(tsx.Parent(current)) {
		callee := tsx.Parent(current)
		next := tsx.Parent(callee)
		if tsx.Unreparse(callee.Expression()) != current ||
			!ast.IsCallExpression(next) ||
			tsx.Unreparse(next.Expression()) != callee ||
			callee.QuestionDotToken() != nil {
			break
		}
		if jskit.ToLowerCase(callee.Name().Text()) == "exec" && isRedisCommand(callee, typeChecker) {
			return next
		}
		current = next
	}
	return nil
}

func storedExecutions(write *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var executions []*ast.Node
	writeStatement := tsx.FindAncestor(write, ast.IsStatement)
	if writeStatement == nil || !ast.IsBlock(tsx.Parent(writeStatement)) || !isStableBinding(receiver, typeChecker) {
		return executions
	}

	// The queued write can be consumed once on each path. Branches that return or throw do not
	// reach later siblings, and declarations do not execute their callbacks.
	var collect func(statement *ast.Node) bool
	collect = func(statement *ast.Node) bool {
		if ast.IsBlock(statement) {
			for _, nested := range tsx.Statements(statement) {
				if collect(nested) {
					return true
				}
			}
			return false
		}
		if ast.IsIfStatement(statement) {
			ifStatement := statement.AsIfStatement()
			condition := callsyntax.SkipOuterExpressions(ifStatement.Expression)
			if condition.Kind == ast.KindTrueKeyword {
				return collect(ifStatement.ThenStatement)
			}
			if condition.Kind == ast.KindFalseKeyword {
				return ifStatement.ElseStatement != nil && collect(ifStatement.ElseStatement)
			}
			thenStops := collect(ifStatement.ThenStatement)
			elseStops := ifStatement.ElseStatement != nil && collect(ifStatement.ElseStatement)
			return thenStops && elseStops
		}
		if ast.IsThrowStatement(statement) {
			return true
		}
		returns := ast.IsReturnStatement(statement)
		if !returns && !ast.IsExpressionStatement(statement) {
			return false
		}
		if statement.Expression() == nil {
			return returns
		}
		expression := callsyntax.SkipOuterExpressions(statement.Expression())
		if ast.IsAwaitExpression(expression) {
			expression = callsyntax.SkipOuterExpressions(expression.Expression())
		}
		if !ast.IsCallExpression(expression) {
			return returns
		}
		callee := PropertyAccessCallee(expression)
		if callee == nil ||
			jskit.ToLowerCase(callee.Name().Text()) != "exec" ||
			!isRedisCommand(callee, typeChecker) ||
			!sameExpression(callee.Expression(), receiver, typeChecker) {
			return returns
		}
		executions = append(executions, expression)
		return true
	}

	for _, statement := range tsx.Statements(tsx.Parent(writeStatement)) {
		if statement.Pos() >= writeStatement.End() && collect(statement) {
			break
		}
	}
	return executions
}

func clearsClientWatch(callee *ast.Node, client *ast.Node, typeChecker *checker.Checker) bool {
	name := jskit.ToLowerCase(callee.Name().Text())
	if name != "unwatch" && name != "discard" && name != "exec" {
		return false
	}
	queue := redisQueue(callee.Expression(), typeChecker)
	if queue != nil && jskit.ToLowerCase(queue.Name().Text()) == "pipeline" {
		return false
	}
	receiver := callee.Expression()
	if queue != nil {
		receiver = queue.Expression()
	}
	return sameExpression(receiver, client, typeChecker)
}

const maxWatchHelperScans = 256

type watchScan struct {
	client               *ast.Node
	typeChecker          *checker.Checker
	execution            *ast.Node
	followed             map[*ast.Node]bool
	helperClears         map[*ast.Node]bool
	hitCycle             bool
	remainingHelperScans int
	budgetExceeded       bool
	alternatives         []*ast.Node
}

func helperClearsWatch(node *ast.Node, scan *watchScan) bool {
	helper := localFunction(node, scan.typeChecker)
	if helper == nil || helper.Body() == nil {
		return false
	}
	if cached, found := scan.helperClears[helper]; found {
		return cached
	}
	if scan.followed[helper] {
		scan.hitCycle = true
		return false
	}
	if scan.remainingHelperScans <= 0 {
		scan.budgetExceeded = true
		return false
	}
	scan.remainingHelperScans--
	prevHitCycle := scan.hitCycle
	scan.hitCycle = false
	scan.followed[helper] = true
	clears := clearsWatch(helper.Body(), scan)
	delete(scan.followed, helper)
	if clears {
		scan.helperClears[helper] = true
	} else if !scan.hitCycle {
		scan.helperClears[helper] = false
	}
	scan.hitCycle = prevHitCycle || (scan.hitCycle && !clears)
	return clears
}

func clearsWatch(node *ast.Node, scan *watchScan) bool {
	if ast.IsFunctionLike(node) || (len(scan.followed) == 0 && node.Pos() >= scan.execution.End()) {
		return false
	}
	if ast.IsIfStatement(node) && node.Pos() <= scan.execution.Pos() && scan.execution.End() <= node.End() {
		ifStatement := node.AsIfStatement()
		branch := ifStatement.ElseStatement
		if scan.execution.End() <= ifStatement.ThenStatement.End() {
			branch = ifStatement.ThenStatement
		}
		return clearsWatch(ifStatement.Expression, scan) || (branch != nil && clearsWatch(branch, scan))
	}
	// The same write reaches an alternative EXEC only on a separate branch.
	if ast.IsCallExpression(node) && indexOfNode(scan.alternatives, node) < 0 {
		callee := PropertyAccessCallee(node)
		if callee != nil && isRedisCommand(callee, scan.typeChecker) && clearsClientWatch(callee, scan.client, scan.typeChecker) {
			return true
		}
		if helperClearsWatch(node, scan) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return clearsWatch(child, scan) })
}

// watchProtection is the `boolean | 'unknown'` watchesKeys returns.
type watchProtection int

const (
	watchUnprotected watchProtection = iota
	watchProtected
	watchUnknown
)

// A directly awaited WATCH has to cover the read on the same client before MULTI/EXEC.
func watchesKeys(read *ast.Node, execution *ast.Node, client *ast.Node, typeChecker *checker.Checker, alternatives []*ast.Node) watchProtection {
	readStatement := tsx.FindAncestor(read, ast.IsStatement)
	if readStatement == nil {
		return watchUnprotected
	}
	block := tsx.Parent(readStatement)
	if block == nil || !ast.IsBlock(block) {
		return watchUnprotected
	}
	executionStatement := tsx.FindAncestor(execution, func(node *ast.Node) bool {
		return tsx.Parent(node) == block && ast.IsStatement(node)
	})
	if executionStatement == nil {
		return watchUnprotected
	}
	protectedRead := false
	scan := &watchScan{
		client:               client,
		typeChecker:          typeChecker,
		execution:            execution,
		followed:             map[*ast.Node]bool{},
		helperClears:         map[*ast.Node]bool{},
		hitCycle:             false,
		remainingHelperScans: maxWatchHelperScans,
		budgetExceeded:       false,
		alternatives:         alternatives,
	}
	for _, statement := range tsx.Statements(block) {
		if protectedRead && clearsWatch(statement, scan) {
			protectedRead = false
		}
		if statement == executionStatement {
			if protectedRead && scan.budgetExceeded {
				return watchUnknown
			}
			if protectedRead {
				return watchProtected
			}
			return watchUnprotected
		}
		if statement.Pos() >= readStatement.Pos() || !ast.IsExpressionStatement(statement) {
			continue
		}
		awaited := callsyntax.SkipOuterExpressions(statement.Expression())
		if !ast.IsAwaitExpression(awaited) {
			continue
		}
		command := callsyntax.SkipOuterExpressions(awaited.Expression())
		var callee *ast.Node
		if ast.IsCallExpression(command) {
			callee = PropertyAccessCallee(command)
		}
		if callee == nil ||
			jskit.ToLowerCase(callee.Name().Text()) != "watch" ||
			!isRedisCommand(callee, typeChecker) ||
			!sameExpression(callee.Expression(), client, typeChecker) {
			continue
		}
		for _, key := range command.Arguments() {
			if sameKeys([]*ast.Node{key}, read.Arguments(), 1, typeChecker) && hasImmutableWatchProperties(key, typeChecker) {
				protectedRead = true
				break
			}
		}
	}
	return watchUnprotected
}

// IsRedisReadModifyWrite: `redis.set(key, Number(await redis.get(key)) + amount)`: the new value is computed from
// the read.
func IsRedisReadModifyWrite(call *ast.Node, checker *checker.Checker) bool {
	callee := PropertyAccessCallee(call)
	if callee == nil {
		return false
	}
	command, isWrite := redisWrites[jskit.ToLowerCase(callee.Name().Text())]
	if !isWrite || !isRedisCommand(callee, checker) {
		return false
	}
	var value *ast.Node
	if arguments := call.Arguments(); command.keyCount < len(arguments) {
		value = ComputedValue(unwrapStringConversion(ComputedValue(arguments[command.keyCount], checker)), checker)
	}
	if value == nil || !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator != ast.KindPlusToken && operator != ast.KindMinusToken {
		return false
	}
	queue := redisQueue(callee.Expression(), checker)
	receiver := callsyntax.SkipOuterExpressions(callee.Expression())
	client := receiver
	if queue != nil {
		client = queue.Expression()
	}
	var execution *ast.Node
	if queue != nil && !ast.IsIdentifier(receiver) {
		execution = queuedExecution(call, checker)
	}
	var executions []*ast.Node
	if queue != nil && ast.IsIdentifier(receiver) {
		executions = storedExecutions(call, receiver, checker)
	} else if execution != nil {
		executions = []*ast.Node{execution}
	}
	if queue != nil && len(executions) == 0 {
		return false
	}
	transaction := queue != nil && jskit.ToLowerCase(queue.Name().Text()) == "multi"
	for _, operand := range []*ast.Node{binary.Left, binary.Right} {
		// `const current = Number(await redis.get(key))` names the parsed read.
		parsed := parsedValue(ComputedValue(operand, checker))
		var read *ast.Node
		if parsed != nil {
			if ast.IsIdentifier(parsed) {
				read = redisReadOf(parsed, checker)
			} else {
				read = parsed
			}
		}
		var readCallee *ast.Node
		if read != nil {
			readCallee = PropertyAccessCallee(read)
		}
		if read == nil ||
			readCallee == nil ||
			jskit.ToLowerCase(readCallee.Name().Text()) != command.read ||
			!isRedisCommand(readCallee, checker) ||
			!sameExpression(readCallee.Expression(), client, checker) ||
			!sameKeys(read.Arguments(), call.Arguments(), command.keyCount, checker) {
			continue
		}
		if transaction && allExecutionsWatched(read, executions, client, checker) {
			continue
		}
		return true
	}
	return false
}

// allExecutionsWatched is `executions.every((commit) => watchesKeys(read, commit, client, checker, executions) === true)`.
func allExecutionsWatched(read *ast.Node, executions []*ast.Node, client *ast.Node, typeChecker *checker.Checker) bool {
	for _, commit := range executions {
		if watchesKeys(read, commit, client, typeChecker, executions) != watchProtected {
			return false
		}
	}
	return true
}

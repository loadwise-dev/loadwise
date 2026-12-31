// Whether an options argument of a `check-then-update-race` read or write runs it on a transaction
// or holds a pessimistic lock, written inline or held in a variable.
package request

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const lockKey = "lock"

func transactionOptions() []string {
	return []string{"transaction", lockKey, "lockMode"}
}

// These TypeORM modes hold a lock that conflicts with a concurrent value update.
func pessimisticLockModes(mode string) bool {
	switch mode {
	case "pessimistic_read", "pessimistic_write", "pessimistic_partial_write", "pessimistic_write_or_fail", "for_no_key_update":
		return true
	}
	return false
}

type matchesOptionBinding func(node *ast.Node, replacement bool) bool

func isPessimisticType(valueType *checker.Type) bool {
	if valueType.IsUnion() {
		for _, member := range valueType.Types() {
			if !isPessimisticType(member) {
				return false
			}
		}
		return true
	}
	if valueType.Flags()&checker.TypeFlagsStringLiteral == 0 {
		return false
	}
	mode, isString := valueType.AsLiteralType().Value().(string)
	return isString && pessimisticLockModes(mode)
}

func IsPessimisticMode(mode *ast.Node, checker *checker.Checker) bool {
	if mode == nil {
		return false
	}
	value := ast.SkipOuterExpressions(mode, ast.OEKAll)
	if ast.IsStringLiteralLike(value) {
		return pessimisticLockModes(value.Text())
	}
	return isPessimisticType(checker.GetTypeAtLocation(value))
}

func propertyDeclaration(property *ast.Symbol) *ast.Node {
	if property.ValueDeclaration != nil {
		return property.ValueDeclaration
	}
	if len(property.Declarations) > 0 {
		return property.Declarations[0]
	}
	return nil
}

func pessimisticLockType(valueType *checker.Type, typeChecker *checker.Checker) bool {
	if valueType.IsUnion() {
		for _, member := range valueType.Types() {
			if !pessimisticLockType(member, typeChecker) {
				return false
			}
		}
		return true
	}
	mode := typeChecker.GetPropertyOfType(valueType, "mode")
	if mode == nil || mode.Flags&ast.SymbolFlagsOptional != 0 {
		return false
	}
	declaration := propertyDeclaration(mode)
	return declaration != nil && isPessimisticType(typeChecker.GetTypeAtLocation(declaration))
}

func mayBeNullish(valueType *checker.Type) bool {
	const nullish = checker.TypeFlagsUndefined | checker.TypeFlagsNull | checker.TypeFlagsVoid | checker.TypeFlagsAny | checker.TypeFlagsUnknown
	if valueType.Flags()&nullish != 0 {
		return true
	}
	return valueType.IsUnion() && slices.ContainsFunc(valueType.Types(), mayBeNullish)
}

func pessimisticLock(option *ast.Node, typeChecker *checker.Checker) bool {
	value := ast.SkipOuterExpressions(option, ast.OEKAll)
	lock := value
	if ast.IsIdentifier(value) {
		lock = perfanalysis.InitializerOf(value, typeChecker)
	}
	if lock != nil && ast.IsObjectLiteralExpression(lock) {
		return IsPessimisticMode(perfanalysis.ObjectProperty(lock, "mode"), typeChecker)
	}
	return pessimisticLockType(typeChecker.GetTypeAtLocation(value), typeChecker)
}

func isActiveGuard(value *ast.Node, key string, typeChecker *checker.Checker) bool {
	if coresyntaxast.StaticFalsy(value, typeChecker) || mayBeNullish(typeChecker.GetTypeAtLocation(value)) {
		return false
	}
	return key != lockKey || pessimisticLock(value, typeChecker)
}

func optionIsSet(options *ast.Node, key string, typeChecker *checker.Checker) bool {
	property, unknown := coresyntaxast.EffectiveProperty(options, key, nil, 0)
	if property == nil || unknown {
		return false
	}
	if ast.IsPropertyAssignment(property) {
		return isActiveGuard(tsx.Unreparse(property.Initializer()), key, typeChecker)
	}
	if !ast.IsShorthandPropertyAssignment(property) {
		set, known := coresyntaxast.IsEffectivelySet(options, key, typeChecker)
		return known && set
	}
	if symbol := typeChecker.GetShorthandAssignmentValueSymbol(property); symbol != nil {
		declaration := symbol.ValueDeclaration
		if declaration != nil && ast.IsVariableDeclaration(declaration) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 {
			if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil {
				return isActiveGuard(initializer, key, typeChecker)
			}
		}
	}
	return isActiveGuard(property.Name(), key, typeChecker)
}

func activeOptions(value *ast.Node, typeChecker *checker.Checker) *jskit.Set[string] {
	active := jskit.NewSet[string]()
	if ast.IsObjectLiteralExpression(value) {
		for _, key := range transactionOptions() {
			if optionIsSet(value, key, typeChecker) {
				active.Add(key)
			}
		}
		return active
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	if symbol := valueType.Symbol(); symbol != nil && slices.ContainsFunc(symbol.Declarations, ast.IsClassDeclaration) {
		return active
	}
	for _, key := range transactionOptions() {
		property := typeChecker.GetPropertyOfType(valueType, key)
		if property == nil || property.Flags&ast.SymbolFlagsOptional != 0 {
			continue
		}
		declaration := propertyDeclaration(property)
		if declaration == nil {
			if key != lockKey {
				active.Add(key)
			}
			continue
		}
		optionType := typeChecker.GetTypeAtLocation(declaration)
		if key == lockKey && pessimisticLockType(optionType, typeChecker) || key != lockKey && !mayBeNullish(optionType) {
			active.Add(key)
		}
	}
	return active
}

func variableDeclaration(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol != nil && symbol.ValueDeclaration != nil && ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return symbol.ValueDeclaration
	}
	return nil
}

func aliasedValue(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	seen := make(map[*ast.Node]bool)
	for ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer == nil || seen[initializer] {
			break
		}
		target := ast.SkipOuterExpressions(initializer, ast.OEKAll)
		if !ast.IsIdentifier(target) {
			if _, known := coresyntaxast.StaticMemberName(target); !known {
				break
			}
		} else if sharedmisc.ConstInitializer(target, typeChecker) == nil {
			// An alias of a reassignable binding can retain an older object when the binding changes.
			break
		}
		seen[initializer] = true
		value = target
	}
	return value
}

func optionsLockAccess(node *ast.Node, isVariable matchesOptionBinding) bool {
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return false
	}
	key, _ := coresyntaxast.StaticMemberName(node)
	return key == lockKey && isVariable(tsx.Unreparse(node.Expression()), false)
}

func replacedLock(statement, original *ast.Node, isVariable matchesOptionBinding, typeChecker *checker.Checker) bool {
	if statement.End() <= original.End() || !ast.IsExpressionStatement(statement) {
		return false
	}
	write := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	if !ast.IsBinaryExpression(write) || write.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	assignment := write.AsBinaryExpression()
	if !optionsLockAccess(ast.SkipOuterExpressions(assignment.Left, ast.OEKAll), isVariable) {
		return false
	}
	return aliasedValue(assignment.Right, typeChecker) != original
}

type guardState struct {
	active     *jskit.Set[string]
	lockSymbol *ast.Symbol
}

func cloneGuardState(state *guardState) *guardState {
	return &guardState{active: jskit.NewSet(state.active.Values()...), lockSymbol: state.lockSymbol}
}

func intersectGuardStates(first, second *guardState) *guardState {
	common := &guardState{active: jskit.NewSet[string]()}
	for _, key := range first.active.Values() {
		if second.active.Has(key) {
			common.active.Add(key)
		}
	}
	if first.lockSymbol == second.lockSymbol {
		common.lockSymbol = first.lockSymbol
	}
	return common
}

func resolveLockSymbol(expression *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	target := aliasedValue(expression, typeChecker)
	if ast.IsIdentifier(target) {
		return typeChecker.GetSymbolAtLocation(target)
	}
	return nil
}

func initialLockSymbol(initial *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if !ast.IsObjectLiteralExpression(initial) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(initial, lockKey, nil, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return typeChecker.GetShorthandAssignmentValueSymbol(property)
	}
	if ast.IsPropertyAssignment(property) {
		return resolveLockSymbol(tsx.Unreparse(property.Initializer()), typeChecker)
	}
	return nil
}

func isLockSymbolNode(node *ast.Node, lockSymbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if lockSymbol == nil {
		return false
	}
	target := aliasedValue(node, typeChecker)
	return ast.IsIdentifier(target) && typeChecker.GetSymbolAtLocation(target) == lockSymbol
}

func targetsLockMode(target *ast.Node, isVariable matchesOptionBinding, lockSymbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(target); name != "mode" {
		return false
	}
	receiver := ast.SkipOuterExpressions(target.Expression(), ast.OEKAll)
	lock := aliasedValue(receiver, typeChecker)
	if lockSymbol != nil && ast.IsIdentifier(lock) && typeChecker.GetSymbolAtLocation(lock) == lockSymbol {
		return true
	}
	if !optionsLockAccess(lock, isVariable) {
		return false
	}
	return lock == receiver || !slices.ContainsFunc(guardHistory(target), func(statement *ast.Node) bool {
		return replacedLock(statement, lock, isVariable, typeChecker)
	})
}

func updateOption(state *guardState, target *ast.Node, isVariable matchesOptionBinding, typeChecker *checker.Checker, assigned *ast.Node) {
	if targetsLockMode(target, isVariable, state.lockSymbol, typeChecker) {
		if IsPessimisticMode(assigned, typeChecker) {
			state.active.Add(lockKey)
		} else {
			state.active.Delete(lockKey)
		}
		return
	}
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return
	}
	if !isVariable(tsx.Unreparse(target.Expression()), false) {
		return
	}
	key, known := coresyntaxast.StaticMemberName(target)
	if !known {
		state.active = jskit.NewSet[string]()
		state.lockSymbol = nil
		return
	}
	if !slices.Contains(transactionOptions(), key) {
		return
	}
	if assigned != nil && isActiveGuard(assigned, key, typeChecker) {
		state.active.Add(key)
		if key == lockKey {
			state.lockSymbol = resolveLockSymbol(assigned, typeChecker)
		}
	} else {
		state.active.Delete(key)
		if key == lockKey {
			state.lockSymbol = nil
		}
	}
}

func mergeOptionObject(state *guardState, source *ast.Node, typeChecker *checker.Checker) {
	value := ast.SkipOuterExpressions(source, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(value) {
		state.active = jskit.NewSet[string]()
		state.lockSymbol = nil
		return
	}
	for _, key := range transactionOptions() {
		if property, unknown := coresyntaxast.EffectiveProperty(value, key, nil, 0); property == nil && !unknown {
			continue
		}
		if optionIsSet(value, key, typeChecker) {
			state.active.Add(key)
			if key == lockKey {
				state.lockSymbol = initialLockSymbol(value, typeChecker)
			}
		} else {
			state.active.Delete(key)
			if key == lockKey {
				state.lockSymbol = nil
			}
		}
	}
}

func isMutatingAstNode(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsCallExpression(node) || ast.IsNewExpression(node) || ast.IsTaggedTemplateExpression(node) || ast.IsDeleteExpression(node) {
		return true
	}
	if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return true
	}
	var operator ast.Kind
	if ast.IsPrefixUnaryExpression(node) {
		operator = node.AsPrefixUnaryExpression().Operator
	} else if ast.IsPostfixUnaryExpression(node) {
		operator = node.AsPostfixUnaryExpression().Operator
	}
	if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
		return true
	}
	return tsx.ForEachChildUntil(node, isMutatingAstNode)
}

func resolvedLocalFunction(callee *ast.Node, typeChecker *checker.Checker) *ast.Node {
	target := ast.SkipOuterExpressions(callee, ast.OEKAll)
	if ast.IsArrowFunction(target) || ast.IsFunctionExpression(target) {
		return target
	}
	if !ast.IsIdentifier(target) {
		return nil
	}
	if constInit := sharedmisc.ConstInitializer(target, typeChecker); constInit != nil {
		initializer := ast.SkipOuterExpressions(constInit, ast.OEKAll)
		if ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer) {
			return initializer
		}
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	if symbol != nil && symbol.ValueDeclaration != nil && ast.IsFunctionDeclaration(symbol.ValueDeclaration) {
		return symbol.ValueDeclaration
	}
	return nil
}

func isProvenNonMutatingCall(call *ast.Node, typeChecker *checker.Checker) bool {
	function := resolvedLocalFunction(call.Expression(), typeChecker)
	if function == nil || function.Body() == nil {
		return false
	}
	for _, parameter := range tsx.Parameters(function) {
		if parameter.Initializer() != nil || !ast.IsIdentifier(parameter.Name()) {
			return false
		}
	}
	return !isMutatingAstNode(tsx.Unreparse(function.Body()))
}

func mergeAssignedOptions(state *guardState, expression *ast.Node, isVariable matchesOptionBinding, typeChecker *checker.Checker) {
	if !ast.IsCallExpression(expression) {
		return
	}
	callee := tsx.Unreparse(expression.Expression())
	arguments := tsx.Arguments(expression)
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "assign" &&
		coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(callee.Expression()), "Object", typeChecker) {
		if len(arguments) == 0 || !isVariable(tsx.Unreparse(arguments[0]), false) {
			return
		}
		for _, source := range arguments[1:] {
			mergeOptionObject(state, tsx.Unreparse(source), typeChecker)
		}
		return
	}
	if isProvenNonMutatingCall(expression, typeChecker) {
		return
	}
	mutatesOptions := ast.IsPropertyAccessExpression(callee) && isVariable(tsx.Unreparse(callee.Expression()), false) ||
		slices.ContainsFunc(arguments, func(argument *ast.Node) bool {
			return isVariable(tsx.Unreparse(argument), false)
		})
	if mutatesOptions {
		state.active = jskit.NewSet[string]()
		state.lockSymbol = nil
		return
	}
	mutatesLock := ast.IsPropertyAccessExpression(callee) && isLockSymbolNode(tsx.Unreparse(callee.Expression()), state.lockSymbol, typeChecker) ||
		slices.ContainsFunc(arguments, func(argument *ast.Node) bool {
			return isLockSymbolNode(tsx.Unreparse(argument), state.lockSymbol, typeChecker)
		})
	if mutatesLock {
		state.active.Delete(lockKey)
	}
}

func afterGuardAssignment(assignment *ast.Node, state *guardState, isVariable matchesOptionBinding, typeChecker *checker.Checker) *guardState {
	binary := assignment.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator == ast.KindBarBarEqualsToken || operator == ast.KindQuestionQuestionEqualsToken {
		return state
	}
	plain := operator == ast.KindEqualsToken
	left := tsx.Unreparse(binary.Left)
	if isVariable(left, true) {
		if !plain {
			return &guardState{active: jskit.NewSet[string]()}
		}
		right := ast.SkipOuterExpressions(binary.Right, ast.OEKAll)
		next := &guardState{active: activeOptions(right, typeChecker)}
		if next.active.Has(lockKey) {
			next.lockSymbol = initialLockSymbol(right, typeChecker)
		}
		return next
	}
	var assigned *ast.Node
	if plain || operator == ast.KindAmpersandAmpersandEqualsToken {
		assigned = tsx.Unreparse(binary.Right)
	}
	if plain {
		updateOption(state, left, isVariable, typeChecker, assigned)
		return state
	}
	// A conditional assignment can invalidate an existing guard, but cannot establish a new one.
	revised := cloneGuardState(state)
	updateOption(revised, left, isVariable, typeChecker, assigned)
	return intersectGuardStates(state, revised)
}

func afterGuardExpression(expression *ast.Node, state *guardState, isVariable matchesOptionBinding, typeChecker *checker.Checker) *guardState {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsBinaryExpression(value) && ast.IsAssignmentOperator(value.AsBinaryExpression().OperatorToken.Kind) {
		return afterGuardAssignment(value, state, isVariable, typeChecker)
	}
	if ast.IsDeleteExpression(value) {
		updateOption(state, ast.SkipOuterExpressions(value.Expression(), ast.OEKAll), isVariable, typeChecker, nil)
	} else {
		mergeAssignedOptions(state, value, isVariable, typeChecker)
	}
	return state
}

func afterGuardBranch(statement *ast.Node, state *guardState, isVariable matchesOptionBinding, typeChecker *checker.Checker) *guardState {
	branch := statement.AsIfStatement()
	alternate := branch.ElseStatement
	if ast.SkipOuterExpressions(branch.Expression, ast.OEKAll).Kind == ast.KindTrueKeyword {
		return afterGuardStatement(branch.ThenStatement, state, isVariable, typeChecker)
	}
	if coresyntaxast.StaticFalsy(tsx.Unreparse(branch.Expression), typeChecker) {
		if alternate != nil {
			return afterGuardStatement(alternate, state, isVariable, typeChecker)
		}
		return state
	}

	whenTrue := afterGuardStatement(branch.ThenStatement, cloneGuardState(state), isVariable, typeChecker)
	whenFalse := state
	if alternate != nil {
		whenFalse = afterGuardStatement(alternate, cloneGuardState(state), isVariable, typeChecker)
	}
	if whenTrue == nil {
		return whenFalse
	}
	if whenFalse == nil {
		return whenTrue
	}
	return intersectGuardStates(whenTrue, whenFalse)
}

func afterPossibleGuardWrites(statement *ast.Node, state *guardState, isVariable matchesOptionBinding, typeChecker *checker.Checker) *guardState {
	if ast.IsWhileStatement(statement) && coresyntaxast.StaticFalsy(tsx.Unreparse(statement.Expression()), typeChecker) {
		return state
	}
	guaranteed := cloneGuardState(state)
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsBinaryExpression(node) || ast.IsDeleteExpression(node) || ast.IsCallExpression(node) {
			updated := afterGuardExpression(node, cloneGuardState(state), isVariable, typeChecker)
			guaranteed = intersectGuardStates(guaranteed, updated)
		}
		if guaranteed.active.Len() > 0 {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(statement)
	return guaranteed
}

func afterGuardTry(statement *ast.Node, state *guardState, isVariable matchesOptionBinding, typeChecker *checker.Checker) *guardState {
	attempt := statement.AsTryStatement()
	afterTry := afterGuardStatement(attempt.TryBlock, cloneGuardState(state), isVariable, typeChecker)
	var afterCatch *guardState
	if attempt.CatchClause != nil {
		possible := afterPossibleGuardWrites(attempt.TryBlock, state, isVariable, typeChecker)
		afterCatch = afterGuardStatement(attempt.CatchClause.AsCatchClause().Block, possible, isVariable, typeChecker)
	}
	afterBody := afterTry
	if afterTry != nil && afterCatch != nil {
		afterBody = intersectGuardStates(afterTry, afterCatch)
	} else if afterTry == nil {
		afterBody = afterCatch
	}
	if afterBody == nil {
		return nil
	}
	if attempt.FinallyBlock != nil {
		return afterGuardStatement(attempt.FinallyBlock, afterBody, isVariable, typeChecker)
	}
	return afterBody
}

func afterGuardStatement(statement *ast.Node, state *guardState, isVariable matchesOptionBinding, typeChecker *checker.Checker) *guardState {
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
		return nil
	}
	if ast.IsIfStatement(statement) {
		return afterGuardBranch(statement, state, isVariable, typeChecker)
	}
	if ast.IsTryStatement(statement) {
		return afterGuardTry(statement, state, isVariable, typeChecker)
	}
	if ast.IsExpressionStatement(statement) {
		return afterGuardExpression(statement.Expression(), state, isVariable, typeChecker)
	}
	if ast.IsIterationStatement(statement, false) || ast.IsSwitchStatement(statement) {
		return afterPossibleGuardWrites(statement, state, isVariable, typeChecker)
	}
	if !ast.IsBlock(statement) {
		return state
	}
	next := state
	for _, nested := range tsx.Statements(statement) {
		next = afterGuardStatement(nested, next, isVariable, typeChecker)
		if next == nil {
			return nil
		}
	}
	return next
}

func guardHistory(target *ast.Node) []*ast.Node {
	var groups [][]*ast.Node
	for node := target; ; {
		parent := tsx.Parent(node)
		if parent == nil || ast.IsFunctionLike(parent) {
			break
		}
		if ast.IsBlock(parent) {
			groups = append(groups, statementsBefore(parent, node))
		}
		node = parent
	}
	slices.Reverse(groups)
	return slices.Concat(groups...)
}

// statementsBefore are the block's statements that end before node starts.
func statementsBefore(block, node *ast.Node) []*ast.Node {
	var earlier []*ast.Node
	for _, statement := range tsx.Statements(block) {
		if statement.End() <= node.Pos() {
			earlier = append(earlier, statement)
		}
	}
	return earlier
}

func mutableAliasSource(alias *ast.Node, typeChecker *checker.Checker) *ast.Node {
	source := sharedmisc.ConstInitializer(alias, typeChecker)
	if source == nil || !ast.IsIdentifier(source) {
		return nil
	}
	declaration := variableDeclaration(source, typeChecker)
	if declaration != nil && declaration.Initializer() != nil && tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return source
	}
	return nil
}

func rebindsSource(statement *ast.Node, source, alias *ast.Symbol, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	assignment := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	left := ast.SkipOuterExpressions(assignment.AsBinaryExpression().Left, ast.OEKAll)
	if !ast.IsIdentifier(left) || typeChecker.GetSymbolAtLocation(left) != source {
		return false
	}
	right := aliasedValue(assignment.AsBinaryExpression().Right, typeChecker)
	var replacement *ast.Symbol
	if ast.IsIdentifier(right) {
		replacement = typeChecker.GetSymbolAtLocation(right)
	}
	return replacement != source && replacement != alias
}

// capturedAt is where an alias takes the object its source holds.
func capturedAt(alias *ast.Node, typeChecker *checker.Checker) int {
	if declaration := variableDeclaration(alias, typeChecker); declaration != nil {
		return declaration.End()
	}
	return alias.End()
}

func optionBindingMatcher(alias, source *ast.Node, history []*ast.Node, typeChecker *checker.Checker) matchesOptionBinding {
	aliasSymbol := typeChecker.GetSymbolAtLocation(alias)
	var sourceSymbol *ast.Symbol
	if source != nil {
		sourceSymbol = typeChecker.GetSymbolAtLocation(source)
	}
	capturedAt := capturedAt(alias, typeChecker)
	var detachedAt *ast.Node
	if sourceSymbol != nil && aliasSymbol != nil {
		for _, statement := range history {
			if statement.Pos() >= capturedAt && rebindsSource(statement, sourceSymbol, aliasSymbol, typeChecker) {
				detachedAt = statement
				break
			}
		}
	}
	return func(node *ast.Node, replacement bool) bool {
		target := aliasedValue(node, typeChecker)
		if !ast.IsIdentifier(target) {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(target)
		if symbol == nil {
			return false
		}
		if symbol == aliasSymbol {
			return true
		}
		if symbol != sourceSymbol {
			return false
		}
		// Rebinding the mutable source after capture leaves the options object held by the alias in place.
		return (!replacement || node.Pos() < capturedAt) && (detachedAt == nil || node.Pos() < detachedAt.Pos())
	}
}

// optionsHistory names one options object: its binding, and what guards it at first.
type optionsHistory struct {
	alias, source *ast.Symbol
	capturedAt    int
	declaration   *ast.Node
	transaction   bool
	lock          bool
	lockMode      bool
	lockSymbol    *ast.Symbol
}

// guardAfter is the state of an options object after a statement. The statement settles what ran before it: the
// earlier statements of its block and of the blocks around that.
type guardAfter struct {
	history   optionsHistory
	statement *ast.Node
}

// guardStates keeps the states later calls continue from, so that one options object passed to every call of a long
// function is not followed from its declaration each time. A nil state is code that does not run on.
var guardStates = rule.NewKey[map[guardAfter]*guardState]("request.guardStates")

func historyOf(alias, source, declaration *ast.Node, state *guardState, typeChecker *checker.Checker) optionsHistory {
	history := optionsHistory{
		alias: typeChecker.GetSymbolAtLocation(alias), declaration: declaration, lockSymbol: state.lockSymbol,
		transaction: state.active.Has("transaction"), lock: state.active.Has(lockKey), lockMode: state.active.Has("lockMode"),
	}
	if source != nil {
		history.source, history.capturedAt = typeChecker.GetSymbolAtLocation(source), capturedAt(alias, typeChecker)
	}
	return history
}

// guardStateAfter follows the writes of the statements up to the last one. Before the declaration only writes to a lock
// that the options start with count.
func guardStateAfter(statements []*ast.Node, history optionsHistory, state *guardState, isVariable matchesOptionBinding, typeChecker *checker.Checker) *guardState {
	known := guardStates.InChecker(typeChecker, func() map[guardAfter]*guardState { return map[guardAfter]*guardState{} })
	beforeDeclaration := func(statement *ast.Node) bool {
		return history.declaration != nil && statement.End() <= history.declaration.End()
	}
	next := len(statements)
	for ; next > 0; next-- {
		if history.lockSymbol == nil && beforeDeclaration(statements[next-1]) {
			break
		}
		if reached, found := known[guardAfter{history, statements[next-1]}]; found {
			if reached == nil {
				return nil
			}
			state = cloneGuardState(reached)
			break
		}
	}
	for index := next; index < len(statements); index++ {
		statement := statements[index]
		if !beforeDeclaration(statement) {
			state = afterGuardStatement(statement, state, isVariable, typeChecker)
		} else if lockDeclaration := history.lockSymbol.ValueDeclaration; lockDeclaration == nil || statement.End() > lockDeclaration.End() {
			state = afterGuardStatement(statement, state, func(*ast.Node, bool) bool { return false }, typeChecker)
		}
		endsBlock := index == len(statements)-1 || tsx.Parent(statements[index+1]) != tsx.Parent(statement)
		if state == nil {
			known[guardAfter{history, statement}] = nil
			return nil
		}
		if endsBlock {
			known[guardAfter{history, statement}] = cloneGuardState(state)
		}
	}
	return state
}

// Follow direct reassignments and writes to the options up to the call. Later changes cannot protect
// the call; a property the type merely permits does not establish a live guard.
func hasActiveOptions(value, alias, source *ast.Node, typeChecker *checker.Checker) bool {
	binding := source
	if binding == nil {
		binding = alias
	}
	declaration := variableDeclaration(binding, typeChecker)
	initial := value
	if literal := perfanalysis.InitializerOf(value, typeChecker); literal != nil && ast.IsObjectLiteralExpression(literal) {
		initial = literal
	} else if declaration != nil && declaration.Initializer() != nil {
		initial = ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	}
	state := &guardState{active: activeOptions(initial, typeChecker)}
	if state.active.Has(lockKey) {
		state.lockSymbol = initialLockSymbol(initial, typeChecker)
	}
	statements := guardHistory(value)
	state = guardStateAfter(statements, historyOf(alias, source, declaration, state, typeChecker), state,
		optionBindingMatcher(alias, source, statements, typeChecker), typeChecker)
	return state != nil && state.active.Len() > 0
}

// HasTransactionOption checks inline options, a local options object, or options supplied by the caller.
func HasTransactionOption(argument *ast.Node, checker *checker.Checker) bool {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsObjectLiteralExpression(value) {
		return activeOptions(value, checker).Len() > 0
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	root := aliasedValue(value, checker)
	alias := value
	if ast.IsIdentifier(root) {
		alias = root
	}
	source := mutableAliasSource(alias, checker)
	return hasActiveOptions(value, alias, source, checker)
}

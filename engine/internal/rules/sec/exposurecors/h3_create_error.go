// Port of lib/security/exposure/h3-create-error.ts.
package exposurecors

import (
	"maps"
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/loggerconfig"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// serverErrorStatusMinimum of h3-create-error.ts.
const h3CreateErrorServerErrorStatusMinimum = 500
const maxCreateErrorStates = 64

// CreateErrorHelpers is CreateErrorHelpers of h3-create-error.ts; every member takes an Expression and returns one.
type CreateErrorHelpers struct {
	LocalConst              func(value *ast.Node, context *model.SecurityRuleContext) *ast.Node
	LocalPayload            func(value *ast.Node, context *model.SecurityRuleContext) *ast.Node
	CheckScalarInitializers func(body *ast.Node, checkDatabase bool, context *model.SecurityRuleContext)
}

func primaryH3Status(call *ast.Node, typeChecker *checker.Checker) string {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return ""
	}
	if owner, _ := loggerconfig.DeclaringPackage(signature.Declaration()); owner != "h3" {
		return ""
	}
	result := typeChecker.GetTypeAtLocation(call).Symbol()
	if result == nil || result.ValueDeclaration == nil {
		return ""
	}
	if owner, _ := loggerconfig.DeclaringPackage(result.ValueDeclaration); owner != "h3" {
		return ""
	}
	switch result.Name {
	case "H3Error":
		return h3StatusCode
	case "HTTPError":
		return h3Status
	}
	return ""
}

// Two guards on the same immutable binding always read the same value, so replay can keep their outcomes
// consistent. A mutable binding can change between the guards, so its outcomes stay independent.
type guardPredicate struct {
	key   *ast.Node // The binding's declaration, which every guard on the same name resolves to.
	truth bool      // The binding's value when the guard's then-branch runs.
}

type optionWriteKind string

const (
	optionAssign optionWriteKind = "assign"
	optionExit   optionWriteKind = "exit"
	optionIf     optionWriteKind = "if"
	optionSwitch optionWriteKind = "switch"
)

type logicalAssignment string

const (
	logicalOr      logicalAssignment = "or"
	logicalAnd     logicalAssignment = "and"
	logicalNullish logicalAssignment = "nullish"
)

type optionWriteStep struct {
	kind  optionWriteKind
	key   string
	value *ast.Node
	// A logical or initializer write runs only on some paths, so replay keeps the unchanged state too.
	optional bool
	// ||=, &&= and ??= write only when the current value meets the operator's condition.
	logical              logicalAssignment
	thenSteps, elseSteps []optionWriteStep
	guard                *guardPredicate
	clauses              []optionSwitchClause
}

type optionSwitchClause struct {
	steps                            []optionWriteStep
	breaks, isDefault, mayBreakEarly bool
}

type localCreateErrorOptions struct {
	options *ast.Node
	steps   []optionWriteStep
}

type writeCollector struct {
	trackedDeclarations map[*ast.Node]bool
	writeRefs           map[*ast.Node]bool
	checker             *checker.Checker
}

func recordAssignmentStep(node *ast.Node, collector *writeCollector) *optionWriteStep {
	assignment := unwrap(node)
	if !ast.IsBinaryExpression(assignment) {
		return nil
	}
	binary := assignment.AsBinaryExpression()
	var logical logicalAssignment
	switch binary.OperatorToken.Kind {
	case ast.KindBarBarEqualsToken:
		logical = logicalOr
	case ast.KindAmpersandAmpersandEqualsToken:
		logical = logicalAnd
	case ast.KindQuestionQuestionEqualsToken:
		logical = logicalNullish
	case ast.KindEqualsToken:
	default:
		return nil
	}
	target := unwrap(binary.Left)
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return nil
	}
	object := unwrap(target.Expression())
	if !ast.IsIdentifier(object) {
		return nil
	}
	symbol := sharedmisc.SymbolOf(object, collector.checker)
	if symbol == nil || symbol.ValueDeclaration == nil || !collector.trackedDeclarations[symbol.ValueDeclaration] {
		return nil
	}
	key, _ := coresyntaxast.StaticMemberName(target)
	if key == "" || key == "__proto__" {
		return nil
	}
	collector.writeRefs[object] = true
	return &optionWriteStep{kind: optionAssign, key: key, value: tsx.Unreparse(binary.Right), optional: logical != "", logical: logical}
}

func clauseTerminates(statements []*ast.Node) bool {
	if len(statements) == 0 {
		return false
	}
	switch statements[len(statements)-1].Kind {
	case ast.KindBreakStatement, ast.KindReturnStatement, ast.KindThrowStatement, ast.KindContinueStatement:
		return true
	}
	return false
}

func collectStatementListSteps(statements []*ast.Node, collector *writeCollector) []optionWriteStep {
	var steps []optionWriteStep
	for _, statement := range statements {
		next := collectOptionSteps(statement, collector)
		steps = append(steps, next...)
		if slices.ContainsFunc(next, func(step optionWriteStep) bool { return step.kind == optionExit }) {
			break
		}
	}
	return steps
}

// The declaration of an immutable binding, which no later statement can reassign.
func immutableBinding(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := sharedmisc.SymbolOf(identifier, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	variable := declaration
	if ast.IsBindingElement(declaration) {
		variable = tsx.Parent(tsx.Parent(declaration))
	}
	if !ast.IsVariableDeclaration(variable) {
		return nil
	}
	list := tsx.Parent(variable)
	if ast.IsVariableDeclarationList(list) && list.Flags&ast.NodeFlagsConst != 0 {
		return declaration
	}
	return nil
}

// redact runs its then-branch when the binding is true, !redact when it is false.
func ifGuard(condition *ast.Node, typeChecker *checker.Checker) *guardPredicate {
	node := unwrap(condition)
	negated := false
	for ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		negated = !negated
		node = unwrap(node.AsPrefixUnaryExpression().Operand)
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	key := immutableBinding(node, typeChecker)
	if key == nil {
		return nil
	}
	return &guardPredicate{key: key, truth: !negated}
}

func collectIfSteps(node *ast.Node, collector *writeCollector) []optionWriteStep {
	branch := node.AsIfStatement()
	condition := unwrap(branch.Expression)
	if condition.Kind == ast.KindTrueKeyword {
		return collectOptionSteps(branch.ThenStatement, collector)
	}
	if condition.Kind == ast.KindFalseKeyword {
		if branch.ElseStatement != nil {
			return collectOptionSteps(branch.ElseStatement, collector)
		}
		return nil
	}
	thenSteps := collectOptionSteps(branch.ThenStatement, collector)
	var elseSteps []optionWriteStep
	if branch.ElseStatement != nil {
		elseSteps = collectOptionSteps(branch.ElseStatement, collector)
	}
	if len(thenSteps) == 0 && len(elseSteps) == 0 {
		return nil
	}
	return []optionWriteStep{{kind: optionIf, thenSteps: thenSteps, elseSteps: elseSteps, guard: ifGuard(condition, collector.checker)}}
}

func isLoopStatement(node *ast.Node) bool {
	return ast.IsWhileStatement(node) || ast.IsDoStatement(node) || ast.IsForStatement(node) || ast.IsForInStatement(node) || ast.IsForOfStatement(node)
}

// A loop writes only on some paths, so replay keeps the state before it and the state one iteration
// produces. A statically false condition or an iteration over an empty array literal never runs.
func loopNeverRuns(node *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsWhileStatement(node) {
		return coresyntaxast.StaticFalsy(tsx.Unreparse(node.Expression()), typeChecker)
	}
	if ast.IsForStatement(node) {
		condition := tsx.Unreparse(node.AsForStatement().Condition)
		return condition != nil && coresyntaxast.StaticFalsy(condition, typeChecker)
	}
	if !ast.IsForOfStatement(node) {
		return false
	}
	values := unwrap(node.Expression())
	return ast.IsArrayLiteralExpression(values) && len(values.Elements()) == 0
}

func collectLoopSteps(node *ast.Node, collector *writeCollector) []optionWriteStep {
	if loopNeverRuns(node, collector.checker) {
		return nil
	}
	body := collectOptionSteps(node.Statement(), collector)
	if len(body) == 0 {
		return nil
	}
	return []optionWriteStep{{kind: optionIf, thenSteps: body}}
}

// Writes inside a variable initializer, such as const written = (options.data = value).
func collectInitializerWrites(expression *ast.Node, collector *writeCollector) []optionWriteStep {
	var steps []optionWriteStep
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsExpression(node) {
			if step := recordAssignmentStep(node, collector); step != nil {
				step.optional = true
				steps = append(steps, *step)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(expression)
	return steps
}

func containsBreak(node *ast.Node) bool {
	if ast.IsBreakStatement(node) {
		return true
	}
	if ast.IsFunctionLike(node) || isLoopStatement(node) || ast.IsSwitchStatement(node) {
		return false
	}
	return tsx.ForEachChildUntil(node, containsBreak)
}

// A break that only some paths reach leaves the switch before the clause finishes, so the states the
// clause started with can still reach the call after the switch.
func mayBreakEarly(statements []*ast.Node) bool {
	for index, statement := range statements {
		if !(index == len(statements)-1 && ast.IsBreakStatement(statement)) && containsBreak(statement) {
			return true
		}
	}
	return false
}

func collectSwitchSteps(node *ast.Node, collector *writeCollector) []optionWriteStep {
	var clauses []optionSwitchClause
	hasSteps := false
	for _, clause := range node.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
		statements := tsx.Statements(clause)
		steps := collectStatementListSteps(statements, collector)
		clauses = append(clauses, optionSwitchClause{steps: steps, breaks: clauseTerminates(statements), isDefault: ast.IsDefaultClause(clause), mayBreakEarly: mayBreakEarly(statements)})
		hasSteps = hasSteps || len(steps) > 0
	}
	if !hasSteps {
		return nil
	}
	return []optionWriteStep{{kind: optionSwitch, clauses: clauses}}
}

func collectOptionSteps(node *ast.Node, collector *writeCollector) []optionWriteStep {
	if ast.IsFunctionLike(node) {
		return nil
	}
	// continue leaves the enclosing loop body, so it skips every later statement in the block, the
	// createError call included, exactly like a return or throw.
	if ast.IsReturnStatement(node) || ast.IsThrowStatement(node) || ast.IsContinueStatement(node) {
		return []optionWriteStep{{kind: optionExit}}
	}
	if ast.IsExpressionStatement(node) {
		if step := recordAssignmentStep(tsx.Unreparse(node.Expression()), collector); step != nil {
			return []optionWriteStep{*step}
		}
		return nil
	}
	if ast.IsVariableStatement(node) {
		var steps []optionWriteStep
		for _, declaration := range node.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil {
				steps = append(steps, collectInitializerWrites(initializer, collector)...)
			}
		}
		return steps
	}
	if ast.IsBlock(node) {
		return collectStatementListSteps(tsx.Statements(node), collector)
	}
	if ast.IsLabeledStatement(node) {
		return collectOptionSteps(node.Statement(), collector)
	}
	if ast.IsIfStatement(node) {
		return collectIfSteps(node, collector)
	}
	if ast.IsSwitchStatement(node) {
		return collectSwitchSteps(node, collector)
	}
	if isLoopStatement(node) {
		return collectLoopSteps(node, collector)
	}
	return nil
}

func collectAliasDeclarations(statement *ast.Node, trackedDeclarations map[*ast.Node]bool, trackedNames *[]*ast.Node, writeRefs map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	if !ast.IsVariableStatement(statement) || statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	aliasHandled := false
	for _, aliasDecl := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		initializer := unwrap(aliasDecl.Initializer())
		if !ast.IsIdentifier(aliasDecl.Name()) || initializer == nil || !ast.IsIdentifier(initializer) {
			continue
		}
		symbol := sharedmisc.SymbolOf(initializer, typeChecker)
		if symbol == nil || symbol.ValueDeclaration == nil || !trackedDeclarations[symbol.ValueDeclaration] {
			continue
		}
		trackedDeclarations[aliasDecl] = true
		*trackedNames = append(*trackedNames, aliasDecl.Name())
		writeRefs[initializer] = true
		aliasHandled = true
	}
	return aliasHandled
}

// The statements of the block or switch clause that holds a declaration.
func statementListOf(declared *ast.Node) []*ast.Node {
	container := tsx.Parent(declared)
	if ast.IsBlock(container) || ast.IsCaseClause(container) || ast.IsDefaultClause(container) {
		return tsx.Statements(container)
	}
	return nil
}

func resolveLocalCreateErrorOptions(input, call *ast.Node, context *model.SecurityRuleContext) *localCreateErrorOptions {
	ref := unwrap(input)
	if !ast.IsIdentifier(ref) {
		return nil
	}
	symbol := sharedmisc.SymbolOf(ref, context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	file := ast.GetSourceFileOfNode(ref)
	if ast.GetSourceFileOfNode(declaration) != file {
		return nil
	}
	if ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	if declaration.Initializer() == nil {
		return nil
	}
	list := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	declared := tsx.Parent(list)
	if !ast.IsVariableStatement(declared) {
		return nil
	}
	statements := statementListOf(declared)
	if statements == nil {
		return nil
	}
	used := tsx.FindAncestor(call, func(node *ast.Node) bool { return tsx.Parent(node) == tsx.Parent(declared) })
	if used == nil {
		return nil
	}
	options := maintanalysis.StableConstValue(tsx.Unreparse(declaration.Initializer()), context.Checker, nil)
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	start := slices.Index(statements, declared) + 1
	end := slices.Index(statements, used)
	if start < 1 || end < start {
		return nil
	}
	trackedDeclarations := map[*ast.Node]bool{declaration: true}
	trackedNames := []*ast.Node{declaration.Name()}
	var steps []optionWriteStep
	writeRefs := make(map[*ast.Node]bool)
	collector := &writeCollector{trackedDeclarations: trackedDeclarations, writeRefs: writeRefs, checker: context.Checker}
	for _, statement := range statements[start:end] {
		if collectAliasDeclarations(statement, trackedDeclarations, &trackedNames, writeRefs, context.Checker) {
			continue
		}
		steps = append(steps, collectOptionSteps(statement, collector)...)
	}
	for _, name := range trackedNames {
		for _, reference := range coresyntaxast.ReferencesOf(name, file.AsNode(), context.Checker) {
			parent := tsx.Parent(reference)
			if reference != ref && !writeRefs[reference] && !ast.IsSpreadAssignment(parent) && !ast.IsSpreadElement(parent) && !ast.IsTypeOfExpression(parent) {
				return nil
			}
		}
	}
	return &localCreateErrorOptions{options: options, steps: steps}
}

type createErrorState struct {
	data         *ast.Node
	dataWritable bool
	statuses     *jskit.Map[string, *ast.Node]
	keyedOptions *jskit.Map[string, *ast.Node]
	// Guard outcomes this path already committed to, so replay cannot combine two arms of one guard.
	guards map[*ast.Node]bool
}

func cloneCreateErrorState(state *createErrorState) *createErrorState {
	statuses := jskit.NewMap[string, *ast.Node]()
	state.statuses.Each(statuses.Set)
	keyedOptions := jskit.NewMap[string, *ast.Node]()
	state.keyedOptions.Each(keyedOptions.Set)
	return &createErrorState{data: state.data, dataWritable: state.dataWritable, statuses: statuses, keyedOptions: keyedOptions, guards: maps.Clone(state.guards)}
}

// A reference that only reads or passes the payload along keeps its literal valid; a definite write to
// the payload replaces it.
func isNonMutatingRead(reference *ast.Node) bool {
	node := reference
	parent := tsx.Parent(node)
	for (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && tsx.Unreparse(parent.Expression()) == node {
		node = parent
		parent = tsx.Parent(node)
	}
	if ast.IsDeleteExpression(parent) {
		return false
	}
	if ast.IsPrefixUnaryExpression(parent) || ast.IsPostfixUnaryExpression(parent) {
		var operator ast.Kind
		if ast.IsPrefixUnaryExpression(parent) {
			operator = parent.AsPrefixUnaryExpression().Operator
		} else {
			operator = parent.AsPostfixUnaryExpression().Operator
		}
		return operator != ast.KindPlusPlusToken && operator != ast.KindMinusMinusToken
	}
	return !(ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == node && ast.IsAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind))
}

func assignedCreateErrorData(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	candidate := unwrap(value)
	if !ast.IsIdentifier(candidate) || sharedmisc.ConstInitializer(candidate, typeChecker) == nil {
		return value
	}
	return maintanalysis.StableConstValue(candidate, typeChecker, isNonMutatingRead)
}

func applyCreateErrorAssign(key string, value *ast.Node, state *createErrorState, context *model.SecurityRuleContext, helpers CreateErrorHelpers) {
	if key == h3DataProperty {
		if state.dataWritable {
			state.data = assignedCreateErrorData(value, context.Checker)
		}
		return
	}
	if key == h3StatusCode || key == h3Status {
		status := helpers.LocalConst(value, context)
		if coresyntaxast.StaticFalsy(status, context.Checker) {
			state.statuses.Delete(key)
		} else {
			state.statuses.Set(key, status)
		}
		return
	}
	if key != h3ServerOnlyProperty {
		state.keyedOptions.Set(key, value)
	}
}

func executeSwitchStep(clauses []optionSwitchClause, states []*createErrorState, context *model.SecurityRuleContext, helpers CreateErrorHelpers) ([]*createErrorState, bool) {
	var resultStates, fallthroughStates []*createErrorState
	hasDefault := false
	for _, clause := range clauses {
		if clause.isDefault {
			hasDefault = true
		}
		var entryStates []*createErrorState
		for _, state := range states {
			entryStates = append(entryStates, cloneCreateErrorState(state))
		}
		entryStates = append(entryStates, fallthroughStates...)
		if len(entryStates) > maxCreateErrorStates {
			return nil, false
		}
		if clause.mayBreakEarly {
			for _, state := range entryStates {
				resultStates = append(resultStates, cloneCreateErrorState(state))
			}
		}
		nextStates, ok := executeOptionSteps(clause.steps, entryStates, context, helpers)
		if !ok {
			return nil, false
		}
		if clause.breaks {
			resultStates = append(resultStates, nextStates...)
			fallthroughStates = nil
		} else {
			fallthroughStates = nextStates
		}
	}
	resultStates = append(resultStates, fallthroughStates...)
	if !hasDefault {
		resultStates = append(resultStates, states...)
	}
	return resultStates, true
}

// The states that can take one arm of a guarded if. A path that already fixed the same guard to the
// other outcome cannot reach this arm, so replay drops it rather than inventing a path the code cannot take.
func armStates(states []*createErrorState, guard *guardPredicate, then bool) []*createErrorState {
	required := guard != nil && then == guard.truth
	var chosen []*createErrorState
	for _, state := range states {
		if guard != nil {
			if known, exists := state.guards[guard.key]; exists && known != required {
				continue
			}
		}
		clone := cloneCreateErrorState(state)
		if guard != nil {
			clone.guards[guard.key] = required
		}
		chosen = append(chosen, clone)
	}
	return chosen
}

// The value the options object holds for key on this path, before a logical assignment reads it.
func currentOptionValue(key string, state *createErrorState) *ast.Node {
	if key == h3DataProperty {
		return state.data
	}
	if key != h3StatusCode && key != h3Status {
		value, _ := state.keyedOptions.Get(key)
		return value
	}
	status, _ := state.statuses.Get(key)
	return status
}

// Whether a logical assignment on the current value can write at all.
func logicalCanWrite(value *ast.Node, logical logicalAssignment, typeChecker *checker.Checker) bool {
	if value == nil {
		return logical != logicalAnd
	}
	if logical == logicalOr {
		return !coresyntaxast.StaticTruthy(value, typeChecker)
	}
	if logical == logicalAnd {
		return !coresyntaxast.StaticFalsy(value, typeChecker)
	}
	return !coresyntaxast.StaticTruthy(value, typeChecker) && !(coresyntaxast.StaticFalsy(value, typeChecker) && !coresyntaxast.StaticNullish(value, typeChecker))
}

func executeOptionSteps(steps []optionWriteStep, initialStates []*createErrorState, context *model.SecurityRuleContext, helpers CreateErrorHelpers) ([]*createErrorState, bool) {
	states := initialStates
	for _, step := range steps {
		switch step.kind {
		case optionExit:
			return nil, true
		case optionAssign:
			var written []*createErrorState
			for _, state := range states {
				if step.logical != "" && !logicalCanWrite(currentOptionValue(step.key, state), step.logical, context.Checker) {
					continue
				}
				if step.optional {
					state = cloneCreateErrorState(state)
				}
				written = append(written, state)
			}
			for _, state := range written {
				applyCreateErrorAssign(step.key, step.value, state, context, helpers)
			}
			if step.optional {
				states = append(states, written...)
			}
		case optionIf:
			thenStates, thenOK := executeOptionSteps(step.thenSteps, armStates(states, step.guard, true), context, helpers)
			elseStates, elseOK := executeOptionSteps(step.elseSteps, armStates(states, step.guard, false), context, helpers)
			if !thenOK || !elseOK {
				return nil, false
			}
			states = append(thenStates, elseStates...)
		case optionSwitch:
			switched, ok := executeSwitchStep(step.clauses, states, context, helpers)
			if !ok {
				return nil, false
			}
			states = switched
		}
		// An optional write doubles the states, so the limit has to cover assignment steps too; otherwise a
		// long chain of initializer or logical writes grows the replay without bound.
		if len(states) > maxCreateErrorStates {
			return nil, false
		}
	}
	return states, true
}

// h3 defaults the status to 500. Only a literal 4xx proves the error is mapped: an unset, computed or
// conflicting alias can still be a 5xx at runtime, so it keeps the database check.
func provenMappedStatus(status *ast.Node) bool {
	if status == nil {
		return false
	}
	node := unwrap(status)
	if !ast.IsNumericLiteral(node) {
		return false
	}
	number, ok := jskit.ToNumber(node.Text())
	return ok && number < h3CreateErrorServerErrorStatusMinimum
}

func isServerErrorState(call *ast.Node, statuses *jskit.Map[string, *ast.Node], typeChecker *checker.Checker) bool {
	// The preferred alias differs between h3's two error implementations.
	if statuses.Len() > 1 {
		if primary := primaryH3Status(call, typeChecker); primary != "" {
			if effective, exists := statuses.Get(primary); exists {
				return !provenMappedStatus(effective)
			}
		}
	}
	// A possible effective alias that is a literal 5xx keeps the database check, rather than requiring
	// every alias to be one.
	if statuses.Len() == 0 {
		return true
	}
	for _, status := range statuses.Values() {
		if !provenMappedStatus(status) {
			return true
		}
	}
	return false
}

func checkCreateErrorData(data *ast.Node, checkDatabase bool, context *model.SecurityRuleContext, helpers CreateErrorHelpers) {
	dataNode := unwrap(data)
	if !ast.IsIdentifier(dataNode) {
		body := helpers.LocalPayload(data, context)
		response := LocalResponseContext(body, data, context)
		CheckBody(body, response)
		if checkDatabase {
			CheckDatabaseBody(body, response, false)
		}
		helpers.CheckScalarInitializers(body, checkDatabase, response)
		return
	}
	stable := maintanalysis.StableConstValue(dataNode, context.Checker, nil)
	if stable != nil {
		body := dataNode
		if ast.IsObjectLiteralExpression(stable) || ast.IsArrayLiteralExpression(stable) {
			body = stable
		}
		CheckBody(body, context)
		if checkDatabase {
			CheckDatabaseBody(body, context, false)
		}
		helpers.CheckScalarInitializers(body, checkDatabase, context)
		return
	}
	candidate := helpers.LocalPayload(dataNode, context)
	response := LocalResponseContext(candidate, dataNode, context)
	if response != context {
		CheckBody(candidate, response)
		if checkDatabase {
			CheckDatabaseBody(candidate, response, false)
		}
		helpers.CheckScalarInitializers(candidate, checkDatabase, response)
		return
	}
	CheckBody(dataNode, context)
	if checkDatabase {
		CheckDatabaseBody(dataNode, context, false)
	}
}

func checkCreateErrorOptions(call, options *ast.Node, context *model.SecurityRuleContext, helpers CreateErrorHelpers, steps []optionWriteStep) {
	if !ast.IsObjectLiteralExpression(options) {
		return
	}
	inspected := inspectCreateErrorOptions(options, context, helpers)
	initialState := &createErrorState{
		data:         inspected.data,
		dataWritable: inspected.dataWritable,
		statuses:     inspected.statuses,
		keyedOptions: inspected.keyedOptions,
		guards:       make(map[*ast.Node]bool),
	}
	states, ok := executeOptionSteps(steps, []*createErrorState{initialState}, context, helpers)
	if !ok {
		return
	}
	publicOptionValues := jskit.NewSet(inspected.unkeyedOptions...)
	for _, state := range states {
		for _, value := range state.keyedOptions.Values() {
			publicOptionValues.Add(value)
		}
	}
	for _, value := range publicOptionValues.Values() {
		resolved := helpers.LocalConst(value, context)
		CheckStackReads(resolved, context)
		if resolved != value {
			CheckStackReads(value, context)
		}
	}
	checkedData := make(map[*ast.Node]map[bool]bool)
	for _, state := range states {
		if state.data == nil {
			continue
		}
		checkDatabase := isServerErrorState(call, state.statuses, context.Checker)
		seenFlags := checkedData[state.data]
		if seenFlags == nil {
			seenFlags = make(map[bool]bool)
			checkedData[state.data] = seenFlags
		}
		if seenFlags[checkDatabase] {
			continue
		}
		seenFlags[checkDatabase] = true
		checkCreateErrorData(state.data, checkDatabase, context, helpers)
	}
}

// CheckCreateError is checkCreateError of h3-create-error.ts: `createError({ statusMessage, data })`: the stack anywhere,
// and a whole error or, unless the status is a literal 4xx, a database error only in `data`. `call` is a CallExpression;
// `input` is nil when undefined.
func CheckCreateError(call *ast.Node, input *ast.Node, context *model.SecurityRuleContext, helpers CreateErrorHelpers) {
	if input == nil || secexposure.UnderNonProductionGuard(call) {
		return
	}
	stable := maintanalysis.StableConstValue(input, context.Checker, nil)
	if stable != nil {
		if ast.IsObjectLiteralExpression(stable) {
			checkCreateErrorOptions(call, stable, context, helpers, nil)
			return
		}
		if !ast.IsIdentifier(stable) {
			CheckStackReads(stable, context)
		}
		return
	}
	local := resolveLocalCreateErrorOptions(input, call, context)
	if local != nil {
		checkCreateErrorOptions(call, local.options, context, helpers, local.steps)
		return
	}
	node := helpers.LocalConst(input, context)
	if !ast.IsObjectLiteralExpression(node) && !ast.IsIdentifier(node) {
		CheckStackReads(node, context)
	}
}

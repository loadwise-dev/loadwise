package scopemongoose

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var mongoosePackages = []string{"mongoose"}

var pathOperators = jskit.SetOf(
	"in", "nin", "ne", "gt", "gte", "lt", "lte", "exists", "regex", "all", "elemMatch", "mod", "size", "type",
)

// declaredQueryMethod reads the file system through DeclaredInPackage, hence the leading fileSystem.
func declaredQueryMethod(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) bool {
	member := expressionOf(call)
	if !ast.IsElementAccessExpression(member) {
		return perfanalysis.DeclaredInPackage(fileSystem, member, typeChecker, mongoosePackages)
	}
	name := methodName(call)
	if name == "" {
		return false
	}
	symbol := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(expressionOf(member)), name)
	if symbol == nil {
		return false
	}
	return someOf(symbol.Declarations, func(declaration *ast.Node) bool {
		packageName, _ := perfanalysis.PackageOf(declaration)
		return someOf(mongoosePackages, func(candidate string) bool { return candidate == packageName })
	})
}

// QueryStep is `ReturnType<typeof chainedCalls>[number]`.
type QueryStep = secmisc.ChainedCall

func asyncReturn(statement *ast.Node) bool {
	owner := tsx.FindAncestor(statement, ast.IsFunctionLike)
	return owner != nil && ast.CanHaveModifiers(owner) && ast.HasSyntacticModifier(owner, ast.ModifierFlagsAsync)
}

func asyncIterationQuery(node *ast.Node) *ast.Node {
	if ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil {
		return tsx.Unreparse(node.Expression())
	}
	return nil
}

var promiseHandlers = jskit.SetOf("then", "catch", "finally")

func isMongooseQueryReceiver(call *ast.Node, typeChecker *checker.Checker) bool {
	receiver := secmisc.ReceiverOf(call)
	return receiver != nil &&
		perfanalysis.TypeFromPackage(typeChecker.GetTypeAtLocation(ast.SkipOuterExpressions(receiver, ast.OEKAll)), mongoosePackages, []string{"Query"})
}

func isQueryPromiseMethod(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) bool {
	name := methodName(call)
	return name != "" &&
		promiseHandlers[name] &&
		(declaredQueryMethod(fileSystem, call, typeChecker) || isMongooseQueryReceiver(call, typeChecker))
}

func afterQueryExec(fileSystem vfs.FS, name string, owner *ast.Node, typeChecker *checker.Checker) bool {
	if !promiseHandlers[name] {
		return false
	}
	call := sharedmisc.UnwrapExpression(owner)
	for call != nil && ast.IsCallExpression(call) && !ast.IsOptionalChain(call) {
		method := methodName(call)
		if method == "exec" {
			return declaredQueryMethod(fileSystem, call, typeChecker)
		}
		if method == "" || !promiseHandlers[method] {
			return false
		}
		if declaredQueryMethod(fileSystem, call, typeChecker) || isMongooseQueryReceiver(call, typeChecker) {
			return true
		}
		call = sharedmisc.UnwrapExpression(secmisc.ReceiverOf(call))
	}
	return false
}

// storedQueryUseResult is the `{ steps, awaited }` of storedQueryUse.
type storedQueryUseResult struct {
	steps   []QueryStep
	awaited bool
}

func storedQueryUse(fileSystem vfs.FS, statement *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) *storedQueryUseResult {
	iteration := asyncIterationQuery(statement)
	var expression *ast.Node
	switch {
	case iteration != nil:
		expression = iteration
	case ast.IsVariableStatement(statement) && len(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) == 1:
		expression = tsx.Unreparse(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Initializer())
	case ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement):
		expression = tsx.Unreparse(statement.Expression())
	}
	if expression == nil {
		return nil
	}
	value := plain(expression)
	awaited := ast.IsAwaitExpression(value)
	receiver := value
	if awaited {
		receiver = plain(tsx.Unreparse(value.Expression()))
	}
	var steps []QueryStep
	for ast.IsCallExpression(receiver) {
		called := methodName(receiver)
		owner := secmisc.ReceiverOf(receiver)
		if called == "" || owner == nil || ast.IsOptionalChain(receiver) {
			return nil
		}
		if !declaredQueryMethod(fileSystem, receiver, typeChecker) && !afterQueryExec(fileSystem, called, owner, typeChecker) {
			return nil
		}
		steps = append([]QueryStep{{Name: called, Call: receiver}}, steps...)
		receiver = plain(owner)
	}
	if ast.IsIdentifier(receiver) && secmisc.ResolvedDeclaration(receiver, typeChecker) == declaration {
		return &storedQueryUseResult{steps: steps, awaited: awaited || iteration != nil}
	}
	return nil
}

// storedQueryTrace is StoredQueryTrace; execution is nil when undefined.
type storedQueryTrace struct {
	steps     []QueryStep
	opaque    bool
	execution *ast.Node
}

var queryExecutors = jskit.SetOf("exec", "then", "catch", "finally")
var cursorConsumers = jskit.SetOf("next", "eachAsync", "forEach", "resume", "pipe", "on", "once", "addListener")

func executesQuery(fileSystem vfs.FS, steps []QueryStep, typeChecker *checker.Checker) bool {
	if someOf(steps, func(step QueryStep) bool {
		return queryExecutors[step.Name] &&
			(declaredQueryMethod(fileSystem, step.Call, typeChecker) || isQueryPromiseMethod(fileSystem, step.Call, typeChecker))
	}) {
		return true
	}
	cursor := findIndexOf(steps, func(step QueryStep) bool {
		return step.Name == "cursor" && declaredQueryMethod(fileSystem, step.Call, typeChecker)
	})
	return cursor >= 0 && someOf(steps[cursor+1:], func(step QueryStep) bool { return cursorConsumers[step.Name] })
}

// storedQueryOptions is StoredQueryOptions.
type storedQueryOptions struct {
	assigned  bool
	aggregate bool
}

// storedQuerySite is where a query is stored: the variable, the statement that stores it and the block around it.
type storedQuerySite struct {
	declaration *ast.Node
	statement   *ast.Node
	block       *ast.Node
}

func inspectStoredQuery(
	fileSystem vfs.FS,
	site storedQuerySite,
	typeChecker *checker.Checker,
	options storedQueryOptions,
) storedQueryTrace {
	declaration, statement, block := site.declaration, site.statement, site.block
	changes := []QueryStep{}
	var refersToQuery func(node *ast.Node) bool
	refersToQuery = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && secmisc.ResolvedDeclaration(node, typeChecker) == declaration {
			return true
		}
		return tsx.ForEachChildUntil(node, refersToQuery)
	}
	declarationList := tsx.Parent(declaration)
	if !options.assigned && ast.IsVariableDeclarationList(declarationList) {
		siblings := declarationList.AsVariableDeclarationList().Declarations.Nodes
		if someOf(sliceFrom(siblings, indexOfNode(siblings, declaration)+1), refersToQuery) {
			return storedQueryTrace{steps: changes, opaque: true}
		}
	}
	statements := tsx.Statements(block)
	for _, next := range sliceFrom(statements, indexOfNode(statements, statement)+1) {
		if !refersToQuery(next) {
			continue
		}
		var pipeline *ast.Node
		if options.aggregate {
			pipeline = storedPipelineUse(next, declaration, typeChecker)
		}
		if pipeline != nil && declaredQueryMethod(fileSystem, pipeline, typeChecker) {
			if pipelineExposed(pipeline, typeChecker) {
				return storedQueryTrace{steps: changes, opaque: true}
			}
			continue
		}
		use := storedQueryUse(fileSystem, next, declaration, typeChecker)
		if use == nil || someOf(use.steps, func(step QueryStep) bool { return step.Name == "clone" }) {
			return storedQueryTrace{steps: changes, opaque: true}
		}
		changes = append(changes, use.steps...)
		if use.awaited || executesQuery(fileSystem, use.steps, typeChecker) {
			return storedQueryTrace{steps: changes, opaque: false, execution: next}
		}
		if ast.IsReturnStatement(next) {
			if asyncReturn(next) {
				return storedQueryTrace{steps: changes, opaque: false, execution: next}
			}
			return storedQueryTrace{steps: changes, opaque: true}
		}
		if ast.IsVariableStatement(next) || len(use.steps) == 0 {
			return storedQueryTrace{steps: changes, opaque: true}
		}
	}
	return storedQueryTrace{steps: changes, opaque: false}
}

// storedQuerySteps inspects direct query uses in this block. An escape leaves the effective filter uncertain.
func storedQuerySteps(fileSystem vfs.FS, end *ast.Node, typeChecker *checker.Checker, aggregate bool) storedQueryTrace {
	use := tsx.Parent(end)
	assigned := ast.IsBinaryExpression(use) &&
		use.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		tsx.Unreparse(use.AsBinaryExpression().Right) == end &&
		ast.IsIdentifier(use.AsBinaryExpression().Left)
	var declaration *ast.Node
	if assigned {
		declaration = secmisc.ResolvedDeclaration(use.AsBinaryExpression().Left, typeChecker)
	} else {
		declaration = use
	}
	empty := storedQueryTrace{}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return empty
	}
	declarationStatement := tsx.Parent(tsx.Parent(declaration))
	statement := declarationStatement
	if assigned {
		statement = tsx.Parent(use)
	}
	block := tsx.Parent(statement)
	if (!ast.IsVariableStatement(statement) && !ast.IsExpressionStatement(statement)) ||
		(!ast.IsBlock(block) && !ast.IsSourceFile(block)) ||
		tsx.Parent(declarationStatement) != block {
		return storedQueryTrace{opaque: true}
	}
	site := storedQuerySite{declaration: declaration, statement: statement, block: block}
	return inspectStoredQuery(fileSystem, site, typeChecker, storedQueryOptions{assigned: assigned, aggregate: aggregate})
}

// scopeChangeState is ScopeChange ('trusted' | 'unscoped' | 'opaque' | undefined); "" is undefined. Renamed because
// the function scopeChange takes the TypeScript name.
type scopeChangeState string

const (
	scopeChangeTrusted  scopeChangeState = "trusted"
	scopeChangeUnscoped scopeChangeState = "unscoped"
	scopeChangeOpaque   scopeChangeState = "opaque"
)

// queryScopePosition is QueryScopePosition; nil members are undefined.
type queryScopePosition struct {
	queryFilter      *ast.Node
	activePath       *string
	priorStep        *QueryStep
	priorStepIsFirst bool
}

func priorScopeOperand(position queryScopePosition, field string) *ast.Node {
	var whereArguments []*ast.Node
	if position.priorStep != nil && position.priorStep.Name == "where" {
		whereArguments = tsx.Arguments(position.priorStep.Call)
	}
	if value, found := stringValue(argumentAt(whereArguments, 0)); !found || value != field {
		return nil
	}
	if second := argumentAt(whereArguments, 1); second != nil {
		return second
	}
	if !position.priorStepIsFirst || len(whereArguments) != 1 || position.queryFilter == nil {
		return nil
	}
	caller := plain(position.queryFilter)
	if !ast.IsObjectLiteralExpression(caller) {
		return nil
	}
	fieldAssignment, unknown := effectiveProperty(caller, field)
	if fieldAssignment != nil && !unknown && ast.IsPropertyAssignment(fieldAssignment) {
		return tsx.Unreparse(fieldAssignment.Initializer())
	}
	return nil
}

func pathOperatorScopeChange(step QueryStep, first *ast.Node, scope *scopePolicy, typeChecker *checker.Checker, position queryScopePosition) scopeChangeState {
	if step.Name != "in" {
		return scopeChangeOpaque
	}
	operand := plain(first)
	previousValue := priorScopeOperand(position, scope.Field)
	if previousValue != nil &&
		scalar(typeChecker.GetTypeAtLocation(previousValue), false) &&
		ast.IsArrayLiteralExpression(operand) &&
		len(operand.Elements()) > 0 &&
		everyOf(operand.Elements(), func(value *ast.Node) bool {
			return ast.IsStringLiteralLike(plain(value)) || ast.IsNumericLiteral(plain(value))
		}) {
		return scopeChangeUnscoped
	}
	return scopeChangeOpaque
}

func objectChangesScope(value *ast.Node, queryFilter *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) scopeChangeState {
	field, unknown := effectiveProperty(value, scope.Field)
	if unknown {
		return scopeChangeOpaque
	}
	if field != nil {
		if secmisc.ScopedFilter(value, scope.policy, typeChecker, secmisc.MongoSyntax(scope.Field)) {
			return scopeChangeTrusted
		}
		return scopeChangeUnscoped
	}
	if hasEffectiveProperty(value, "$or") {
		priorFilter := plain(queryFilter)
		if priorFilter == nil || !ast.IsObjectLiteralExpression(priorFilter) || !hasEffectiveProperty(priorFilter, scope.Field) {
			return scopeChangeOpaque
		}
	}
	return ""
}

func orChangesScope(filterExpression *ast.Node, field string) scopeChangeState {
	filter := plain(filterExpression)
	if filter != nil &&
		ast.IsObjectLiteralExpression(filter) &&
		hasEffectiveProperty(filter, "$or") &&
		!hasEffectiveProperty(filter, field) {
		return scopeChangeOpaque
	}
	return ""
}

func whereChangesScope(step QueryStep, value *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) scopeChangeState {
	path, found := stringValue(value)
	if step.Name != "where" || !found {
		return scopeChangeOpaque
	}
	if path != scope.Field {
		return ""
	}
	predicate := argumentAt(tsx.Arguments(step.Call), 1)
	if predicate == nil {
		return scopeChangeOpaque
	}
	if trustedValue(predicate, scope, typeChecker) && scalar(typeChecker.GetTypeAtLocation(predicate), false) {
		return scopeChangeTrusted
	}
	return scopeChangeUnscoped
}

func scopeChange(step QueryStep, scope *scopePolicy, typeChecker *checker.Checker, position queryScopePosition) scopeChangeState {
	first := argumentAt(tsx.Arguments(step.Call), 0)
	if first == nil {
		return ""
	}
	onScopePath := position.activePath != nil && *position.activePath == scope.Field
	if onScopePath && pathOperators[step.Name] {
		return pathOperatorScopeChange(step, first, scope, typeChecker, position)
	}
	if step.Name == "equals" {
		if !onScopePath {
			return ""
		}
		if scalar(typeChecker.GetTypeAtLocation(first), false) && trustedValue(first, scope, typeChecker) {
			return scopeChangeTrusted
		}
		return scopeChangeUnscoped
	}
	if step.Name == "or" {
		return orChangesScope(position.queryFilter, scope.Field)
	}
	if step.Name != "where" && step.Name != "merge" && step.Name != "find" && step.Name != "findOne" {
		return ""
	}
	value := plain(first)
	if ast.IsObjectLiteralExpression(value) {
		return objectChangesScope(value, position.queryFilter, scope, typeChecker)
	}
	return whereChangesScope(step, value, scope, typeChecker)
}

// scopeChangeResult is the `{ step, state }` of lastScopeChange.
type scopeChangeResult struct {
	step  QueryStep
	state scopeChangeState
}

func lastScopeChange(steps []QueryStep, filter *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) *scopeChangeResult {
	var activePath *string
	var last *scopeChangeResult
	for index, step := range steps {
		if step.Name == "where" {
			if path, found := stringValue(argumentAt(tsx.Arguments(step.Call), 0)); found {
				activePath = &path
			}
		}
		var priorStep *QueryStep
		if index > 0 {
			priorStep = &steps[index-1]
		}
		state := scopeChange(step, scope, typeChecker, queryScopePosition{
			queryFilter:      filter,
			activePath:       activePath,
			priorStep:        priorStep,
			priorStepIsFirst: index == 1,
		})
		if state != "" {
			last = &scopeChangeResult{step: step, state: state}
		}
	}
	return last
}

func reportsEscapedQuery(end *ast.Node) bool {
	parent := tsx.Parent(end)
	return ast.IsPropertyAssignment(parent) ||
		ast.IsPropertyDeclaration(parent) ||
		ast.IsArrayLiteralExpression(parent) ||
		ast.IsSpreadElement(parent) ||
		(ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Right) == end && !ast.IsIdentifier(parent.AsBinaryExpression().Left)) ||
		(ast.IsReturnStatement(parent) && !asyncReturn(parent)) ||
		(ast.IsCallExpression(parent) && someOf(tsx.Arguments(parent), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == end }))
}

func hasOpaqueQueryMethod(fileSystem vfs.FS, step QueryStep, typeChecker *checker.Checker) bool {
	if step.Name == "" {
		return true
	}
	if isQueryPromiseMethod(fileSystem, step.Call, typeChecker) {
		return false
	}
	receiver := secmisc.ReceiverOf(step.Call)
	return receiver != nil &&
		!declaredQueryMethod(fileSystem, step.Call, typeChecker) &&
		perfanalysis.TypeFromPackage(typeChecker.GetTypeAtLocation(ast.SkipOuterExpressions(receiver, ast.OEKAll)), mongoosePackages, []string{"Query"})
}

// cloneFilterChangeResult is what cloneFilterChange returns besides undefined; site is nil when the TypeScript object
// has no `site` key.
type cloneFilterChangeResult struct {
	site            *ast.Node
	opaque          bool
	effectiveFilter *ast.Node
	end             *ast.Node
}

func cloneFilterChange(fileSystem vfs.FS, call *ast.Node, sourceFilter *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) *cloneFilterChangeResult {
	chain := secmisc.ChainedCalls(call, true)
	lastCall := call
	if len(chain) > 0 {
		lastCall = chain[len(chain)-1].Call
	}
	end := sharedmisc.OutermostExpression(lastCall)
	stored := storedQuerySteps(fileSystem, end, typeChecker, false)
	steps := append(append([]QueryStep{}, chain...), stored.steps...)
	executes := cloneExecutes(fileSystem, end, stored, steps, typeChecker)
	escaped := !executes && (stored.opaque || reportsEscapedQuery(end))
	if !executes && !escaped {
		return nil
	}
	index := findLastIndexOf(steps, func(step QueryStep) bool {
		return step.Name == "setQuery" && declaredQueryMethod(fileSystem, step.Call, typeChecker)
	})
	var replacement *ast.Node
	if index >= 0 {
		replacement = steps[index].Call
	}
	filter := sourceFilter
	if replacement != nil {
		filter = argumentAt(tsx.Arguments(replacement), 0)
	}
	laterSteps := sliceFrom(steps, index+1)
	change := lastScopeChange(laterSteps, filter, scope, typeChecker)
	effectiveFilter := filter
	if change != nil && change.state == scopeChangeTrusted {
		effectiveFilter = nil
	}
	if stored.opaque {
		var site *ast.Node
		switch {
		case change != nil:
			site = expressionOf(change.step.Call)
		case replacement != nil:
			site = expressionOf(replacement)
		default:
			site = expressionOf(call)
		}
		return &cloneFilterChangeResult{site: site, opaque: true, effectiveFilter: effectiveFilter, end: end}
	}
	opaqueStepIndex := findIndexOf(laterSteps, func(step QueryStep) bool { return hasOpaqueQueryMethod(fileSystem, step, typeChecker) })
	if opaqueStepIndex >= 0 {
		return &cloneFilterChangeResult{site: expressionOf(laterSteps[opaqueStepIndex].Call), opaque: true, effectiveFilter: effectiveFilter, end: end}
	}
	if change != nil && change.state == scopeChangeTrusted {
		return &cloneFilterChangeResult{opaque: false, end: end}
	}
	if change != nil {
		definitelyUnscoped := replacement != nil &&
			!secmisc.ScopedFilter(filter, scope.policy, typeChecker, secmisc.MongoSyntax(scope.Field)) &&
			change.state == scopeChangeOpaque &&
			pathOperators[change.step.Name] &&
			change.step.Name != "in"
		if definitelyUnscoped {
			return &cloneFilterChangeResult{site: expressionOf(replacement), opaque: escaped, effectiveFilter: effectiveFilter, end: end}
		}
		return &cloneFilterChangeResult{
			site:            expressionOf(change.step.Call),
			opaque:          change.state == scopeChangeOpaque || escaped,
			effectiveFilter: effectiveFilter,
			end:             end,
		}
	}
	if replacement != nil && !secmisc.ScopedFilter(filter, scope.policy, typeChecker, secmisc.MongoSyntax(scope.Field)) {
		return &cloneFilterChangeResult{site: expressionOf(replacement), opaque: escaped, effectiveFilter: effectiveFilter, end: end}
	}
	if escaped && replacement == nil {
		return &cloneFilterChangeResult{site: expressionOf(call), opaque: true, effectiveFilter: effectiveFilter, end: end}
	}
	return &cloneFilterChangeResult{effectiveFilter: effectiveFilter, opaque: false, end: end}
}

func cloneExecutes(fileSystem vfs.FS, end *ast.Node, stored storedQueryTrace, steps []QueryStep, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(end)
	return stored.execution != nil ||
		ast.IsAwaitExpression(parent) ||
		asyncIterationQuery(parent) == end ||
		(ast.IsReturnStatement(parent) && asyncReturn(parent)) ||
		(ast.IsArrowFunction(parent) &&
			tsx.Unreparse(parent.Body()) == end &&
			ast.IsCallExpression(tsx.Parent(parent)) &&
			isQueryPromiseMethod(fileSystem, tsx.Parent(parent), typeChecker)) ||
		executesQuery(fileSystem, steps, typeChecker)
}

func isReassignedIn(declaration *ast.Node, scope *ast.Node, typeChecker *checker.Checker) bool {
	declarationList := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(declarationList) {
		return true
	}
	if coresyntaxast.HasBitFlag(declarationList.Flags, ast.NodeFlagsConst) {
		return false
	}
	reassigned := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if reassigned {
			return
		}
		if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			left := sharedmisc.UnwrapExpression(node.AsBinaryExpression().Left)
			if left != nil && ast.IsIdentifier(left) && secmisc.ResolvedDeclaration(left, typeChecker) == declaration {
				reassigned = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return reassigned
}

// cloneFilterSite is the `{ site, opaque }` entries laterCloneFilterChanges returns.
type cloneFilterSite struct {
	site   *ast.Node
	opaque bool
}

// clonedSource is the query later clones copy: the expression that builds it, the statement that runs it (nil where none
// does) and its filter.
type clonedSource struct {
	end       *ast.Node
	execution *ast.Node
	filter    *ast.Node
}

func laterCloneFilterChanges(
	fileSystem vfs.FS,
	query clonedSource,
	scope *scopePolicy,
	typeChecker *checker.Checker,
) []cloneFilterSite {
	source, execution, sourceFilter := query.end, query.execution, query.filter
	declaration := tsx.Parent(source)
	if !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	var block *ast.Node
	if execution != nil {
		block = tsx.Parent(execution)
	} else if declarationList := tsx.Parent(declaration); declarationList != nil && tsx.Parent(declarationList) != nil {
		block = tsx.Parent(tsx.Parent(declarationList))
	}
	if block == nil || (!ast.IsBlock(block) && !ast.IsSourceFile(block)) {
		return nil
	}
	if isReassignedIn(declaration, block, typeChecker) {
		return nil
	}
	declarationStatement := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return tsx.Parent(node) == block && ast.IsStatement(node)
	})
	if declarationStatement == nil {
		return nil
	}
	blockStatements := tsx.Statements(block)
	startIndex := indexOfNode(blockStatements, declarationStatement)
	statements := blockStatements[max(0, startIndex):]

	var changes []cloneFilterSite
	visited := map[*ast.Node]bool{declaration: true}
	type queuedClone struct {
		declaration *ast.Node
		filter      *ast.Node
		afterPos    int
	}
	queue := []queuedClone{{declaration: declaration, filter: sourceFilter, afterPos: declaration.End()}}

	for queueIndex := 0; queueIndex < len(queue); queueIndex++ {
		current := queue[queueIndex]
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if node.End() <= current.afterPos {
				return
			}
			if ast.IsFunctionLike(node) {
				owner := tsx.Parent(node)
				if !ast.IsCallExpression(owner) ||
					!promiseHandlers[methodName(owner)] ||
					!isQueryPromiseMethod(fileSystem, owner, typeChecker) {
					return
				}
			}
			if ast.IsCallExpression(node) && methodName(node) == "clone" && declaredQueryMethod(fileSystem, node, typeChecker) {
				receiver := sharedmisc.UnwrapExpression(secmisc.ReceiverOf(node))
				if receiver != nil && ast.IsIdentifier(receiver) && secmisc.ResolvedDeclaration(receiver, typeChecker) == current.declaration {
					result := cloneFilterChange(fileSystem, node, current.filter, scope, typeChecker)
					if result != nil && result.site != nil {
						changes = append(changes, cloneFilterSite{site: result.site, opaque: result.opaque})
					}
					var nextDeclaration *ast.Node
					if result != nil {
						nextDeclaration = tsx.Parent(result.end)
					}
					if nextDeclaration != nil &&
						ast.IsVariableDeclaration(nextDeclaration) &&
						!visited[nextDeclaration] &&
						!isReassignedIn(nextDeclaration, block, typeChecker) {
						visited[nextDeclaration] = true
						queue = append(queue, queuedClone{declaration: nextDeclaration, filter: result.effectiveFilter, afterPos: nextDeclaration.End()})
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		for _, statement := range statements {
			visit(statement)
		}
	}
	return changes
}

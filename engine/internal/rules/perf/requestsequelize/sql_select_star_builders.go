// Query-builder forms of sql-select-star-in-query: Knex `.select('*')`, `.select()`, `.columns('*')` and
// a read that never picks columns, and Kysely `.selectAll()` on a `selectFrom` chain. The chain must
// start at a recognised client; anything else stays quiet.
package requestsequelize

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// chainStep is ChainStep.
type chainStep struct {
	// call is a CallExpression.
	call *ast.Node
	name string
}

// builderChain is BuilderChain.
type builderChain struct {
	// top is a CallExpression.
	top *ast.Node
	// steps run innermost first; a chain that starts by calling the client (`knex('users')`) has tableCall set.
	steps           []chainStep
	tableCall       bool
	fromBuilderType bool
}

const selectStarRuleID = "sql-select-star-in-query"

// A bare or table-qualified wildcard, matching the raw SQL check's `u.*`.
var starProjection = jsre.MustCompile(`^(?:[\w$]+\.)?\*$`, "")
var knexPackages = []string{"knex"}
var kyselyPackages = []string{"kysely"}
var kyselyClientTypes = []string{"Kysely", "Transaction"}

// Steps that write the query's column list; `.first(...)` forwards to `.select(...)`.
var knexProjectionSteps = map[string]bool{"select": true, "columns": true, "column": true, "first": true, "distinct": true}

// Knex clears the projection under both names; `.clear('select')` is spelled `clear('columns')` inside.
var projectionClearTargets = map[string]bool{"select": true, "columns": true}

// A Knex chain that only filters, joins, orders and pages keeps every column of its table.
var knexRowReadSteps = map[string]bool{
	"where":              true,
	"andWhere":           true,
	"orWhere":            true,
	"whereRaw":           true,
	"andWhereRaw":        true,
	"orWhereRaw":         true,
	"whereNot":           true,
	"andWhereNot":        true,
	"orWhereNot":         true,
	"whereIn":            true,
	"andWhereIn":         true,
	"orWhereIn":          true,
	"whereNotIn":         true,
	"andWhereNotIn":      true,
	"orWhereNotIn":       true,
	"whereNull":          true,
	"andWhereNull":       true,
	"orWhereNull":        true,
	"whereNotNull":       true,
	"andWhereNotNull":    true,
	"orWhereNotNull":     true,
	"whereBetween":       true,
	"andWhereBetween":    true,
	"orWhereBetween":     true,
	"whereNotBetween":    true,
	"andWhereNotBetween": true,
	"orWhereNotBetween":  true,
	"whereLike":          true,
	"andWhereLike":       true,
	"orWhereLike":        true,
	"whereILike":         true,
	"andWhereILike":      true,
	"orWhereILike":       true,
	"whereExists":        true,
	"orWhereExists":      true,
	"whereNotExists":     true,
	"orWhereNotExists":   true,
	"join":               true,
	"innerJoin":          true,
	"leftJoin":           true,
	"leftOuterJoin":      true,
	"rightJoin":          true,
	"rightOuterJoin":     true,
	"fullOuterJoin":      true,
	"crossJoin":          true,
	"joinRaw":            true,
	"groupBy":            true,
	"groupByRaw":         true,
	"having":             true,
	"havingRaw":          true,
	"distinct":           true,
	"distinctOn":         true,
	"orderBy":            true,
	"orderByRaw":         true,
	"limit":              true,
	"offset":             true,
	"first":              true,
	"forUpdate":          true,
	"forShare":           true,
	"skipLocked":         true,
	"noWait":             true,
}
var knexTableEntrySteps = map[string]bool{"from": true, "table": true}
var knexNonProjectionClauses = map[string]bool{
	"where": true, "join": true, "group": true, "having": true, "order": true, "limit": true, "offset": true,
}
var promiseSteps = map[string]bool{"then": true, "catch": true, "finally": true}

// Writes, aggregates, single-column reads and subqueries are not row reads, and a chain that is
// only printed or compiled never runs.
var knexNonRowSteps = map[string]bool{
	"insert":        true,
	"update":        true,
	"upsert":        true,
	"del":           true,
	"delete":        true,
	"increment":     true,
	"decrement":     true,
	"truncate":      true,
	"count":         true,
	"countDistinct": true,
	"min":           true,
	"max":           true,
	"sum":           true,
	"sumDistinct":   true,
	"avg":           true,
	"avgDistinct":   true,
	"pluck":         true,
	"as":            true,
	"union":         true,
	"unionAll":      true,
	"modify":        true,
	"toSQL":         true,
	"toString":      true,
	"toQuery":       true,
}
var kyselyNonRowSteps = map[string]bool{"as": true, "compile": true, "union": true, "unionAll": true, "clearSelect": true}
var kyselyExecutors = map[string]bool{"execute": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}
var singleRowSteps = map[string]bool{"first": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}

const singleRowReasonText = "A single-row lookup transfers little data; an explicit column list still keeps newly added sensitive columns out of the result."
const selectStarCost = "which transfers columns the code may not need, defeats covering-index scans, and exposes any column added later. List the columns you need."

// packageTypeChecker is `context.isPackageType` of the performance rule context, created once per file.
var packageTypeChecker = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("requestsequelize.package-type-checker")

// isPackageType is `context.isPackageType(expression, packages, typeNames)`.
func isPackageType(context *rule.Context, expression *ast.Node, packages []string, typeNames []string) bool {
	check := packageTypeChecker.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(expression, packages, typeNames)
}

// isSlot reports whether `slot` (an expression position such as `declaration.initializer`) holds `node`, ignoring
// the casts typescript-go synthesises from JSDoc, which TypeScript's tree does not have.
func isSlot(slot *ast.Node, node *ast.Node) bool {
	return tsx.Unreparse(slot) == tsx.Unreparse(node)
}

func isKnexClient(expression *ast.Node, context *rule.Context) bool {
	return isBuilderClient(expression, context, knexPackages, relcore.KnexDatabaseTypes)
}

func isKyselyClient(expression *ast.Node, context *rule.Context) bool {
	return isBuilderClient(expression, context, kyselyPackages, kyselyClientTypes)
}

func isBuilderClient(expression *ast.Node, context *rule.Context, packages, typeNames []string) bool {
	if isPackageType(context, expression, packages, typeNames) {
		return true
	}
	// The package checker already tries ImportedClient on any, and both
	// drivers' fallback client types are included above. Only a cast can
	// hide an unresolved client behind a different outer type.
	if skipOuterExpressions(expression) == expression {
		return false
	}
	client := perfanalysis.ImportedClient(context.FS(), expression, context.Checker)
	return client != nil && slices.Contains(packages, client.PackageName)
}

// calledName is the token the finding points at: the method name when it is written as a property, else the callee.
func calledName(callee *ast.Node) *ast.Node {
	value := skipOuterExpressions(callee)
	if ast.IsPropertyAccessExpression(value) {
		return value.Name()
	}
	return value
}

// nextChainStep is the next `receiver.step(...)` call of the chain `receiver` continues; ok is false where TypeScript
// returns undefined.
func nextChainStep(receiver *ast.Node) (step chainStep, ok bool) {
	outer := sharedmisc.OutermostExpression(receiver)
	outerParent := tsx.Parent(outer)
	access, isAccess := coresyntaxast.MemberAccess(outerParent)
	if !isAccess || access.Receiver != outer {
		return chainStep{}, false
	}
	call := tsx.Parent(outerParent)
	if !ast.IsCallExpression(call) || !isSlot(call.Expression(), outerParent) {
		return chainStep{}, false
	}
	return chainStep{call: call, name: access.Name}, true
}

// chainTop is the outermost call of the method chain `call` belongs to.
func chainTop(call *ast.Node) *ast.Node {
	top := call
	for {
		// `(db('t').select()).select('id')` continues the same chain past the parentheses.
		next, ok := nextChainStep(top)
		if !ok {
			return top
		}
		top = next.call
	}
}

func isKnexBuilderType(expression *ast.Node, context *rule.Context) bool {
	return isPackageType(context, expression, knexPackages, []string{"QueryBuilder"})
}

func isKyselyBuilderType(expression *ast.Node, context *rule.Context) bool {
	return isPackageType(context, expression, kyselyPackages, []string{"SelectQueryBuilder"})
}

func hasOnlySafeBuilderUse(declaration *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	uses := requestnode.BindingUses(declaration, typeChecker)
	return len(uses) == 1 && uses[0] == target
}

// localBuilderInitializer is nil where TypeScript returns undefined.
func localBuilderInitializer(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(expression) {
		return nil
	}
	for _, declaration := range perfanalysis.SymbolDeclarations(expression, typeChecker) {
		if ast.IsVariableDeclaration(declaration) &&
			declaration.Initializer() != nil &&
			ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(expression) &&
			hasOnlySafeBuilderUse(declaration, expression, typeChecker) {
			return skipOuterExpressions(declaration.Initializer())
		}
	}
	return nil
}

// builderChainOf is builderChain: the steps from a client to the chain's outermost call, or nil when the chain does
// not start at a client `isClient` recognises (or a typed/local builder variable).
func builderChainOf(
	call *ast.Node,
	isClient func(expression *ast.Node) bool,
	isBuilderType func(expression *ast.Node) bool,
	typeChecker *checker.Checker,
) *builderChain {
	top := chainTop(call)
	steps := []chainStep{}
	var tableCall, fromBuilderType bool
	visited := map[*ast.Node]bool{}
	current := top
	for {
		if ast.IsCallExpression(current) {
			callee := skipOuterExpressions(current.Expression())
			if isClient(callee) {
				tableCall = true
				break
			}
			access, ok := coresyntaxast.MemberAccess(callee)
			if !ok {
				return nil
			}
			steps = append(steps, chainStep{call: current, name: access.Name})
			current = skipOuterExpressions(access.Receiver)
			continue
		}
		if len(steps) > 0 && isClient(current) {
			break
		}
		if ast.IsIdentifier(current) && !visited[current] {
			visited[current] = true
			initializer := localBuilderInitializer(current, typeChecker)
			if initializer != nil {
				current = initializer
				continue
			}
		}
		if len(steps) > 0 && isBuilderType != nil && isBuilderType(current) {
			fromBuilderType = true
			break
		}
		return nil
	}
	slices.Reverse(steps)
	return &builderChain{top: top, steps: steps, tableCall: tableCall, fromBuilderType: fromBuilderType}
}

// isCallArgument: a chain passed to another call (directly or via a local variable) is a subquery or an
// INSERT ... SELECT, not rows the code reads.
func isCallArgument(node *ast.Node) bool {
	outer := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(outer)
	return (ast.IsCallExpression(parent) || ast.IsNewExpression(parent)) && !isSlot(parent.Expression(), outer)
}

func isNestedQuery(top *ast.Node, typeChecker *checker.Checker) bool {
	if isCallArgument(top) {
		return true
	}
	outer := sharedmisc.OutermostExpression(top)
	parent := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(parent) || !isSlot(parent.Initializer(), outer) || !ast.IsIdentifier(parent.Name()) {
		return false
	}
	uses := requestnode.BindingUses(parent, typeChecker)
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		if !isCallArgument(use) {
			return false
		}
	}
	return true
}

// isDeadBuilder: a builder created and then dropped transfers nothing: neither a variable with no bound use nor an
// expression statement executes the query.
func isDeadBuilder(top *ast.Node, typeChecker *checker.Checker) bool {
	outer := sharedmisc.OutermostExpression(top)
	parent := tsx.Parent(outer)
	if ast.IsExpressionStatement(parent) {
		return true
	}
	if ast.IsVariableDeclaration(parent) && isSlot(parent.Initializer(), outer) && ast.IsIdentifier(parent.Name()) {
		return len(requestnode.BindingUses(parent, typeChecker)) == 0
	}
	return false
}

// constantText is the text of a string literal, or of a `const` initialised with one. A mutable binding may have been
// reassigned, so its initializer is not evidence of the value the call receives. ok is false where TypeScript returns
// undefined.
func constantText(expression *ast.Node, typeChecker *checker.Checker) (text string, ok bool) {
	value := skipOuterExpressions(expression)
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if !ast.IsIdentifier(value) {
		return "", false
	}
	for _, declaration := range perfanalysis.SymbolDeclarations(value, typeChecker) {
		if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
			list := declaration.Parent
			if !ast.IsVariableDeclarationList(list) || !coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) {
				continue
			}
			initializer := skipOuterExpressions(declaration.Initializer())
			if ast.IsStringLiteralLike(initializer) {
				return initializer.Text(), true
			}
		}
	}
	return "", false
}

// isKnexClearSelect: `.clear('select')` and `.clear('columns')` empty the projection. An argument that cannot be read
// may name either, so the wildcard may already be gone; `.clear('where')` leaves the projection alone.
func isKnexClearSelect(step chainStep, typeChecker *checker.Checker) bool {
	if step.name == "clearSelect" {
		return true
	}
	if step.name != "clear" {
		return false
	}
	arguments := tsx.Arguments(step.call)
	if len(arguments) == 0 {
		return true
	}
	target, ok := constantText(arguments[0], typeChecker)
	return !ok || projectionClearTargets[target]
}

// downstreamChainEnd walks the method chain from one bound use. `hit` marks a step `matches` accepted; `end` is the
// innermost call the walk stopped at.
func downstreamChainEnd(use *ast.Node, matches func(name string, call *ast.Node) bool) (hit bool, end *ast.Node) {
	current := sharedmisc.OutermostExpression(use)
	for !hit {
		next, ok := nextChainStep(current)
		if !ok {
			break
		}
		hit = matches(next.name, next.call)
		current = sharedmisc.OutermostExpression(next.call)
	}
	return hit, current
}

// queueBuilderAlias queues a local builder variable the chain continues through, so its own uses are walked too.
// Returns false when the holder is not such an alias.
func queueBuilderAlias(holder *ast.Node, end *ast.Node, visited map[*ast.Node]bool, queue *[]*ast.Node) bool {
	if !ast.IsVariableDeclaration(holder) || !isSlot(holder.Initializer(), end) || !ast.IsIdentifier(holder.Name()) {
		return false
	}
	if !visited[holder] {
		visited[holder] = true
		*queue = append(*queue, holder)
	}
	return true
}

// isContainerHolder: an object or array literal holding the builder: the same mutable object is reached through the
// container, which the walk cannot follow.
func isContainerHolder(holder *ast.Node) bool {
	return ast.IsPropertyAssignment(holder) ||
		ast.IsShorthandPropertyAssignment(holder) ||
		ast.IsSpreadAssignment(holder) ||
		ast.IsSpreadElement(holder) ||
		ast.IsArrayLiteralExpression(holder)
}

func hasDownstreamStep(top *ast.Node, typeChecker *checker.Checker, matches func(name string, call *ast.Node) bool) bool {
	outer := sharedmisc.OutermostExpression(top)
	parent := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(parent) || !isSlot(parent.Initializer(), outer) || !ast.IsIdentifier(parent.Name()) {
		return false
	}
	visited := map[*ast.Node]bool{parent: true}
	queue := []*ast.Node{parent}
	for len(queue) > 0 {
		declaration := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, use := range requestnode.BindingUses(declaration, typeChecker) {
			hit, end := downstreamChainEnd(use, matches)
			if hit {
				return true
			}
			holder := tsx.Parent(end)
			if queueBuilderAlias(holder, end, visited, &queue) {
				continue
			}
			if isContainerHolder(holder) ||
				ast.IsAssignmentTarget(end) ||
				(ast.IsBinaryExpression(holder) &&
					holder.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
					isSlot(holder.AsBinaryExpression().Right, end)) ||
				(ast.IsCallExpression(holder) && !isSlot(holder.Expression(), end)) ||
				ast.IsNewExpression(holder) {
				return true
			}
		}
	}
	return false
}

// starProjectionText: `'*'` or `'users.*'`, alone or inside an array argument such as `['*']`; returns the wildcard
// text. ok is false where TypeScript returns undefined.
func starProjectionText(argument *ast.Node) (text string, ok bool) {
	value := skipOuterExpressions(argument)
	if ast.IsArrayLiteralExpression(value) {
		for _, element := range value.Elements() {
			if elementText, found := starProjectionText(element); found && elementText != "" {
				return elementText, true
			}
		}
		return "", false
	}
	if ast.IsStringLiteralLike(value) && starProjection.Test(jskit.Trim(value.Text())) {
		return jskit.Trim(value.Text()), true
	}
	return "", false
}

// picksColumns: a step that names the columns to read with at least one argument narrows the projection.
func picksColumns(step chainStep) bool {
	return knexProjectionSteps[step.name] && len(tsx.Arguments(step.call)) > 0
}

// knexClearClause is "" and false where TypeScript returns undefined.
func knexClearClause(step chainStep) (string, bool) {
	arguments := tsx.Arguments(step.call)
	if step.name != "clear" || len(arguments) != 1 {
		return "", false
	}
	clause := skipOuterExpressions(arguments[0])
	if ast.IsStringLiteralLike(clause) {
		return clause.Text(), true
	}
	return "", false
}

func clearsKnexNonProjectionClause(step chainStep) bool {
	clause, ok := knexClearClause(step)
	return ok && knexNonProjectionClauses[clause]
}

func isUnknownKnexClear(step chainStep, typeChecker *checker.Checker) bool {
	return step.name == "clear" && !isKnexClearSelect(step, typeChecker) && !clearsKnexNonProjectionClause(step)
}

// singleRowReason is "" where TypeScript returns undefined.
func singleRowReason(steps []chainStep) string {
	for _, step := range steps {
		if singleRowSteps[step.name] {
			return singleRowReasonText
		}
	}
	return ""
}

// knexProjectionKind is the `kind` union of KnexProjection.
type knexProjectionKind string

const (
	knexProjectionNone    knexProjectionKind = "none"
	knexProjectionColumns knexProjectionKind = "columns"
	knexProjectionStar    knexProjectionKind = "star"
)

// knexProjection is KnexProjection: the projection a Knex chain runs with, read in order because every step changes
// the list the query executes with: a wildcard stays once selected (`.select()` appends), while `.clear()` empties it.
type knexProjection struct {
	kind knexProjectionKind
	// star is the step that names the wildcard, when kind is star; nil otherwise.
	star *chainStep
	// cleared is whether a `.clear()`/`.clearSelect()` reset the projection earlier on the chain.
	cleared bool
}

// knexProjectionOf is knexProjection of the TypeScript (the type of that name is knexProjection).
func knexProjectionOf(steps []chainStep, typeChecker *checker.Checker) knexProjection {
	sinceClear := []chainStep{}
	cleared := false
	for _, step := range steps {
		if isKnexClearSelect(step, typeChecker) {
			sinceClear = []chainStep{}
			cleared = true
			continue
		}
		if knexProjectionSteps[step.name] {
			sinceClear = append(sinceClear, step)
		}
	}
	for index := len(sinceClear) - 1; index >= 0; index-- {
		step := sinceClear[index]
		for _, argument := range tsx.Arguments(step.call) {
			if _, found := starProjectionText(argument); found {
				return knexProjection{kind: knexProjectionStar, star: &step, cleared: cleared}
			}
		}
	}
	kind := knexProjectionNone
	for _, step := range sinceClear {
		if picksColumns(step) {
			kind = knexProjectionColumns
			break
		}
	}
	return knexProjection{kind: kind, cleared: cleared}
}

func starProjectionForm(step chainStep) string {
	name := "select"
	if access, ok := coresyntaxast.MemberAccess(skipOuterExpressions(step.call.Expression())); ok {
		name = access.Name
	}
	star := "*"
	for _, argument := range tsx.Arguments(step.call) {
		if text, found := starProjectionText(argument); found {
			star = text
			break
		}
	}
	return "." + name + "('" + star + "')"
}

// checkKnexStarProjection: `.select('*')`, `.columns('*')`, `.distinct('*')`, `.first('*')`: an explicit wildcard that
// survives to execution. A projection cleared and never narrowed runs `SELECT *` as well, but that is an implicit
// wildcard with its own finding on the executed chain top, so it is checked in `checkKnexImplicitStar`.
func checkKnexStarProjection(call *ast.Node, context *rule.Context) bool {
	access, ok := coresyntaxast.MemberAccess(skipOuterExpressions(call.Expression()))
	if !ok || !knexProjectionSteps[access.Name] {
		return false
	}
	// Only the step that names the wildcard can report it. Empty selections
	// and later clears still go through the implicit read check.
	if !slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		_, found := starProjectionText(argument)
		return found
	}) {
		return false
	}
	chain := builderChainOf(
		call,
		func(expression *ast.Node) bool { return isKnexClient(expression, context) },
		func(expression *ast.Node) bool { return isKnexBuilderType(expression, context) },
		context.Checker,
	)
	if chain == nil || isNestedQuery(chain.top, context.Checker) || isDeadBuilder(chain.top, context.Checker) {
		return false
	}
	for _, step := range chain.steps {
		if knexNonRowSteps[step.name] || isUnknownKnexClear(step, context.Checker) {
			return false
		}
	}
	if hasDownstreamStep(
		chain.top,
		context.Checker,
		func(name string, nextCall *ast.Node) bool {
			return knexNonRowSteps[name] ||
				isKnexClearSelect(chainStep{call: nextCall, name: name}, context.Checker) ||
				isUnknownKnexClear(chainStep{call: nextCall, name: name}, context.Checker)
		},
	) {
		return false
	}
	projection := knexProjectionOf(chain.steps, context.Checker)
	// Report once, at the step that names the wildcard, so a visit to every other projection step of the
	// chain does not duplicate the finding.
	if projection.kind != knexProjectionStar || projection.star.call != call {
		return false
	}
	context.Report(
		calledName(call.Expression()),
		selectStarRuleID,
		"Knex query selects every column with `"+starProjectionForm(*projection.star)+"`, "+selectStarCost,
		singleRowReason(chain.steps),
		nil,
	)
	return true
}

func isAwaited(node *ast.Node) bool {
	return ast.IsAwaitExpression(tsx.Parent(sharedmisc.OutermostExpression(node)))
}

// isReturnedFromAsync: an async function adopts a returned thenable, so `return db('orders')` runs the read.
func isReturnedFromAsync(expression *ast.Node) bool {
	outer := sharedmisc.OutermostExpression(expression)
	parent := tsx.Parent(outer)
	if ast.IsArrowFunction(parent) && isSlot(parent.Body(), outer) {
		return coresyntaxast.IsAsyncFunction(parent)
	}
	if !ast.IsReturnStatement(parent) || !isSlot(parent.Expression(), outer) {
		return false
	}
	owner := tsx.FindAncestor(parent, ast.IsFunctionLike)
	return owner != nil && coresyntaxast.IsAsyncFunction(owner)
}

var awaitedIdentifiers = rule.NewKey[map[string]bool]("requestsequelize.awaited-identifiers")

func deferredAwaitNames(file *ast.SourceFile) map[string]bool {
	// The parser can recover an await keyword containing a Unicode escape.
	// Leave comments, strings and escaped tokens to the syntax tree.
	if !strings.Contains(file.Text(), "await") && !strings.Contains(file.Text(), `\u`) {
		return nil
	}
	return collectAwaitedIdentifiers(file)
}

func collectAwaitedIdentifiers(file *ast.SourceFile) map[string]bool {
	names := map[string]bool{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsAwaitExpression(node) {
			operand := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
			if ast.IsIdentifier(operand) {
				names[operand.Text()] = true
			}
		}
	})
	return names
}

func isDeferredKnexExecution(call *ast.Node, context *rule.Context) bool {
	outer := sharedmisc.OutermostExpression(call)
	declaration := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(declaration) ||
		!isSlot(declaration.Initializer(), outer) ||
		!ast.IsIdentifier(declaration.Name()) {
		return false
	}
	// A deferred read needs an awaited reference. Check syntax once before resolving symbols
	// for every call initializer. Matching names still need the shadowing and use checks below.
	names := awaitedIdentifiers.InFile(context, func() map[string]bool {
		return deferredAwaitNames(context.File)
	})
	if !names[declaration.Name().Text()] {
		return false
	}
	executed := false
	for _, reference := range requestnode.BindingUses(declaration, context.Checker) {
		use := sharedmisc.OutermostExpression(reference)
		parent := tsx.Parent(use)
		if ast.IsAssignmentTarget(use) {
			return false
		}
		if ast.IsPropertyAccessExpression(parent) && isSlot(parent.Expression(), use) {
			// `q.then(...)` is a CallExpression visited by `checkKnexImplicitStar` directly via `builderChain`.
			if !promiseSteps[parent.Name().Text()] {
				return false
			}
			continue
		}
		if isAwaited(use) {
			executed = true
			continue
		}
		return false
	}
	return executed
}

// checkKnexImplicitStar: `await knex('users').where(...)`, `knex.from('users').then(...)`, or a chain whose cleared
// projection was never narrowed: a read that runs with no column list, so Knex sends `SELECT *`.
// The steps that may still run are the filters, joins, ordering and paging of a row read plus the
// projection steps themselves; a write, aggregate or unknown step means the chain is not such a read.
func checkKnexImplicitStar(call *ast.Node, context *rule.Context) {
	if _, continues := nextChainStep(call); continues {
		return
	}
	access, hasAccess := coresyntaxast.MemberAccess(skipOuterExpressions(call.Expression()))
	endsInPromiseStep := hasAccess && promiseSteps[access.Name]
	if !endsInPromiseStep &&
		!isAwaited(call) &&
		!isReturnedFromAsync(call) &&
		!isDeferredKnexExecution(call, context) {
		return
	}
	// A typed builder alone cannot establish the initial projection.
	chain := builderChainOf(
		call,
		func(expression *ast.Node) bool { return isKnexClient(expression, context) },
		nil,
		context.Checker,
	)
	if chain == nil || isNestedQuery(chain.top, context.Checker) {
		return
	}
	promiseIndex := -1
	for index, step := range chain.steps {
		if promiseSteps[step.name] {
			promiseIndex = index
			break
		}
	}
	querySteps := chain.steps
	if promiseIndex != -1 {
		querySteps = chain.steps[:promiseIndex]
	}
	start := 0
	if len(querySteps) > 0 && querySteps[0].name == "queryBuilder" && len(tsx.Arguments(querySteps[0].call)) == 0 {
		start = 1
	}
	effectiveSteps := querySteps
	if !chain.tableCall {
		tableIndex := -1
		for index, step := range querySteps {
			if index >= start && knexTableEntrySteps[step.name] {
				tableIndex = index
				break
			}
		}
		if tableIndex < 0 {
			return
		}
		beforeTable := querySteps[start:tableIndex]
		for _, step := range beforeTable {
			if !knexProjectionSteps[step.name] &&
				!isKnexClearSelect(step, context.Checker) &&
				!clearsKnexNonProjectionClause(step) {
				return
			}
		}
		effectiveSteps = append(append([]chainStep{}, beforeTable...), querySteps[tableIndex+1:]...)
	}
	for _, step := range effectiveSteps {
		if !knexRowReadSteps[step.name] &&
			!knexProjectionSteps[step.name] &&
			!isKnexClearSelect(step, context.Checker) &&
			!clearsKnexNonProjectionClause(step) {
			return
		}
	}
	projection := knexProjectionOf(effectiveSteps, context.Checker)
	if projection.kind != knexProjectionNone {
		return
	}
	message := "Knex query is read without `.select(...)`, so it runs `SELECT *`, " + selectStarCost
	if projection.cleared {
		message = "Knex query clears its column list and runs `SELECT *`, " + selectStarCost
	}
	context.Report(chain.top, selectStarRuleID, message, singleRowReason(querySteps), nil)
}

// isKyselyClearingOrTransformStep: `$if`/`$call` hand the builder to their callback and continue with what it
// returns, so their effect on the projection is decided by `callbackClearsOrReplacesProjection`.
func isKyselyClearingOrTransformStep(name string, call *ast.Node, typeChecker *checker.Checker) bool {
	if name == "clearSelect" {
		return true
	}
	return (name == "$call" || name == "$if") && requestnode.CallbackClearsOrReplacesProjection(call, typeChecker, nil)
}

// A conditional can store a builder from either branch. Follow the resulting
// binding so a derived table is still distinguished from an executed query.
func conditionalBuilderResult(top *ast.Node) *ast.Node {
	result := sharedmisc.OutermostExpression(top)
	for {
		parent := tsx.Parent(result)
		if !ast.IsConditionalExpression(parent) || isSlot(parent.AsConditionalExpression().Condition, result) {
			return result
		}
		result = sharedmisc.OutermostExpression(parent)
	}
}

// executesStoredKyselyQuery: Kysely builders are immutable. Compiling or narrowing a second use cannot undo a direct
// execution.
func executesStoredKyselyQuery(top *ast.Node, typeChecker *checker.Checker) bool {
	outer := sharedmisc.OutermostExpression(top)
	declaration := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(declaration) || !isSlot(declaration.Initializer(), outer) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	list := declaration.Parent
	if !ast.IsVariableDeclarationList(list) || !coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) {
		return false
	}
	// A nested function can capture the query without ever running.
	owner := coresyntaxast.EnclosingFunction(declaration)
	for _, use := range requestnode.BindingUses(declaration, typeChecker) {
		if coresyntaxast.EnclosingFunction(use) != owner {
			continue
		}
		if next, ok := nextChainStep(use); ok && kyselyExecutors[next.name] {
			return true
		}
	}
	return false
}

// checkKyselySelectAll: `db.selectFrom('users').selectAll()` or `.selectAll('users')`.
func checkKyselySelectAll(call *ast.Node, context *rule.Context) {
	access, ok := coresyntaxast.MemberAccess(skipOuterExpressions(call.Expression()))
	if !ok || access.Name != "selectAll" {
		return
	}
	chain := builderChainOf(
		call,
		func(expression *ast.Node) bool { return isKyselyClient(expression, context) },
		func(expression *ast.Node) bool { return isKyselyBuilderType(expression, context) },
		context.Checker,
	)
	if chain == nil || chain.tableCall {
		return
	}
	if !chain.fromBuilderType {
		firstStepName := ""
		found := false
		for _, step := range chain.steps {
			if step.name != "with" && step.name != "withRecursive" {
				firstStepName = step.name
				found = true
				break
			}
		}
		if !found || firstStepName != "selectFrom" {
			return
		}
	}
	callIndex := -1
	for index, step := range chain.steps {
		if step.call == call {
			callIndex = index
			break
		}
	}
	laterSteps := chain.steps
	if callIndex != -1 {
		laterSteps = chain.steps[callIndex+1:]
	}
	executed := false
	for _, step := range chain.steps {
		if kyselyNonRowSteps[step.name] && step.name != "clearSelect" {
			return
		}
		if kyselyExecutors[step.name] {
			executed = true
		}
	}
	for _, step := range laterSteps {
		if isKyselyClearingOrTransformStep(step.name, step.call, context.Checker) {
			return
		}
	}
	// An execute call starts the read even when its promise is passed on or dropped.
	if !executed {
		result := conditionalBuilderResult(chain.top)
		if isNestedQuery(result, context.Checker) || isDeadBuilder(result, context.Checker) {
			return
		}
		if hasDownstreamStep(result, context.Checker, func(name string, nextCall *ast.Node) bool {
			return kyselyNonRowSteps[name] || isKyselyClearingOrTransformStep(name, nextCall, context.Checker)
		}) && !executesStoredKyselyQuery(result, context.Checker) {
			return
		}
	}
	context.Report(
		calledName(call.Expression()),
		selectStarRuleID,
		"Kysely query selects every column with `.selectAll()`, "+selectStarCost,
		singleRowReason(chain.steps),
		nil,
	)
}

// CheckBuilderSelectStar is checkBuilderSelectStar.
func CheckBuilderSelectStar(call *ast.Node, context *rule.Context) {
	if checkKnexStarProjection(call, context) {
		return
	}
	checkKnexImplicitStar(call, context)
	checkKyselySelectAll(call, context)
}

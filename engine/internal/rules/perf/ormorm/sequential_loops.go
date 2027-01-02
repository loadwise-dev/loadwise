package ormorm

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}

func collectionGrowers(name string) bool {
	switch name {
	case "push", "add", "set", "unshift":
		return true
	}
	return false
}

func Mentions(node *ast.Node, names map[string]bool) bool {
	return mentions(node, func(name string) bool { return names[name] })
}

func mentions(node *ast.Node, hasName func(string) bool) bool {
	if ast.IsIdentifier(node) {
		return hasName(node.Text())
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return mentions(child, hasName) })
}

// A cursor assignment walks a chain only when the query reads the value it assigns.
// A member target such as state.next carries the same rule.
type cursorTargets struct {
	names   *jskit.Set[string]
	cursors *jskit.Set[string]
}

func readsMemberPath(node *ast.Node, written string) bool {
	if read, ok := coresyntaxast.MemberPath(node); ok && coresyntaxast.WriteFeedsRead(written, read) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return readsMemberPath(child, written) })
}

func assignedCursor(assignment, expression, call *ast.Node) *cursorTargets {
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	binary := assignment.AsBinaryExpression()
	if tsx.Unreparse(binary.Right) != expression {
		return nil
	}
	left := tsx.Unreparse(binary.Left)
	names := coresyntaxast.AssignmentTargetNames(left, nil, nil)
	if names.Len() > 0 && mentions(call, names.Has) {
		return &cursorTargets{names, jskit.NewSet[string]()}
	}
	members := jskit.NewSet[string]()
	coresyntaxast.AssignmentTargetNames(left, jskit.NewSet[string](), members)
	cursors := jskit.NewSet[string]()
	for _, path := range members.Values() {
		if readsMemberPath(call, path) {
			cursors.Add(path)
		}
	}
	if cursors.Len() == 0 {
		return nil
	}
	return &cursorTargets{jskit.NewSet[string](), cursors}
}

func resultNames(call *ast.Node) cursorTargets {
	expression := sharedmisc.OutermostExpression(call)
	if parent := tsx.Parent(expression); ast.IsAwaitExpression(parent) {
		expression = sharedmisc.OutermostExpression(parent)
	}
	declaration := tsx.Parent(expression)
	if ast.IsVariableDeclaration(declaration) && tsx.Unreparse(declaration.Initializer()) == expression {
		return cursorTargets{coresyntaxast.BindingNames(declaration.Name(), nil), jskit.NewSet[string]()}
	}
	if targets := assignedCursor(declaration, expression, call); targets != nil {
		return *targets
	}
	return cursorTargets{jskit.NewSet[string](), jskit.NewSet[string]()}
}

// A return/throw anywhere, or an unlabelled break that targets this loop.
func leavesLoop(node *ast.Node, nested bool) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsReturnStatement(node) || ast.IsThrowStatement(node) {
		return true
	}
	if ast.IsBreakStatement(node) {
		return node.Label() == nil && !nested
	}
	insideInner := nested || collections.IsBreakTarget(node)
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return leavesLoop(child, insideInner) })
}

func rootIdentifier(expression *ast.Node) *ast.Node {
	value := skipOuterExpressions(expression)
	for ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		value = skipOuterExpressions(value.Expression())
	}
	if ast.IsIdentifier(value) {
		return value
	}
	return nil
}

func loopCondition(owner *ast.Node) *ast.Node {
	if ast.IsForStatement(owner) {
		return tsx.Unreparse(owner.AsForStatement().Condition)
	}
	return tsx.Unreparse(owner.Expression())
}

const booleanLike = checker.TypeFlagsBooleanLike

// An awaited boolean controls another pass directly. For other result types a stationary read
// remains reportable unless the incrementor walks the previous result.
func AdvancesLoopCondition(call *ast.Node, owner model.RepeatOwner, checker *checker.Checker) bool {
	if !ast.IsWhileStatement(owner) && !ast.IsDoStatement(owner) && !ast.IsForStatement(owner) {
		return false
	}
	condition := loopCondition(owner)
	awaited := tsx.Parent(sharedmisc.OutermostExpression(call))
	if condition == nil || !ast.IsAwaitExpression(awaited) {
		return false
	}
	value := sharedmisc.OutermostExpression(awaited)
	assignment := tsx.Parent(value)
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		tsx.Unreparse(assignment.AsBinaryExpression().Right) != value {
		return false
	}
	target := skipOuterExpressions(assignment.AsBinaryExpression().Left)
	if !ast.IsIdentifier(target) || !collections.SameBinding(target, skipOuterExpressions(condition), checker) {
		return false
	}
	if ast.IsForStatement(owner) && tsx.Unreparse(owner.AsForStatement().Incrementor) == sharedmisc.OutermostExpression(assignment) &&
		readsMemberPath(call, target.Text()) {
		return true
	}
	return !usesLoopCounter(call, owner) && coresyntaxast.HasBitFlag(checker.GetTypeAtLocation(awaited).Flags(), booleanLike)
}

func conditionNamesOf(owner *ast.Node) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	if condition := loopCondition(owner); condition != nil {
		tsx.ForEachDescendant(condition, func(node *ast.Node) {
			if ast.IsIdentifier(node) {
				names.Add(node.Text())
			}
		})
	}
	return names
}

// while (state.next) reads a member cursor. A write to the same member path moves the loop.
func conditionMemberPathsOf(owner *ast.Node) *jskit.Set[string] {
	paths := jskit.NewSet[string]()
	if condition := loopCondition(owner); condition != nil {
		tsx.ForEachDescendant(condition, func(node *ast.Node) {
			if !ast.IsIdentifier(node) {
				if path, ok := coresyntaxast.MemberPath(node); ok {
					paths.Add(path)
				}
			}
		})
	}
	return paths
}

func isOpenEnded(owner *ast.Node) bool {
	condition := loopCondition(owner)
	return condition == nil || skipOuterExpressions(condition).Kind == ast.KindTrueKeyword
}

func isCountedFor(owner *ast.Node) bool {
	return ast.IsForStatement(owner) && owner.Initializer() != nil && ast.IsVariableDeclarationList(owner.Initializer())
}

// The counters depend only on the loop. The node-only API has no file state for
// the TypeScript WeakMap, so compute them locally without retaining ASTs.
func loopCounters(owner *ast.Node) *jskit.Set[string] {
	counters := jskit.NewSet[string]()
	for _, declaration := range owner.Initializer().AsVariableDeclarationList().Declarations.Nodes {
		coresyntaxast.BindingNames(declaration.Name(), counters)
	}
	// const id = ids[index] makes id a per-iteration value too.
	var collectDerived func(*ast.Node)
	collectDerived = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsVariableDeclaration(node) {
			if initializer := tsx.Unreparse(node.Initializer()); initializer != nil && mentions(initializer, counters.Has) {
				coresyntaxast.BindingNames(node.Name(), counters)
			}
		}
		tsx.ForEachChild(node, collectDerived)
	}
	collectDerived(owner.Statement())
	return counters
}

func usesLoopCounter(call, owner *ast.Node) bool {
	return isCountedFor(owner) && mentions(call, loopCounters(owner).Has)
}

// Count each identifier text over the same nodes mentions visits.
func identifierCounts(owner *ast.Node) map[string]int {
	counts := map[string]int{}
	var count func(*ast.Node)
	count = func(node *ast.Node) {
		if ast.IsIdentifier(node) {
			counts[node.Text()]++
		} else {
			tsx.ForEachChild(node, count)
		}
	}
	count(owner.Statement())
	return counts
}

func mutatingMethods(name string) bool {
	switch name {
	case "update", "updateMany", "delete", "del", "deleteMany", "insert", "create", "createMany", "upsert":
		return true
	}
	return false
}

var mutatingSql = jsre.MustCompile(`^\s*(?:update|delete|insert|with)\b`, "i")

// prisma.x.deleteMany(...), db.delete(t).where(...), pool.query('DELETE ...').
func isMutation(call *ast.Node) bool {
	for node := skipOuterExpressions(call); ast.IsCallExpression(node); {
		callee := skipOuterExpressions(node.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		if mutatingMethods(callee.Name().Text()) {
			return true
		}
		if callee.Name().Text() == "query" {
			arguments := tsx.Arguments(node)
			if len(arguments) == 0 {
				return false
			}
			text := tsx.Unreparse(arguments[0])
			return ast.IsStringLiteralLike(text) && mutatingSql.Test(text.Text())
		}
		node = skipOuterExpressions(callee.Expression())
	}
	return false
}

// The call's own result decides whether another round runs (drain or page until empty,
// regenerate until unique), so each round needs the previous one.
func resultDrivesLoop(call, owner *ast.Node) bool {
	if !ast.IsWhileStatement(owner) && !ast.IsDoStatement(owner) && !ast.IsForStatement(owner) {
		return false
	}
	result := resultNames(call)
	if result.names.Len() == 0 && result.cursors.Len() == 0 {
		return false
	}
	if usesLoopCounter(call, owner) {
		return false
	}
	// A member cursor the query reads and advances from its own result is a chain walk.
	if result.cursors.Len() > 0 {
		return true
	}
	tainted := result.names
	// A result name seen only at its own binding is never read in the body.
	counts := identifierCounts(owner)
	if !slices.ContainsFunc(tainted.Values(), func(name string) bool { return counts[name] > 1 }) {
		return false
	}
	conditionNames := conditionNamesOf(owner)
	conditionMembers := conditionMemberPathsOf(owner).Values()
	// A counted loop whose counter never reaches the query is a bounded pass limit.
	endsOnResult := isOpenEnded(owner) || ast.IsForStatement(owner)
	exitsOnResult := false
	// A read re-run unchanged is stationary unless the loop acts on what it fetched.
	consumesResult := false

	feedsCondition := func(written string) bool {
		return slices.ContainsFunc(conditionMembers, func(path string) bool {
			return coresyntaxast.WriteFeedsRead(written, path)
		})
	}
	var visit func(*ast.Node, bool) bool
	visit = func(node *ast.Node, underTaintedBranch bool) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsVariableDeclaration(node) {
			if initializer := tsx.Unreparse(node.Initializer()); initializer != nil && mentions(initializer, tainted.Has) {
				coresyntaxast.BindingNames(node.Name(), tainted)
			}
		}
		if ast.IsForOfStatement(node) && ast.IsVariableDeclarationList(node.Initializer()) {
			declarations := node.Initializer().AsVariableDeclarationList().Declarations.Nodes
			if len(declarations) > 0 && mentions(tsx.Unreparse(node.Expression()), tainted.Has) {
				coresyntaxast.BindingNames(declarations[0].Name(), tainted)
			}
		}
		if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			binary := node.AsBinaryExpression()
			left := tsx.Unreparse(binary.Left)
			target := skipOuterExpressions(left)
			var member string
			var hasMember bool
			if !ast.IsIdentifier(target) {
				member, hasMember = coresyntaxast.MemberPath(target)
			}
			targetNames := jskit.NewSet[string]()
			targetMembers := jskit.NewSet[string]()
			// A destructuring leaf can write state.next even through an object pattern.
			coresyntaxast.AssignmentTargetNames(left, targetNames, targetMembers)
			targetsCondition := (hasMember && feedsCondition(member)) ||
				slices.ContainsFunc(targetMembers.Values(), feedsCondition) ||
				slices.ContainsFunc(targetNames.Values(), conditionNames.Has)
			if targetsCondition && (underTaintedBranch || mentions(tsx.Unreparse(binary.Right), tainted.Has)) {
				return true
			}
		}
		if ast.IsCallExpression(node) {
			usesResult := slices.ContainsFunc(tsx.Arguments(node), func(argument *ast.Node) bool {
				return mentions(tsx.Unreparse(argument), tainted.Has)
			})
			if usesResult {
				consumesResult = true
			}
			if callee := tsx.Unreparse(node.Expression()); ast.IsPropertyAccessExpression(callee) {
				root := rootIdentifier(callee.Expression())
				if root != nil && conditionNames.Has(root.Text()) && collectionGrowers(callee.Name().Text()) && usesResult {
					return true
				}
			}
		}
		if ast.IsIfStatement(node) {
			branch := node.AsIfStatement()
			condition := tsx.Unreparse(branch.Expression)
			branchTainted := mentions(condition, tainted.Has)
			if branchTainted && endsOnResult &&
				(leavesLoop(branch.ThenStatement, false) || (branch.ElseStatement != nil && leavesLoop(branch.ElseStatement, false))) {
				exitsOnResult = true
			}
			return visit(condition, underTaintedBranch) ||
				visit(branch.ThenStatement, underTaintedBranch || branchTainted) ||
				(branch.ElseStatement != nil && visit(branch.ElseStatement, underTaintedBranch || branchTainted))
		}
		return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return visit(child, underTaintedBranch) })
	}
	return visit(owner.Statement(), false) || (exitsOnResult && (consumesResult || isMutation(call)))
}

func continuesLoop(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsContinueStatement(node) {
		return node.Label() == nil
	}
	if coresyntaxast.IsLoopStatement(node) {
		return false
	}
	return tsx.ForEachChildUntil(node, continuesLoop)
}

// try { await query } catch { continue } retries after a failure in an attempt loop.
// In a collection loop or a queue, continue only moves on to the next item.
func retriesAfterFailure(call, owner *ast.Node) bool {
	attemptLoop := ast.IsForStatement(owner) && !usesLoopCounter(call, owner)
	if !attemptLoop && !(ast.IsWhileStatement(owner) && isOpenEnded(owner)) {
		return false
	}
	for node := call; node != owner && tsx.Parent(node) != nil; node = tsx.Parent(node) {
		parent := tsx.Parent(node)
		if ast.IsFunctionLike(parent) {
			return false
		}
		if ast.IsTryStatement(parent) {
			attempt := parent.AsTryStatement()
			if attempt.TryBlock == node && attempt.CatchClause != nil && continuesLoop(attempt.CatchClause) {
				return true
			}
		}
	}
	return false
}

func IsSequentialByDesign(call *ast.Node, owner model.RepeatOwner) bool {
	return owner != nil && !ast.IsFunctionLike(owner) && (resultDrivesLoop(call, owner) || retriesAfterFailure(call, owner))
}

// The collection a per-item loop walks: for (x of list), for (i = 0; i < list.length; ...) or list.map(...).
func walkedCollection(owner model.RepeatOwner) *ast.Node {
	if ast.IsForOfStatement(owner) {
		return tsx.Unreparse(owner.Expression())
	}
	if ast.IsForStatement(owner) {
		condition := skipOuterExpressions(owner.AsForStatement().Condition)
		if condition != nil && ast.IsBinaryExpression(condition) {
			right := tsx.Unreparse(condition.AsBinaryExpression().Right)
			if ast.IsPropertyAccessExpression(right) && right.Name().Text() == "length" {
				return tsx.Unreparse(right.Expression())
			}
		}
		return nil
	}
	if !ast.IsFunctionLike(owner) {
		return nil
	}
	call := tsx.Parent(sharedmisc.OutermostExpression(owner))
	if ast.IsCallExpression(call) {
		if callee := tsx.Unreparse(call.Expression()); ast.IsPropertyAccessExpression(callee) {
			return tsx.Unreparse(callee.Expression())
		}
	}
	return nil
}

// The expression a collection identifier stands for in the code that owns the loop.
func localValue(expression *ast.Node, checker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(expression)
	if value == nil || !ast.IsIdentifier(value) {
		return value
	}
	if symbol := checker.GetSymbolAtLocation(value); symbol != nil {
		declaration := symbol.ValueDeclaration
		if declaration != nil && ast.IsVariableDeclaration(declaration) &&
			coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) && declaration.Initializer() != nil {
			return skipOuterExpressions(declaration.Initializer())
		}
	}
	return value
}

func awaitedCall(expression *ast.Node) *ast.Node {
	value := skipOuterExpressions(expression)
	if value != nil && ast.IsAwaitExpression(value) {
		value = skipOuterExpressions(value.Expression())
	}
	if value != nil && ast.IsCallExpression(value) {
		return value
	}
	return nil
}

// [...ids].sort() or const ordered = list.toSorted(...): the loop visits items in a fixed order.
func SortedBeforeLoop(owner model.RepeatOwner, checker *checker.Checker) bool {
	collection := localValue(walkedCollection(owner), checker)
	if collection == nil || !ast.IsCallExpression(collection) {
		return false
	}
	callee := tsx.Unreparse(collection.Expression())
	return ast.IsPropertyAccessExpression(callee) && (callee.Name().Text() == "sort" || callee.Name().Text() == "toSorted")
}

func transactionClientTypes(name string) bool {
	return name == "EntityManager" || name == "QueryRunner" || name == "TransactionClient"
}

func transactionMethods(name string) bool {
	return name == "transaction" || name == "$transaction"
}

// A transaction callback parameter or a value typed as a transaction-scoped manager.
func PassesTransactionClient(call *ast.Node, checker *checker.Checker) bool {
	return slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		value := skipOuterExpressions(argument)
		if !ast.IsIdentifier(value) {
			return false
		}
		if symbol := checker.GetTypeAtLocation(value).Symbol(); symbol != nil && transactionClientTypes(symbol.Name) {
			return true
		}
		symbol := checker.GetSymbolAtLocation(value)
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
			return false
		}
		callback := tsx.Parent(symbol.ValueDeclaration)
		if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
			return false
		}
		opener := tsx.Parent(sharedmisc.OutermostExpression(callback))
		if !ast.IsCallExpression(opener) {
			return false
		}
		callee := tsx.Unreparse(opener.Expression())
		return ast.IsPropertyAccessExpression(callee) && transactionMethods(callee.Name().Text())
	})
}

func decoratorNames(node *ast.Node) []string {
	var names []string
	if !ast.CanHaveModifiers(node) || node.Modifiers() == nil {
		return names
	}
	for _, modifier := range tsx.WithoutReparsed(node.Modifiers().Nodes) {
		if !ast.IsDecorator(modifier) {
			continue
		}
		target := tsx.Unreparse(modifier.Expression())
		if ast.IsCallExpression(target) {
			target = tsx.Unreparse(target.Expression())
		}
		if ast.IsIdentifier(target) {
			names = append(names, target.Text())
		} else if ast.IsPropertyAccessExpression(target) {
			names = append(names, target.Name().Text())
		}
	}
	return names
}

// NestJS @Cron, @Interval and @Timeout (including project wrappers), Bull @Process,
// and the process method of a BullMQ @Processor worker.
var schedulerDecorator = jsre.MustCompile(`(?:Cron|Interval|Timeout)$|^Process$`, "")

func isScheduledMethod(method *ast.Node) bool {
	if slices.ContainsFunc(decoratorNames(method), schedulerDecorator.Test) {
		return true
	}
	parent := tsx.Parent(method)
	return ast.IsIdentifier(method.Name()) && method.Name().Text() == "process" && ast.IsClassLike(parent) &&
		slices.Contains(decoratorNames(parent), "Processor")
}

func callsMethod(caller *ast.Node, name string) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) && tsx.Unreparse(callee.Expression()).Kind == ast.KindThisKeyword &&
				callee.Name().Text() == name {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(caller)
}

// The method is a scheduled or queue-worker entry, or a same-class helper one of those calls.
func runsOnSchedule(method *ast.Node) bool {
	if isScheduledMethod(method) {
		return true
	}
	parent := tsx.Parent(method)
	if method.Name() == nil || !ast.IsIdentifier(method.Name()) || !ast.IsClassLike(parent) {
		return false
	}
	methodName := method.Name().Text()
	return slices.ContainsFunc(parent.Members(), func(member *ast.Node) bool {
		return member != method && ast.IsMethodDeclaration(member) && isScheduledMethod(member) && callsMethod(member, methodName)
	})
}

func limitOptions(name string) bool {
	return name == "take" || name == "limit" || name == "first"
}

var limitClause = jsre.MustCompile(`\blimit\b`, "i")

func sqlText(argument *ast.Node) (string, bool) {
	value := skipOuterExpressions(argument)
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		var text strings.Builder
		text.WriteString(template.Head.Text())
		for i, span := range template.TemplateSpans.Nodes {
			if i > 0 {
				text.WriteByte(' ')
			}
			text.WriteString(span.AsTemplateSpan().Literal.Text())
		}
		return text.String(), true
	}
	return "", false
}

// find({ take: 100 }), findMany({ take }) or query('... LIMIT $1'): one capped page of rows.
func isCappedQuery(call *ast.Node) bool {
	return slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		value := skipOuterExpressions(argument)
		if ast.IsObjectLiteralExpression(value) {
			return slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
				name := property.Name()
				return name != nil && !ast.IsComputedPropertyName(name) && limitOptions(name.Text())
			})
		}
		text, ok := sqlText(value)
		return ok && limitClause.Test(text)
	})
}

func scheduledBatch(owner model.RepeatOwner, checker *checker.Checker) bool {
	if collections.FindRepeatOwner(owner, checker) != nil {
		return false
	}
	method := tsx.FindAncestor(owner, ast.IsMethodDeclaration)
	source := awaitedCall(localValue(walkedCollection(owner), checker))
	return method != nil && source != nil && isCappedQuery(source) && runsOnSchedule(method)
}

func singleRecordReads(name string) bool {
	switch name {
	case "findUnique", "findUniqueOrThrow", "findFirst", "findFirstOrThrow",
		"findOne", "findOneOrFail", "findOneBy", "findOneByOrFail":
		return true
	}
	return false
}

func relationOptions(name string) bool {
	return name == "include" || name == "select" || name == "relations"
}

func loadsRelation(options *ast.Node, name string) bool {
	value := skipOuterExpressions(options)
	if ast.IsArrayLiteralExpression(value) {
		return slices.ContainsFunc(value.Elements(), func(element *ast.Node) bool {
			element = tsx.Unreparse(element)
			return ast.IsStringLiteralLike(element) && element.Text() == name
		})
	}
	return ast.IsObjectLiteralExpression(value) && slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
		key := property.Name()
		return key != nil && !ast.IsComputedPropertyName(key) && key.Text() == name
	})
}

// for (const item of order.items) where order is one record read by key with its items relation.
func childrenOfOneRecord(owner model.RepeatOwner, checker *checker.Checker) (string, bool) {
	children := skipOuterExpressions(walkedCollection(owner))
	if children == nil || !ast.IsPropertyAccessExpression(children) || !ast.IsIdentifier(tsx.Unreparse(children.Expression())) {
		return "", false
	}
	read := awaitedCall(localValue(children.Expression(), checker))
	if read == nil {
		return "", false
	}
	callee := tsx.Unreparse(read.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !singleRecordReads(callee.Name().Text()) {
		return "", false
	}
	arguments := tsx.Arguments(read)
	if len(arguments) == 0 {
		return "", false
	}
	options := skipOuterExpressions(arguments[0])
	if !ast.IsObjectLiteralExpression(options) {
		return "", false
	}
	relation := children.Name().Text()
	loaded := slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool {
		return ast.IsPropertyAssignment(property) && !ast.IsComputedPropertyName(property.Name()) &&
			relationOptions(property.Name().Text()) && loadsRelation(property.Initializer(), relation)
	})
	if !loaded {
		return "", false
	}
	return tsx.Text(ast.GetSourceFileOfNode(children), children), true
}

func loopNames(owner model.RepeatOwner) (indexes, items *jskit.Set[string]) {
	indexes = jskit.NewSet[string]()
	items = jskit.NewSet[string]()
	if isCountedFor(owner) {
		for _, declaration := range owner.Initializer().AsVariableDeclarationList().Declarations.Nodes {
			coresyntaxast.BindingNames(declaration.Name(), indexes)
		}
	}
	if ast.IsForOfStatement(owner) && ast.IsVariableDeclarationList(owner.Initializer()) {
		declarations := owner.Initializer().AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 0 {
			return indexes, items
		}
		binding := declarations[0].Name()
		walked := skipOuterExpressions(owner.Expression())
		entries := false
		if ast.IsCallExpression(walked) {
			callee := tsx.Unreparse(walked.Expression())
			entries = ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "entries"
		}
		if binding != nil && entries && ast.IsArrayBindingPattern(binding) {
			elements := binding.Elements()
			// typescript-go represents array binding holes with a nameless element.
			if len(elements) > 0 && elements[0].Name() != nil {
				coresyntaxast.BindingNames(elements[0].Name(), indexes)
			}
			if len(elements) > 1 && elements[1].Name() != nil {
				coresyntaxast.BindingNames(elements[1].Name(), items)
			}
		} else if binding != nil {
			coresyntaxast.BindingNames(binding, items)
		}
	}
	return indexes, items
}

func readsOwnField(node *ast.Node, items *jskit.Set[string], field string) bool {
	if ast.IsPropertyAccessExpression(node) {
		receiver := tsx.Unreparse(node.Expression())
		if ast.IsIdentifier(receiver) && items.Has(receiver.Text()) && node.Name().Text() == field {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return readsOwnField(child, items, field) })
}

// update(row.id, { position: index + 1 }) or { position: row.position + 1 }: each row moves to
// a slot derived from its place in the loop or its current slot, so the order of the writes matters.
func rewritesPositions(call *ast.Node, owner model.RepeatOwner) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "update" {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	values := skipOuterExpressions(arguments[len(arguments)-1])
	if !ast.IsObjectLiteralExpression(values) {
		return false
	}
	indexes, items := loopNames(owner)
	return slices.ContainsFunc(values.Properties(), func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) || property.Name() == nil || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		initializer := tsx.Unreparse(property.Initializer())
		return mentions(initializer, indexes.Has) || readsOwnField(initializer, items, property.Name().Text())
	})
}

// if (leaseLost.aborted) break: a job stops between items once it loses its lease.
func StopsOnLostLease(owner model.RepeatOwner, checker *checker.Checker) bool {
	if ast.IsFunctionLike(owner) || !ast.IsBlock(owner.Statement()) {
		return false
	}
	return slices.ContainsFunc(tsx.Statements(owner.Statement()), func(statement *ast.Node) bool {
		if !ast.IsIfStatement(statement) || !leavesLoop(statement.AsIfStatement().ThenStatement, false) {
			return false
		}
		condition := skipOuterExpressions(statement.Expression())
		if !ast.IsPropertyAccessExpression(condition) || condition.Name().Text() != "aborted" {
			return false
		}
		symbol := checker.GetTypeAtLocation(tsx.Unreparse(condition.Expression())).Symbol()
		return symbol != nil && symbol.Name == "AbortSignal"
	})
}

const reviewAdvice = "Review if the list can grow large."

// Loops that process items one at a time on purpose. The finding stays visible, with the reason it
// may be intended.
func LoopReviewReason(call *ast.Node, owner model.RepeatOwner, checker *checker.Checker, ruleID string) *string {
	if reason := LoopExecutionReason(call, owner, checker, ruleID); reason != nil {
		return reason
	}
	return SingleRecordReason(owner, checker)
}

// LoopExecutionReason covers ordering, recovery and explicit bounds. It is
// independent of estimates about the size of a single record's child list.
func LoopExecutionReason(call *ast.Node, owner model.RepeatOwner, checker *checker.Checker, ruleID string) *string {
	if owner == nil {
		return nil
	}
	if (ruleID == "orm-query-in-loop" || ruleID == "service-query-in-loop") && collections.WalksManifestMetadata(walkedCollection(owner), checker) {
		return new("This loop syncs display metadata from one package manifest. Review the round trips if the locale or image list can grow large.")
	}
	if ruleID == "orm-query-in-loop" && rewritesPositions(call, owner) {
		return new("Each row is written to a position derived from its place in the loop or its current position (a renumber or shift). Under a unique index the order of these writes matters, so a set-based rewrite must keep the same phases, for example one `UPDATE ... FROM (VALUES ...)` per phase.")
	}
	if collections.IsolatesEachItem(call, owner, checker) {
		return new("The loop can handle a failure for one item and move on. A batched version must preserve which failures let processing continue, for example by validating in bulk first or using a savepoint per item. " + reviewAdvice)
	}
	if combinator, _ := collections.PromiseCombinatorOf(owner, checker); combinator == "allSettled" {
		return new("`Promise.allSettled` runs the items at once and keeps each failure separate, so one bad item does not stop the rest. A batched version must keep that per-item error isolation. " + reviewAdvice)
	}
	if scheduledBatch(owner, checker) {
		return new("Runs in a scheduled job or queue worker over one capped page of rows (the source query has a take or limit), so the per-item cost is bounded per run. Review if the page size or the schedule frequency grows.")
	}
	return nil
}

// SingleRecordReason keeps a child loop contextual when its cost is unclear.
func SingleRecordReason(owner model.RepeatOwner, checker *checker.Checker) *string {
	if owner == nil {
		return nil
	}
	if children, ok := childrenOfOneRecord(owner, checker); ok && children != "" {
		return new("The loop walks `" + children + "`, the child rows of one record loaded by key, which usually hold a handful of entries. Review if one record can carry many children.")
	}
	return nil
}

// Iterating a fixed array literal is a handful of items known at write time, not a per-item fan-out.
func IteratesArrayLiteral(owner model.RepeatOwner) bool {
	if ast.IsForOfStatement(owner) {
		return ast.IsArrayLiteralExpression(skipOuterExpressions(owner.Expression()))
	}
	if !ast.IsFunctionLike(owner) {
		return false
	}
	parent := tsx.Parent(owner)
	iteration := skipOuterExpressions(parent)
	call := parent
	if ast.IsCallExpression(iteration) {
		call = iteration
	}
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && ast.IsArrayLiteralExpression(skipOuterExpressions(callee.Expression()))
}

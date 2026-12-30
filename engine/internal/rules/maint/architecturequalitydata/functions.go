package architecturequalitydata

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// FunctionLimits is the optional `limits` parameter of analyzeFunctions; a nil field is undefined.
type FunctionLimits struct {
	MaxDepth      *int
	MaxComplexity *int
}

// The running totals one function body accumulates while it is walked.
type functionScope struct {
	complexity int
	maxDepth   int
	// The most deeply nested branch seen so far.
	deepest *ast.Node
	// The top-level statement that added the most decisions.
	busiestStatement *ast.Node
	// Plain bail-out guards at the top of the function body, which weigh less than other branches.
	guards           int
	hasTraversalLeaf bool
	traversalOnly    bool
	loops            int
	nonLoopBranches  int
	// Set for @maintainabilityQuery methods and the arrows they invoke: the writes seen so far. nil is undefined.
	writes map[*ast.Node]bool
}

type findingSite struct {
	node    *ast.Node
	ruleId  string
	message string
}

const (
	defaultNestingLimit          = 4
	defaultBranchComplexityLimit = 15
	// A run of independent `if (...) return;` guards reads straight through, so each counts half toward the
	// limit. Past this many in one function they count in full again, so a function of twenty guards is
	// still reported. The reported number stays the plain count of decisions.
	guardWeight         = 0.5
	maxDiscountedGuards = 12
)

// Only a function that is mostly guards gets the discount; a few guards among other branches do not
// make a mixed function simpler.
func weightedComplexity(scope *functionScope) float64 {
	decisions := scope.complexity - 1
	if scope.guards*2 < decisions {
		return float64(scope.complexity)
	}
	return float64(scope.complexity) - (1-guardWeight)*float64(min(scope.guards, maxDiscountedGuards))
}

// A statement that only leaves the function or loop early when its condition holds.
func leavesEarly(statement *ast.Node) bool {
	if ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		return len(statements) == 1 && leavesEarly(statements[0])
	}
	return ast.IsReturnStatement(statement) ||
		ast.IsThrowStatement(statement) ||
		ast.IsContinueStatement(statement) ||
		ast.IsBreakStatement(statement)
}

func isBailOutGuard(statement *ast.Node) bool {
	return ast.IsIfStatement(statement) &&
		statement.AsIfStatement().ElseStatement == nil &&
		leavesEarly(statement.AsIfStatement().ThenStatement)
}

func annotatedInstanceQuery(sourceFile *ast.SourceFile, node *ast.Node, parent *ast.Node) bool {
	jsDocs := node.JSDoc(sourceFile)
	if len(jsDocs) == 0 || !ast.IsMethodDeclaration(node) || parent == nil || !ast.IsClassLike(parent) {
		return false
	}
	if modifiers := node.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindStaticKeyword {
				return false
			}
		}
	}
	for _, comment := range jsDocs {
		tags := comment.AsJSDoc().Tags
		if tags == nil {
			continue
		}
		for _, tag := range tags.Nodes {
			if tag.TagName().Text() == "maintainabilityQuery" {
				return true
			}
		}
	}
	return false
}

func writesThroughThis(target *ast.Node) bool {
	receiver := target
	for ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver) {
		receiver = ast.SkipOuterExpressions(receiver.Expression(), ast.OEKAll)
		if receiver.Kind == ast.KindThisKeyword {
			return true
		}
	}
	return false
}

func FunctionAnchor(node *ast.Node, parent *ast.Node) *ast.Node {
	if node.Name() != nil {
		return node.Name()
	}
	if parent != nil &&
		(ast.IsVariableDeclaration(parent) || ast.IsPropertyAssignment(parent)) &&
		parent.Initializer() == node {
		return parent.Name()
	}
	return node
}

// AnalyzeFunctions takes limits nil when the TS passes undefined.
func AnalyzeFunctions(sourceFile *ast.SourceFile, relativePath string, limits *FunctionLimits) []*rule.Finding {
	return AnalyzeFunctionsWithDeclarations(sourceFile, relativePath, limits, nil)
}

// AnalyzeFunctionsWithDeclarations also records classes and functions with bodies in source
// order, so size and duplicate checks can reuse the walk without retaining the whole tree.
func AnalyzeFunctionsWithDeclarations(sourceFile *ast.SourceFile, relativePath string, limits *FunctionLimits, declarations *[]*ast.Node) []*rule.Finding {
	nestingLimit := defaultNestingLimit
	if limits != nil && limits.MaxDepth != nil {
		nestingLimit = *limits.MaxDepth + 1
	}
	branchComplexityLimit := defaultBranchComplexityLimit
	if limits != nil && limits.MaxComplexity != nil {
		branchComplexityLimit = *limits.MaxComplexity + 1
	}
	findings := []*rule.Finding{}
	invokedQueryArrows := map[*ast.Node]bool{}

	// A function-level finding also records the whole function's lines, so a change anywhere inside
	// it can surface it. ok=false is the empty object.
	scopeLines := func(scopeNode *ast.Node) (startLine int, endLine int, ok bool) {
		if scopeNode == nil {
			return 0, 0, false
		}
		return tsx.ECMALine(sourceFile, tsx.Start(sourceFile, scopeNode)) + 1, tsx.ECMALine(sourceFile, scopeNode.End()) + 1, true
	}

	report := func(
		site findingSite,
		contextualReason string,
		suggestion string,
		comparison *rule.Object,
		scopeNode *ast.Node,
	) {
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, site.node))
		finding := rule.NewFinding(relativePath, line+1, character+1, site.ruleId, site.message).
			SetIf(contextualReason != "", "contextualReason", contextualReason).
			SetIf(suggestion != "", "suggestion", suggestion).
			SetIf(comparison != nil, "comparison", comparison)
		if startLine, endLine, ok := scopeLines(scopeNode); ok {
			finding.Set("rangeStartLine", startLine).Set("rangeEndLine", endLine)
		}
		findings = append(findings, finding)
	}

	var checkWriteTarget func(target *ast.Node, writes map[*ast.Node]bool)
	checkWriteTarget = func(target *ast.Node, writes map[*ast.Node]bool) {
		expression := ast.SkipOuterExpressions(target, ast.OEKAll)
		if ast.IsArrayLiteralExpression(expression) {
			for _, element := range expression.Elements() {
				checkWriteTarget(element, writes)
			}
		} else if ast.IsObjectLiteralExpression(expression) {
			for _, member := range expression.Properties() {
				if ast.IsPropertyAssignment(member) {
					checkWriteTarget(member.Initializer(), writes)
				} else if ast.IsSpreadAssignment(member) {
					checkWriteTarget(member.Expression(), writes)
				}
			}
		} else if ast.IsSpreadElement(expression) {
			checkWriteTarget(expression.Expression(), writes)
		} else if ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			checkWriteTarget(expression.AsBinaryExpression().Left, writes)
		} else if writesThroughThis(expression) && !writes[expression] {
			// A destructuring default can also be visited as an assignment expression.
			writes[expression] = true
			report(findingSite{
				node:    expression,
				ruleId:  "query-mutates-state",
				message: "This method is marked @maintainabilityQuery and writes through this. A query that changes state surprises callers who expect a read. Move the write into a separate command method that callers invoke explicitly, or remove `@maintainabilityQuery` if the write is intentional.",
			}, "", "", nil, nil)
		}
	}

	var visit func(root *ast.Node, rootScope *functionScope, rootDepth int, rootParent *ast.Node)

	// Walks one function body in its own scope, then reports the deep nesting and branch complexity
	// it found.
	enterFunction := func(node *ast.Node, body *ast.Node, scope *functionScope, parent *ast.Node) {
		var writes map[*ast.Node]bool
		if annotatedInstanceQuery(sourceFile, node, parent) {
			writes = map[*ast.Node]bool{}
		} else if invokedQueryArrows[node] && scope != nil {
			writes = scope.writes
		}
		inner := &functionScope{
			complexity:    1,
			maxDepth:      0,
			guards:        0,
			traversalOnly: true,
			loops:         0,
			writes:        writes,
		}
		// Defaults execute on invocation, but do not contribute to the body's complexity.
		tsx.ForEachChild(node, func(child *ast.Node) {
			if writes != nil && ast.IsParameterDeclaration(child) {
				parameterScope := &functionScope{
					complexity:    1,
					maxDepth:      0,
					guards:        0,
					traversalOnly: false,
					loops:         0,
					writes:        writes,
				}
				tsx.ForEachChild(child, func(part *ast.Node) {
					var partScope *functionScope
					if part == child.Name() || part == child.Initializer() {
						partScope = parameterScope
					}
					visit(part, partScope, 0, child)
				})
			} else {
				var childScope *functionScope
				if child == body {
					childScope = inner
				}
				visit(child, childScope, 0, node)
			}
		})
		if inner.maxDepth >= nestingLimit && inner.deepest != nil {
			contextualReason, suggestion := "", ""
			message := "Control flow reaches " + strconv.Itoa(inner.maxDepth) + " nested levels. "
			// Top-level bailouts don't change the decisions inside the traversal.
			if (limits == nil || limits.MaxDepth == nil) && inner.maxDepth == nestingLimit &&
				inner.nonLoopBranches-inner.guards == 1 && inner.complexity < branchComplexityLimit {
				contextualReason = guardDepthContext(inner.deepest, body)
			}
			if contextualReason != "" {
				message += contextualReason
				suggestion = "Keep the guard next to the loop operation. Revisit the nesting if the branch gains more work."
			} else {
				if inner.hasTraversalLeaf && inner.traversalOnly && inner.complexity < branchComplexityLimit {
					contextualReason = "The deepest nested loop branches retain an extreme value or enqueue an unseen item, with optional iteration guards."
				}
				suggestion, _ = nestingAdvice(inner.deepest, sourceFile)
				message += "Deep nesting hides which conditions lead to the code. Invert the outer condition into an early `continue` or `return` (a guard clause), or extract the inner block into a named function. Keep side effects and cleanup on both paths."
			}
			report(
				findingSite{
					node:    inner.deepest,
					ruleId:  "deep-control-flow",
					message: message,
				},
				contextualReason,
				suggestion,
				loopGuardComparison(inner.deepest, sourceFile),
				node,
			)
		}
		score := weightedComplexity(inner)
		exceeds := score >= defaultBranchComplexityLimit
		if limits != nil && limits.MaxComplexity != nil {
			exceeds = score > float64(*limits.MaxComplexity)
		}
		if exceeds {
			contextualReason, found := maintanalysis.TextChoiceContext(body, inner.complexity, branchComplexityLimit)
			if !found || contextualReason == "" {
				contextualReason, found = maintanalysis.PatchMappingContext(body, inner.complexity, branchComplexityLimit)
			}
			if !found || contextualReason == "" {
				contextualReason, found = architecture.ChecklistContext(body, inner.complexity, branchComplexityLimit)
			}
			if !found || contextualReason == "" {
				contextualReason, found = architecture.RouteTableContext(body, inner.complexity)
			}
			if !found {
				contextualReason = ""
			}
			suggestion, found := sectionAdvice(inner.busiestStatement, sourceFile)
			if !found {
				if ast.IsBlock(body) {
					suggestion = "Group related decisions that share an outcome. A change should simplify more than one independent guard."
				} else {
					suggestion = "Extract related conditions in this expression into a named calculation, preserving the order of evaluation."
				}
			}
			report(
				findingSite{
					node:    FunctionAnchor(node, parent),
					ruleId:  "high-branch-complexity",
					message: "This function has a branch complexity of " + strconv.Itoa(inner.complexity) + ". Many branches in one function are hard to read and to test. Extract each distinct decision into a named function, or replace a chain of mutually exclusive cases with a lookup table of handlers. Keep the behavior for unmatched cases.",
				},
				contextualReason,
				suggestion,
				nil,
				node,
			)
		}
	}

	// Notes the write a node performs inside a query method, and the arrows it invokes immediately.
	recordWrite := func(node *ast.Node, writes map[*ast.Node]bool) {
		if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			checkWriteTarget(node.AsBinaryExpression().Left, writes)
		} else if ast.IsPrefixUnaryExpression(node) &&
			(node.AsPrefixUnaryExpression().Operator == ast.KindPlusPlusToken || node.AsPrefixUnaryExpression().Operator == ast.KindMinusMinusToken) {
			checkWriteTarget(node.AsPrefixUnaryExpression().Operand, writes)
		} else if ast.IsPostfixUnaryExpression(node) &&
			(node.AsPostfixUnaryExpression().Operator == ast.KindPlusPlusToken || node.AsPostfixUnaryExpression().Operator == ast.KindMinusMinusToken) {
			checkWriteTarget(node.AsPostfixUnaryExpression().Operand, writes)
		} else if ast.IsDeleteExpression(node) {
			checkWriteTarget(node.Expression(), writes)
		} else if ast.IsForInStatement(node) || ast.IsForOfStatement(node) {
			checkWriteTarget(node.Initializer(), writes)
		} else if ast.IsCallExpression(node) {
			callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
			if ast.IsArrowFunction(callee) {
				invokedQueryArrows[callee] = true
			}
		}
	}

	// The body that makes a statement one more level of nesting, when it has one.
	nestedBodyOf := func(node *ast.Node) *ast.Node {
		if ast.IsIfStatement(node) {
			return node.AsIfStatement().ThenStatement
		}
		if ast.IsIterationStatement(node, false) {
			return node.Statement()
		}
		if ast.IsSwitchStatement(node) {
			return node.AsSwitchStatement().CaseBlock
		}
		if ast.IsCatchClause(node) {
			return node.AsCatchClause().Block
		}
		return nil
	}

	visitFunctionBodyStatements := func(body *ast.Node, scope *functionScope, depth int) {
		// Moving an isolated one-decision guard rarely makes the function easier to follow.
		mostDecisions := 1
		for _, statement := range tsx.Statements(body) {
			before := scope.complexity
			visit(statement, scope, depth, body)
			decisions := scope.complexity - before
			if decisions == 1 && isBailOutGuard(statement) {
				scope.guards++
			}
			if decisions > mostDecisions {
				mostDecisions = decisions
				scope.busiestStatement = statement
			}
		}
	}

	// Operator chains can nest thousands deep, so plain descent uses an explicit stack in
	// forEachChild order. Nested visits share the stack; each one drains only the entries above its
	// own floor.
	pendingNodes := []*ast.Node{}
	pendingScopes := []*functionScope{}
	pendingDepths := []int{}
	pendingParents := []*ast.Node{}
	pushPending := func(node *ast.Node, scope *functionScope, depth int, parent *ast.Node) {
		pendingNodes = append(pendingNodes, node)
		pendingScopes = append(pendingScopes, scope)
		pendingDepths = append(pendingDepths, depth)
		pendingParents = append(pendingParents, parent)
	}

	visitNestedStatement := func(node *ast.Node, nestedBody *ast.Node, scope *functionScope, depth int) {
		scope.complexity++
		if !ast.IsIterationStatement(node, false) {
			scope.nonLoopBranches++
		}
		nestedDepth := depth + 1
		classifyNestedTraversal(nestedDepth, scope, node, nestingLimit)
		if nestedDepth > scope.maxDepth {
			scope.maxDepth = nestedDepth
			scope.deepest = node
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			// An else-if is a sibling decision at the current depth. Let the
			// enclosing walk drain it instead of growing the call stack.
			if ast.IsIfStatement(node) && child == node.AsIfStatement().ElseStatement && ast.IsIfStatement(child) {
				pushPending(child, scope, depth, node)
				return
			}
			alternative := ast.IsIfStatement(node) && child == node.AsIfStatement().ElseStatement && !ast.IsIfStatement(child)
			inLoop := child == nestedBody && ast.IsIterationStatement(node, false)
			if inLoop {
				scope.loops++
			}
			childDepth := depth
			if child == nestedBody || alternative {
				childDepth = nestedDepth
			}
			visit(child, scope, childDepth, node)
			if inLoop {
				scope.loops--
			}
		})
	}

	// Handles one node. Function bodies and control flow recurse through visit; returns true when the
	// caller should descend into the children as plain syntax.
	enter := func(node *ast.Node, scope *functionScope, depth int, parent *ast.Node) bool {
		functionWithBody := ast.IsFunctionLike(node) && node.Body() != nil
		if declarations != nil && (functionWithBody || ast.IsClassLike(node)) {
			*declarations = append(*declarations, node)
		}
		if functionWithBody {
			enterFunction(node, node.Body(), scope, parent)
			return false
		}

		// A locally declared class can initialize fields and execute methods after the outer function
		// returns.
		if scope == nil || ast.IsClassLike(node) {
			return true
		}

		if scope.writes != nil {
			recordWrite(node, scope.writes)
		}

		if ast.IsBlock(node) && parent != nil && ast.IsFunctionLike(parent) && parent.Body() == node {
			visitFunctionBodyStatements(node, scope, depth)
			return false
		}

		nestedBody := nestedBodyOf(node)

		if nestedBody != nil {
			visitNestedStatement(node, nestedBody, scope, depth)
			return false
		}

		if ast.IsConditionalExpression(node) {
			scope.complexity++
		}
		return true
	}

	var children []*ast.Node
	visit = func(root *ast.Node, rootScope *functionScope, rootDepth int, rootParent *ast.Node) {
		floor := len(pendingNodes)
		pushPending(root, rootScope, rootDepth, rootParent)
		for len(pendingNodes) > floor {
			top := len(pendingNodes) - 1
			node := pendingNodes[top]
			scope := pendingScopes[top]
			depth := pendingDepths[top]
			parent := pendingParents[top]
			pendingNodes = pendingNodes[:top]
			pendingScopes = pendingScopes[:top]
			pendingDepths = pendingDepths[:top]
			pendingParents = pendingParents[:top]
			if !enter(node, scope, depth, parent) {
				continue
			}
			var childScope *functionScope
			if scope != nil && !ast.IsClassLike(node) {
				childScope = scope
			}
			childDepth := 0
			if childScope != nil {
				childDepth = depth
			}
			// The TS shares one module-level buffer (bufferChildren); this one belongs to the call, so parallel
			// programs never share it. It is filled and read without a nested visit in between.
			children = children[:0]
			tsx.ForEachChild(node, func(child *ast.Node) { children = append(children, child) })
			for index := len(children) - 1; index >= 0; index-- {
				child := children[index]
				// Tokens have no children and enter ignores them, so skipping them keeps the walk cheap.
				if child.Kind > ast.KindLastToken {
					pushPending(child, childScope, childDepth, node)
				}
			}
		}
	}

	visit(sourceFile.AsNode(), nil, 0, nil)
	return findings
}

func classifyNestedTraversal(nestedDepth int, scope *functionScope, node *ast.Node, nestingLimit int) {
	if nestedDepth >= nestingLimit && scope.traversalOnly {
		if nestedDepth > nestingLimit {
			scope.traversalOnly = false
		} else if architecture.TraversalLeaf(node, scope.loops) {
			scope.hasTraversalLeaf = true
		} else if !maintanalysis.LoopGuard(node, scope.loops) {
			scope.traversalOnly = false
		}
	}
}

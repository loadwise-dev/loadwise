// Package swallowed ports the swallowed-error rule: checkSwallowedErrors of lib/reliability/swallowed-errors.ts, with
// swallowed-error-helpers.ts, swallowed-rejections.ts, swallowed-storage.ts, logged-failure-context.ts and the shared
// helpers they reach. It reports one rule id, swallowed-error, and attaches no fix plan.
package swallowed

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const ruleID = "swallowed-error"

func init() {
	rule.Register(rule.Entry{
		Hook:  rel.HookFile,
		Name:  "swallowed-errors#checkSwallowedErrors",
		Unit:  "T-rel-swallowed",
		Rules: []string{ruleID},
		File:  checkSwallowedErrors,
		// standalone-sources.ts runs the same function, without a checker, on files no program holds. It asks the guard
		// alone about a file that does not parse, to list the file only when the rule would have read it.
		Standalone: true,
		Guard:      func(context *rule.Context) bool { return swallowedErrorApplies(context, rel.RelativeFile(context)) },
	})
}

var (
	javaScriptFile = regexp.MustCompile(`(?i)\.[cm]?jsx?$`)
	bundleVersion  = regexp.MustCompile(`(?i)^/\*+!?[` + javaScriptWhitespace + `]*(?:\*[` + javaScriptWhitespace + `]*)?(?:@license[` + javaScriptWhitespace + `]+)?[\w@][\w@./-]*[ \t]+v?\d+\.\d+\.\d+\b`)
	// The whole comment webpack's minifier writes when it extracts licenses; the same words in prose are authored.
	bundleLicenseNotice = regexp.MustCompile(`^/\*! For license information please see [^` + javaScriptWhitespace + `]+\.LICENSE\.txt(?:\?[^` + javaScriptWhitespace + `]*)? \*/$`)
	licenseTag          = regexp.MustCompile(`@license\b`)
	fallbackOrDefault   = regexp.MustCompile(`(?i)(?:fallback|default)`)
	cacheName           = regexp.MustCompile(`(?i)cache`)
)

const (
	parsedValueUseReason    = "A call or constructor in the try block uses the parsed value, so it can fail on its own and the fallback would hide that; confirm that is intended."
	outcomeFlagShadowReason = "Without type information a later read of the flag may be a different variable with the same name; confirm the code after the try reads this flag."
	emptyCatchMessage       = "This catch block is empty."
	loggingCatchMessage     = "This catch block only logs the error and the code after it continues."
)

var parserFunctions = map[string]bool{"JSON.parse": true, "atob": true, "decodeURI": true, "decodeURIComponent": true}

// swallow is `Swallow`: what kind of swallowed catch a clause is, and the context that keeps the finding hidden.
type swallow struct {
	kind             string
	contextualReason string
}

// reasonValue is a contextualReason as the finding carries it: an absent reason is `undefined`.
func reasonValue(contextualReason string) any {
	if contextualReason == "" {
		return rule.Undefined
	}
	return contextualReason
}

// tryParts is `{ tryBlock, catchClause, finallyBlock }` of a try statement.
func tryParts(tryStatement *ast.Node) (tryBlock *ast.Node, catchClause *ast.Node, finallyBlock *ast.Node) {
	data := tryStatement.AsTryStatement()
	return data.TryBlock, data.CatchClause, data.FinallyBlock
}

// declarationsOf is `statement.declarationList.declarations` of a variable statement.
func declarationsOf(statement *ast.Node) []*ast.Node {
	return statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
}

// declarationName is `declaration.name` when it is an identifier, nil for a binding pattern.
func declarationName(declaration *ast.Node) *ast.Node {
	if name := declaration.Name(); isIdentifierKind(name) {
		return name
	}
	return nil
}

func everyStatement(statements []*ast.Node, predicate func(statement *ast.Node) bool) bool {
	for _, statement := range statements {
		if !predicate(statement) {
			return false
		}
	}
	return true
}

// probesOptionalModule mirrors probesOptionalModule: `try { require('optional-dependency') } catch {}` is how an
// optional feature is detected.
func probesOptionalModule(tryBlock *ast.Node) bool {
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindCallExpression {
			return false
		}
		callee := node.Expression()
		if callee.Kind == ast.KindImportKeyword || isIdentifierNamed(callee, "require") {
			found = true
		}
		return false
	})
	return found
}

// continuesAfter mirrors continuesAfter: a per-item log inside a loop is a common way to keep going, so only a later
// statement in the same block counts.
func continuesAfter(tryStatement *ast.Node) bool {
	parent := parentOf(tryStatement)
	if !isBlockOrSourceFile(parent) {
		return false
	}
	statements := statementsOf(parent)
	return indexOf(statements, tryStatement) < len(statements)-1
}

// declaresWithDefault mirrors declaresWithDefault.
func declaresWithDefault(statement *ast.Node, name string) bool {
	if !isKind(statement, ast.KindVariableStatement) {
		return false
	}
	for _, declaration := range declarationsOf(statement) {
		if identifier := declarationName(declaration); identifier != nil && identifier.Text() == name && unreparse(declaration.Initializer()) != nil {
			return true
		}
	}
	return false
}

// plainAssignmentTarget is the name `name = value;` assigns, for an expression statement of that shape.
func plainAssignmentTarget(statement *ast.Node) (target string, ok bool) {
	if statement.Kind != ast.KindExpressionStatement || statement.Expression().Kind != ast.KindBinaryExpression {
		return "", false
	}
	binary := statement.Expression().AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken || binary.Left.Kind != ast.KindIdentifier {
		return "", false
	}
	return binary.Left.Text(), true
}

// plainAssignments mirrors plainAssignments: the statements of a try block, looking through blocks and ifs, when
// nothing but plain assignments to names happen. ok is false where TypeScript returns undefined.
func plainAssignments(statements []*ast.Node) (assignments []string, ok bool) {
	assignments = []string{}
	for _, statement := range statements {
		switch {
		case statement.Kind == ast.KindBlock:
			inner, innerOk := plainAssignments(statementsOf(statement))
			if !innerOk {
				return nil, false
			}
			assignments = append(assignments, inner...)
		case statement.Kind == ast.KindIfStatement && statement.AsIfStatement().ElseStatement == nil:
			inner, innerOk := plainAssignments([]*ast.Node{statement.AsIfStatement().ThenStatement})
			if !innerOk {
				return nil, false
			}
			assignments = append(assignments, inner...)
		default:
			target, isAssignment := plainAssignmentTarget(statement)
			if !isAssignment {
				return nil, false
			}
			assignments = append(assignments, target)
		}
	}
	return assignments, true
}

// assignsOverDefault mirrors assignsOverDefault: `let font = fallback; try { font = load(); } catch {}` leaves the
// declared fallback in place.
func assignsOverDefault(tryStatement *ast.Node) bool {
	tryBlock, _, _ := tryParts(tryStatement)
	targets, ok := plainAssignments(statementsOf(tryBlock))
	parent := parentOf(tryStatement)
	if !ok || len(targets) == 0 || !isKind(parent, ast.KindBlock) {
		return false
	}
	statements := statementsOf(parent)
	earlier := statements[:indexOf(statements, tryStatement)]
	for _, target := range targets {
		declared := false
		for _, statement := range earlier {
			if declaresWithDefault(statement, target) {
				declared = true
				break
			}
		}
		if !declared {
			return false
		}
	}
	return true
}

// returnsEmptyAfter mirrors returnsEmptyAfter: `try { ... } catch {} return null;` hands the caller a typed fallback
// result.
func returnsEmptyAfter(tryStatement *ast.Node) bool {
	next := nextStatement(tryStatement)
	if !isKind(next, ast.KindReturnStatement) {
		return false
	}
	expression := unreparse(next.Expression())
	if expression == nil {
		return true
	}
	value := withoutWrappers(expression)
	switch value.Kind {
	case ast.KindNullKeyword, ast.KindFalseKeyword:
		return true
	case ast.KindNumericLiteral:
		return value.Text() == "0"
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral:
		return value.Text() == ""
	case ast.KindArrayLiteralExpression:
		return len(value.AsArrayLiteralExpression().Elements.Nodes) == 0
	case ast.KindObjectLiteralExpression:
		return len(value.AsObjectLiteralExpression().Properties.Nodes) == 0
	case ast.KindIdentifier:
		return value.Text() == "undefined" || javaScriptMatch(fallbackOrDefault, value.Text())
	}
	return false
}

// returnsOnSuccess mirrors returnsOnSuccess.
func returnsOnSuccess(tryBlock *ast.Node) bool {
	owner := enclosingFunction(tryBlock)
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindReturnStatement && enclosingFunction(node) == owner {
			found = true
		}
		return false
	})
	return found
}

func hasAsyncModifier(node *ast.Node) bool {
	if node.Modifiers() == nil {
		return false
	}
	for _, modifier := range node.Modifiers().Nodes {
		if modifier.Kind == ast.KindAsyncKeyword {
			return true
		}
	}
	return false
}

// allowsUndefinedFallback mirrors allowsUndefinedFallback.
func allowsUndefinedFallback(owner *ast.Node) bool {
	returnType := declaredType(owner)
	if returnType != nil && returnType.Kind == ast.KindTypeReference &&
		isIdentifierNamed(returnType.AsTypeReferenceNode().TypeName, "Promise") &&
		ast.CanHaveModifiers(owner) && hasAsyncModifier(owner) {
		returnType = elementAt(returnType.TypeArguments(), 0)
	}
	if returnType == nil || returnType.Kind != ast.KindUnionType {
		return false
	}
	for _, member := range returnType.AsUnionTypeNode().Types.Nodes {
		if member.Kind == ast.KindUndefinedKeyword {
			return true
		}
	}
	return false
}

// hasDeclaredFallback mirrors hasDeclaredFallback: the declared return type allows the empty catch to fall through to
// undefined.
func hasDeclaredFallback(tryStatement *ast.Node) bool {
	parent := parentOf(tryStatement)
	tryBlock, _, finallyBlock := tryParts(tryStatement)
	if finallyBlock != nil || !isKind(parent, ast.KindBlock) || continuesAfter(tryStatement) {
		return false
	}
	owner := parentOf(parent)
	if !ast.IsFunctionLike(owner) || !allowsUndefinedFallback(owner) {
		return false
	}
	lastStatement := last(statementsOf(tryBlock))
	if lastStatement == nil || lastStatement.Kind != ast.KindReturnStatement || unreparse(lastStatement.Expression()) == nil {
		return false
	}
	value := withoutWrappers(unreparse(lastStatement.Expression()))
	return value.Kind != ast.KindVoidExpression && !isIdentifierNamed(value, "undefined")
}

// rejectsMissingAssignment mirrors rejectsMissingAssignment: `try { return parse(); } catch {} throw new Error()`, or a
// loop that tries each server and throws once all have failed, still lets the failure reach the caller.
func rejectsMissingAssignment(context *rule.Context, statement *ast.Node) bool {
	block := parentOf(statement)
	tryBlock, _, finallyBlock := tryParts(statement)
	if context.Checker == nil || !isKind(block, ast.KindBlock) || finallyBlock != nil || len(statementsOf(tryBlock)) != 1 {
		return false
	}
	targets, _ := plainAssignments(statementsOf(tryBlock))
	statements := statementsOf(block)
	previous := elementAt(statements, indexOf(statements, statement)-1)
	if len(targets) == 0 || previous == nil || previous.Kind != ast.KindVariableStatement {
		return false
	}
	target := targets[0]
	declaresTarget := false
	for _, entry := range declarationsOf(previous) {
		if identifier := declarationName(entry); unreparse(entry.Initializer()) == nil && identifier != nil && identifier.Text() == target {
			declaresTarget = true
		}
	}
	if !declaresTarget {
		return false
	}
	guard := nextStatement(statement)
	if !isKind(guard, ast.KindIfStatement) || !reportsFailure(guard.AsIfStatement().ThenStatement) {
		return false
	}
	condition := guard.AsIfStatement().Expression
	if condition.Kind != ast.KindBinaryExpression {
		return false
	}
	binary := condition.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken && isIdentifierNamed(binary.Left, target) &&
		isUnshadowedGlobal(context.Checker, binary.Right, "undefined")
}

// throwsAfter mirrors throwsAfter.
func throwsAfter(tryStatement *ast.Node) bool {
	body := parentOf(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	var loop *ast.Node
	if isKind(body, ast.KindBlock) && ast.IsIterationStatement(parentOf(body), false) && returnsOnSuccess(tryBlock) {
		loop = parentOf(body)
	}
	for _, statement := range []*ast.Node{tryStatement, loop} {
		if statement == nil {
			continue
		}
		if next := nextStatement(statement); next != nil && next.Kind == ast.KindThrowStatement {
			return true
		}
	}
	return false
}

// isEndlessLoop mirrors isEndlessLoop: `while (true)` and `for (;;)` can only be left by returning, so no failure falls
// through to later code.
func isEndlessLoop(loop *ast.Node) bool {
	if loop.Kind == ast.KindForStatement {
		return loop.AsForStatement().Condition == nil
	}
	return loop.Kind == ast.KindWhileStatement && loop.AsWhileStatement().Expression.Kind == ast.KindTrueKeyword
}

// retriesInLoop mirrors retriesInLoop: a polling loop that returns from the try retries after a failure, so the log is
// the per-attempt record.
func retriesInLoop(tryStatement *ast.Node) bool {
	body := parentOf(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	return isKind(body, ast.KindBlock) && isEndlessLoop(parentOf(body)) && returnsOnSuccess(tryBlock)
}

// passesToNext mirrors passesToNext: middleware that cannot prepare its extra work still passes the request on.
func passesToNext(context *rule.Context, tryStatement *ast.Node) bool {
	next := nextStatement(tryStatement)
	if next == nil {
		return false
	}
	call := callOf(next)
	if call == nil || !isIdentifierNamed(call.Expression(), "next") {
		return false
	}
	owner := enclosingFunction(tryStatement)
	if owner == nil {
		return false
	}
	for _, parameter := range parametersOf(owner) {
		if context.NodeText(parameter.Name()) == "next" {
			return true
		}
	}
	return false
}

// projectsKeys mirrors projectsKeys.
func projectsKeys(node *ast.Node) bool {
	mapAccess := node.Expression()
	projection := elementAt(argumentsOf(node), 0)
	if mapAccess.Kind != ast.KindPropertyAccessExpression || mapAccess.Name().Text() != "map" || projection == nil ||
		projection.Kind != ast.KindArrowFunction || len(parametersOf(projection)) != 1 {
		return false
	}
	body := projection.Body()
	if body.Kind != ast.KindPropertyAccessExpression || body.Expression().Kind != ast.KindIdentifier {
		return false
	}
	name := parametersOf(projection)[0].Name()
	return name.Kind == ast.KindIdentifier && body.Expression().Text() == name.Text()
}

// namesMatchCache is `calleeNames(call).some((name) => /cache/i.test(name))`.
func namesMatchCache(names []string) bool {
	for _, name := range names {
		if javaScriptMatch(cacheName, name) {
			return true
		}
	}
	return false
}

// onlyAwaitsCache mirrors onlyAwaitsCache: a cache read or write that fails falls back to the source of truth, so
// only cache calls may be awaited.
func onlyAwaitsCache(context *rule.Context, tryBlock *ast.Node) bool {
	var awaited []*ast.Node
	otherCall := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindCallExpression && !namesMatchCache(calleeNames(node)) {
			parent := parentOf(node)
			if projectsKeys(node) && isKind(parent, ast.KindCallExpression) && namesMatchCache(calleeNames(parent)) {
				return false
			}
			// Cache entries often carry an expiration timestamp.
			callee := node.Expression()
			if context.Checker == nil || callee.Kind != ast.KindPropertyAccessExpression || callee.Name().Text() != "now" ||
				!isUnshadowedGlobal(context.Checker, callee.Expression(), "Date") {
				otherCall = true
			}
		}
		if node.Kind == ast.KindAwaitExpression {
			awaited = append(awaited, withoutWrappers(node.Expression()))
		}
		return false
	})
	if otherCall || len(awaited) == 0 {
		return false
	}
	for _, expression := range awaited {
		if expression.Kind != ast.KindCallExpression || !namesMatchCache(calleeNames(expression)) {
			return false
		}
	}
	return true
}

// onlySerializesTelemetry mirrors onlySerializesTelemetry.
func onlySerializesTelemetry(tryBlock *ast.Node) bool {
	if len(statementsOf(tryBlock)) == 0 {
		return false
	}
	hasStringify := false
	hasOtherCall := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindCallExpression {
			return false
		}
		names := calleeNames(node)
		if strings.Join(names, ".") == "JSON.stringify" {
			hasStringify = true
		} else if !isLoggerReceiver(names) {
			hasOtherCall = true
		}
		return false
	})
	return hasStringify && !hasOtherCall
}

// usesErrorFallback mirrors usesErrorFallback.
func usesErrorFallback(statement *ast.Node) bool {
	tryBlock, _, _ := tryParts(statement)
	statements := statementsOf(tryBlock)
	parent := parentOf(statement)
	if !isKind(parent, ast.KindBlock) || len(statements) != 2 {
		return false
	}
	read, assignment := statements[0], statements[1]
	response := singleDeclaration(read)
	if response == nil {
		return false
	}
	value := unreparse(response.Initializer())
	if value == nil || value.Kind != ast.KindAwaitExpression || value.Expression().Kind != ast.KindCallExpression ||
		lastName(calleeNames(value.Expression())) != "json" || declarationName(response) == nil {
		return false
	}
	targets, ok := plainAssignments([]*ast.Node{assignment})
	if !ok || len(targets) == 0 || assignment.Kind != ast.KindExpressionStatement || assignment.Expression().Kind != ast.KindBinaryExpression {
		return false
	}
	field := unreparse(assignment.Expression().AsBinaryExpression().Right)
	if field.Kind != ast.KindPropertyAccessExpression || field.Expression().Kind != ast.KindIdentifier ||
		field.Expression().Text() != declarationName(response).Text() {
		return false
	}
	siblings := statementsOf(parent)
	previous := elementAt(siblings, indexOf(siblings, statement)-1)
	return previous != nil && declaresWithDefault(previous, targets[0])
}

// isParserCall mirrors isParserCall.
func isParserCall(node *ast.Node) bool {
	if node.Kind == ast.KindCallExpression {
		return parserFunctions[strings.Join(calleeNames(node), ".")]
	}
	return node.Kind == ast.KindNewExpression && isIdentifierNamed(node.Expression(), "URL")
}

// containsParser mirrors containsParser.
func containsParser(tryBlock *ast.Node) bool {
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if isParserCall(node) {
			found = true
		}
		return false
	})
	return found
}

// parseFallbackExemption mirrors parseFallbackExemption: `try { save(); return JSON.parse(raw); } catch {}`. A call
// that neither feeds the parser nor uses what it produced can fail on its own, and the fallback would hide that
// failure. One that only uses what the parser produced is probably part of the parse, but nothing proves it, so it
// makes the exemption contextual. ok is false where TypeScript returns undefined.
func parseFallbackExemption(context *rule.Context, tryBlock *ast.Node) (result exemption, ok bool) {
	parsedDeclarations := map[*ast.Node]bool{}
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindVariableDeclaration && declarationName(node) != nil {
			parsedDeclarations[node] = true
		}
		return false
	})
	parsedNames := declaredNames(tryBlock)
	// With a checker the identifier must resolve to a declaration from this try block, not a shadowing local.
	isParsedName := func(identifier *ast.Node) bool {
		if !parsedNames[identifier.Text()] {
			return false
		}
		if context.Checker == nil {
			return true
		}
		symbol := symbolOf(context.Checker, identifier)
		if symbol == nil || len(symbol.Declarations) == 0 {
			return true
		}
		for _, declaration := range symbol.Declarations {
			if parsedDeclarations[declaration] {
				return true
			}
		}
		return false
	}
	usesParsed := func(call *ast.Node) bool {
		found := false
		walkNodes(call, func(node *ast.Node) bool {
			if node.Kind == ast.KindIdentifier && isParsedName(node) {
				found = true
			}
			return false
		})
		return found
	}
	usesParsedValue := false
	unrelated := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindCallExpression && node.Kind != ast.KindNewExpression {
			return false
		}
		if isParserCall(node) {
			return false
		}
		feedsParser := ast.FindAncestorOrQuit(parentOf(node), func(ancestor *ast.Node) ast.FindAncestorResult {
			if ancestor == tryBlock {
				return ast.FindAncestorQuit
			}
			return ast.ToFindAncestorResult(isParserCall(ancestor))
		})
		if feedsParser != nil {
			return false
		}
		if usesParsed(node) {
			usesParsedValue = true
		} else {
			unrelated = true
		}
		return false
	})
	if unrelated {
		return exemption{}, false
	}
	if usesParsedValue {
		return exemption{contextualReason: parsedValueUseReason}, true
	}
	return exemption{}, true
}

// containsAwait mirrors containsAwait.
func containsAwait(tryBlock *ast.Node) bool {
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindAwaitExpression {
			found = true
		}
		return false
	})
	return found
}

// receivesParseResult mirrors receivesParseResult: the written value must come from the parser
// (`new URL(value).pathname`) or from a local the try declared for it.
func receivesParseResult(value *ast.Node, parsedNames map[string]bool) bool {
	found := false
	walkNodes(value, func(node *ast.Node) bool {
		if isParserCall(node) || (node.Kind == ast.KindIdentifier && parsedNames[node.Text()]) {
			found = true
		}
		return false
	})
	return found
}

// declaresMutableWithDefault is the `declared` of parsesIntoDeclaredVariable: an earlier `let` or `var` declares the
// target identifier with an initializer.
func declaresMutableWithDefault(earlier []*ast.Node, target *ast.Node) bool {
	if target.Kind != ast.KindIdentifier {
		return false
	}
	for _, statement := range earlier {
		if statement.Kind != ast.KindVariableStatement ||
			statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst != 0 {
			continue
		}
		for _, declaration := range declarationsOf(statement) {
			if identifier := declarationName(declaration); identifier != nil && identifier.Text() == target.Text() && unreparse(declaration.Initializer()) != nil {
				return true
			}
		}
	}
	return false
}

// parsesIntoDeclaredVariable mirrors parsesIntoDeclaredVariable: `let path = value; try { path = new URL(value).pathname;
// } catch {}` leaves the declared variable as it was when the value does not parse. Property targets are excluded
// because they may leave a half-converted object behind, and so is `let user;`, which leaves nothing usable behind. An
// unrelated call such as `save()` beside the parse could fail on its own, so that stays reported.
func parsesIntoDeclaredVariable(context *rule.Context, tryStatement *ast.Node) (exemption, bool) {
	parent := parentOf(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	if !isKind(parent, ast.KindBlock) || containsAwait(tryBlock) || !containsParser(tryBlock) {
		return exemption{}, false
	}
	result, ok := parseFallbackExemption(context, tryBlock)
	if !ok {
		return exemption{}, false
	}
	siblings := statementsOf(parent)
	earlier := siblings[:indexOf(siblings, tryStatement)]
	parsedNames := declaredNames(tryBlock)
	targets := 0
	foreignWrite := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindBinaryExpression || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			return false
		}
		binary := node.AsBinaryExpression()
		targets++
		if !receivesParseResult(binary.Right, parsedNames) {
			foreignWrite = true
		}
		if !declaresMutableWithDefault(earlier, binary.Left) {
			foreignWrite = true
		}
		return false
	})
	if targets > 0 && !foreignWrite {
		return result, true
	}
	return exemption{}, false
}

// exitsOnSuccess mirrors exitsOnSuccess: whether `return value;` or `continue` leaves the function or loop on success.
// A `break` is left out because it ends a retry or search loop rather than producing a result.
func exitsOnSuccess(tryBlock *ast.Node) bool {
	owner := enclosingFunction(tryBlock)
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if enclosingFunction(node) != owner {
			return false
		}
		if node.Kind == ast.KindReturnStatement && unreparse(node.Expression()) != nil {
			found = true
		}
		if node.Kind != ast.KindContinueStatement || node.AsContinueStatement().Label != nil {
			return false
		}
		loop := ast.FindAncestor(node, func(ancestor *ast.Node) bool { return ast.IsIterationStatement(ancestor, false) })
		if loop != nil && loop.Pos() < tryBlock.Pos() {
			found = true
		}
		return false
	})
	return found
}

// hasCodeAfter mirrors hasCodeAfter: code that follows the try, possibly after leaving enclosing blocks, is the
// alternative route.
func hasCodeAfter(tryStatement *ast.Node) bool {
	for node := tryStatement; parentOf(node) != nil && !ast.IsFunctionLike(parentOf(node)); node = parentOf(node) {
		parent := parentOf(node)
		if !isBlockOrSourceFile(parent) {
			continue
		}
		statements := statementsOf(parent)
		if indexOf(statements, node) < len(statements)-1 {
			return true
		}
	}
	return false
}

// fallsBackAfterSuccessExit mirrors fallsBackAfterSuccessExit: `try { return JSON.parse(raw); } catch {} return
// fallback;`. When the try parses input and success leaves the function or loop, the code after it only runs as the
// deliberate alternative. Without a parser, or with other calls beside it, the failure could equally be a lost side
// effect, so those stay reported. An await means the block does other work (a fetch, a read) whose failure the
// fallback would hide.
func fallsBackAfterSuccessExit(context *rule.Context, tryStatement *ast.Node) (exemption, bool) {
	tryBlock, _, finallyBlock := tryParts(tryStatement)
	if finallyBlock != nil || containsAwait(tryBlock) || !containsParser(tryBlock) {
		return exemption{}, false
	}
	if !exitsOnSuccess(tryBlock) || !hasCodeAfter(tryStatement) {
		return exemption{}, false
	}
	return parseFallbackExemption(context, tryBlock)
}

// flagUse mirrors flagUse: "read", "overwritten", or "" for a name that is neither. `return { ok: true }` names a
// property, and `ok = true; record(ok)` reads a value the catch never chose.
func flagUse(identifier *ast.Node) string {
	parent := parentOf(identifier)
	switch parent.Kind {
	case ast.KindPropertyAssignment, ast.KindPropertyAccessExpression, ast.KindVariableDeclaration:
		if parent.Name() == identifier {
			return ""
		}
	case ast.KindParameter:
		return ""
	}
	if parent.Kind == ast.KindBinaryExpression && parent.AsBinaryExpression().Left == identifier &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return "overwritten"
	}
	return "read"
}

// readsBeforeOverwrite mirrors readsBeforeOverwrite.
func readsBeforeOverwrite(statements []*ast.Node, flag string, isSameFlag func(identifier *ast.Node) bool) bool {
	outcome := ""
	for _, statement := range statements {
		walkNodes(statement, func(node *ast.Node) bool {
			if outcome != "" || node.Kind != ast.KindIdentifier || node.Text() != flag || !isSameFlag(node) {
				return false
			}
			outcome = flagUse(node)
			return outcome != ""
		})
	}
	return outcome == "read"
}

// declaresFlagFalse is the `declaredFalse` of recordsOutcomeFlag: an earlier statement declares the flag as false.
func declaresFlagFalse(earlier []*ast.Node, flag string) bool {
	for _, statement := range earlier {
		if statement.Kind != ast.KindVariableStatement {
			continue
		}
		for _, declaration := range declarationsOf(statement) {
			initializer := unreparse(declaration.Initializer())
			if identifier := declarationName(declaration); identifier != nil && identifier.Text() == flag &&
				initializer != nil && initializer.Kind == ast.KindFalseKeyword {
				return true
			}
		}
	}
	return false
}

// recordsOutcomeFlag mirrors recordsOutcomeFlag: `let success = false; try { run(); success = true; } catch { log }
// record(success);`.
func recordsOutcomeFlag(context *rule.Context, tryStatement *ast.Node) (exemption, bool) {
	parent := parentOf(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	lastStatement := last(statementsOf(tryBlock))
	if !isKind(parent, ast.KindBlock) || lastStatement == nil || lastStatement.Kind != ast.KindExpressionStatement {
		return exemption{}, false
	}
	assignment := lastStatement.Expression()
	if assignment.Kind != ast.KindBinaryExpression {
		return exemption{}, false
	}
	binary := assignment.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken || binary.Left.Kind != ast.KindIdentifier || binary.Right.Kind != ast.KindTrueKeyword {
		return exemption{}, false
	}
	flag := binary.Left.Text()
	statements := statementsOf(parent)
	index := indexOf(statements, tryStatement)
	declaredFalse := declaresFlagFalse(statements[:index], flag)
	var flagSymbol *ast.Symbol
	if context.Checker != nil {
		flagSymbol = symbolOf(context.Checker, binary.Left)
	}
	isSameFlag := func(identifier *ast.Node) bool {
		return context.Checker == nil || flagSymbol == nil || isKind(parentOf(identifier), ast.KindShorthandPropertyAssignment) ||
			symbolOf(context.Checker, identifier) == flagSymbol
	}
	later := statements[index+1:]
	if !declaredFalse || !readsBeforeOverwrite(later, flag, isSameFlag) {
		return exemption{}, false
	}
	// Without a checker a read of the same name may be a different variable, so only a name that nothing after the try
	// declares again is known to be the flag.
	mayBeShadowed := false
	if flagSymbol == nil {
		for _, statement := range later {
			if declaresAnyName(statement, map[string]bool{flag: true}) {
				mayBeShadowed = true
			}
		}
	}
	if mayBeShadowed {
		return exemption{contextualReason: outcomeFlagShadowReason}, true
	}
	return exemption{}, true
}

// exemptionsOf collects the exemptions swallowKind evaluates, in its order: browser storage, success exit, outcome
// flag, parse into a declared variable.
func exemptionsOf(context *rule.Context, tryStatement *ast.Node, tryBlock *ast.Node) []exemption {
	var exemptions []exemption
	if accepted, found := onlyTouchesBrowserStorage(context, tryBlock); found {
		exemptions = append(exemptions, accepted)
	}
	if accepted, found := fallsBackAfterSuccessExit(context, tryStatement); found {
		exemptions = append(exemptions, accepted)
	}
	if accepted, found := recordsOutcomeFlag(context, tryStatement); found {
		exemptions = append(exemptions, accepted)
	}
	if accepted, found := parsesIntoDeclaredVariable(context, tryStatement); found {
		exemptions = append(exemptions, accepted)
	}
	return exemptions
}

// swallowKind mirrors swallowKind; ok is false where TypeScript returns undefined.
func swallowKind(context *rule.Context, clause *ast.Node) (result swallow, ok bool) {
	tryStatement := parentOf(clause)
	tryBlock, _, _ := tryParts(tryStatement)
	catchBlock := clause.AsCatchClause().Block
	statements := statementsOf(catchBlock)
	if hasComment(context, catchBlock) {
		return swallow{}, false
	}
	// A comment directly above the try, such as "non-blocking", explains the catch only when it mentions error/fallback
	// handling.
	if hasExplanatoryLeadingComment(context, tryStatement.Pos()) {
		return swallow{}, false
	}
	if probesOptionalModule(tryBlock) || insideCleanupPath(tryStatement) {
		return swallow{}, false
	}
	tryStatements := statementsOf(tryBlock)
	if len(tryStatements) > 0 && everyStatement(tryStatements, isCleanupCall) {
		return swallow{}, false
	}
	if assignsOverDefault(tryStatement) || throwsAfter(tryStatement) || returnsEmptyAfter(tryStatement) ||
		rejectsMissingAssignment(context, tryStatement) {
		return swallow{}, false
	}
	if retriesInLoop(tryStatement) || passesToNext(context, tryStatement) {
		return swallow{}, false
	}
	exemptions := exemptionsOf(context, tryStatement, tryBlock)
	for _, accepted := range exemptions {
		if accepted.contextualReason == "" {
			return swallow{}, false
		}
	}
	exemptionReason := ""
	if len(exemptions) > 0 {
		exemptionReason = exemptions[0].contextualReason
	}
	if onlyAwaitsCache(context, tryBlock) || onlySerializesTelemetry(tryBlock) {
		return swallow{}, false
	}
	if len(statements) == 0 {
		if hasDeclaredFallback(tryStatement) || usesErrorFallback(tryStatement) {
			return swallow{}, false
		}
		return swallow{kind: "empty", contextualReason: exemptionReason}, true
	}
	if everyStatement(statements, isLoggingCall) && continuesAfter(tryStatement) && !logExplainsFallback(statements) {
		if exemptionReason == "" {
			exemptionReason = loggedFailureContext(context, clause)
		}
		return swallow{kind: "logs", contextualReason: exemptionReason}, true
	}
	return swallow{}, false
}

// hasBundleBanner mirrors hasBundleBanner: preserved version banners and bundler license references identify copied
// builds. A plain license comment or mention is also common in authored JavaScript, so it is insufficient by itself.
func hasBundleBanner(context *rule.Context, file string) bool {
	if !javaScriptMatch(javaScriptFile, file) {
		return false
	}
	position := 0
	if strings.HasPrefix(context.Text, "#!") {
		position = strings.IndexByte(context.Text, '\n') + 1
	}
	for first := range scanner.GetLeadingCommentRanges(nil, context.Text, position) {
		comment := context.Text[first.Pos():first.End()]
		return javaScriptMatch(bundleLicenseNotice, comment) ||
			(javaScriptMatch(bundleVersion, comment) && (strings.HasPrefix(comment, "/*!") || javaScriptMatch(licenseTag, comment)))
	}
	return false
}

// swallowedErrorApplies mirrors swallowedErrorApplies with its isGenerated argument omitted.
func swallowedErrorApplies(context *rule.Context, file string) bool {
	return testPathKind(file) == "" &&
		testPathKindInProject(context, context.FileName()) == "" &&
		!javaScriptMatch(vendoredFolder, normalizeSlashes(file)) &&
		!hasBundleBanner(context, file) &&
		!generatedSource(context.File, file)
}

// checkSwallowedErrors mirrors checkSwallowedErrors(sourceFile, file, undefined, checker).
func checkSwallowedErrors(context *rule.Context) {
	file := rel.RelativeFile(context)
	if !swallowedErrorApplies(context, file) {
		return
	}
	walkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindCatchClause:
			if result, ok := swallowKind(context, node); ok {
				context.Emit(catchFinding(context, node, file, result))
			}
		case ast.KindCallExpression:
			if finding := swallowedRejection(context, node, file); finding != nil {
				context.Emit(finding)
			}
		}
		return false
	})
}

// catchFinding builds the finding checkSwallowedErrors pushes for a swallowed catch clause.
func catchFinding(context *rule.Context, clause *ast.Node, file string, result swallow) *rule.Finding {
	line, character := tsx.ECMALineAndCharacter(context.File, context.Start(clause))
	message := emptyCatchMessage
	if result.kind != "empty" {
		message = loggingCatchMessage
	}
	finding := rule.NewFinding(file, line+1, character+1, ruleID, message+advice)
	finding.Set("contextualReason", reasonValue(result.contextualReason))
	return finding
}

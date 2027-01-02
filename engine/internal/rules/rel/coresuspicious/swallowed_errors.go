package coresuspicious

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	sharedcoreresource "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	javaScriptFile = jsre.MustCompile(`\.[cm]?jsx?$`, "i")
	bundleVersion  = jsre.MustCompile(`^\/\*+!?\s*(?:\*\s*)?(?:@license\s+)?[\w@][\w@./-]*[ \t]+v?\d+\.\d+\.\d+\b`, "i")
	// The whole comment webpack's minifier writes when it extracts licenses; the same words in prose are authored.
	bundleLicenseNotice = jsre.MustCompile(`^\/\*! For license information please see \S+\.LICENSE\.txt(?:\?\S*)? \*\/$`, "")
	licenseTag          = jsre.MustCompile(`@license\b`, "")
	fallbackOrDefault   = jsre.MustCompile(`(?:fallback|default)`, "i")
	cacheName           = jsre.MustCompile(`cache`, "i")
	thisLoggerName      = jsre.MustCompile(`^_?(?:logger|log)$`, "i")
)

const (
	parsedValueUseReason    = "A call or constructor in the try block uses the parsed value, so it can fail on its own and the fallback would hide that; confirm that is intended."
	outcomeFlagShadowReason = "Without type information a later read of the flag may be a different variable with the same name; confirm the code after the try reads this flag."
	missingValueEvidence    = "When the try block fails, the variable it should have set stays undefined, and the next use of it reads a property, so the code still ends in a TypeError that says nothing about the real cause."
	emptyCatchMessage       = "This catch block is empty."
	loggingCatchMessage     = "This catch block only logs the error and the code after it continues."
)

type swallowKindName string

const (
	swallowEmpty swallowKindName = "empty"
	swallowLogs  swallowKindName = "logs"
)

// swallow is `Swallow`: what kind of swallowed catch a clause is, and the context that keeps the finding hidden. An
// empty contextualReason is the missing key.
type swallow struct {
	kind             swallowKindName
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
	if name := declaration.Name(); name != nil && name.Kind == ast.KindIdentifier {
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

// `try { require('optional-dependency') } catch {}` is how an optional feature is detected.
func probesOptionalModule(tryBlock *ast.Node) bool {
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindCallExpression {
			return false
		}
		callee := expressionOf(node)
		if callee.Kind == ast.KindImportKeyword || isIdentifierNamed(callee, "require") {
			found = true
		}
		return false
	})
	return found
}

// A per-item log inside a loop is a common way to keep going, so only a later statement in the same
// block counts.
func continuesAfter(tryStatement *ast.Node) bool {
	parent := tsx.Parent(tryStatement)
	if !isBlockOrSourceFile(parent) {
		return false
	}
	statements := tsx.Statements(parent)
	return indexOf(statements, tryStatement) < len(statements)-1
}

func declaresWithDefault(statement *ast.Node, name string) bool {
	if !isKind(statement, ast.KindVariableStatement) {
		return false
	}
	for _, declaration := range declarationsOf(statement) {
		if identifier := declarationName(declaration); identifier != nil && identifier.Text() == name && tsx.Unreparse(declaration.Initializer()) != nil {
			return true
		}
	}
	return false
}

// plainAssignmentTarget is the name `name = value;` assigns, for an expression statement of that shape.
func plainAssignmentTarget(statement *ast.Node) (target string, ok bool) {
	if statement.Kind != ast.KindExpressionStatement || expressionOf(statement).Kind != ast.KindBinaryExpression {
		return "", false
	}
	binary := expressionOf(statement).AsBinaryExpression()
	left := tsx.Unreparse(binary.Left)
	if binary.OperatorToken.Kind != ast.KindEqualsToken || left.Kind != ast.KindIdentifier {
		return "", false
	}
	return left.Text(), true
}

// Statements of a try block, looking through blocks and ifs, when nothing but plain assignments to
// names happen. ok is false where TypeScript returns undefined.
func plainAssignments(statements []*ast.Node) (assignments []string, ok bool) {
	assignments = []string{}
	for _, statement := range statements {
		switch {
		case statement.Kind == ast.KindBlock:
			inner, innerOk := plainAssignments(tsx.Statements(statement))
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

// `let font = fallback; try { font = load(); } catch {}`: the failure leaves the declared fallback
// in place.
func assignsOverDefault(tryStatement *ast.Node) bool {
	tryBlock, _, _ := tryParts(tryStatement)
	targets, ok := plainAssignments(tsx.Statements(tryBlock))
	parent := tsx.Parent(tryStatement)
	if !ok || len(targets) == 0 || !isKind(parent, ast.KindBlock) {
		return false
	}
	statements := tsx.Statements(parent)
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

// `try { ... } catch {} return null;`: the caller receives a typed fallback result.
func returnsEmptyAfter(tryStatement *ast.Node) bool {
	next := coreresource2.NextStatement(tryStatement)
	if !isKind(next, ast.KindReturnStatement) {
		return false
	}
	expression := tsx.Unreparse(next.Expression())
	if expression == nil {
		return true
	}
	value := coreresource2.WithoutWrappers(expression)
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
		return value.Text() == "undefined" || fallbackOrDefault.Test(value.Text())
	}
	return false
}

// A Next.js page loader can report a failed enrichment and return fewer props.
// Both paths must render the page. Logging a failure and returning after a write alone still warns.
func returnsReducedPageProps(tryStatement *ast.Node) bool {
	fallback := returnedPageProps(coreresource2.NextStatement(tryStatement))
	if fallback == nil {
		return false
	}
	tryBlock, _, finallyBlock := tryParts(tryStatement)
	if finallyBlock != nil {
		return false
	}
	owner := tsx.Parent(tsx.Parent(tryStatement))
	if isKind(owner, ast.KindArrowFunction) || isKind(owner, ast.KindFunctionExpression) {
		owner = tsx.Parent(owner)
	}
	if !isKind(owner, ast.KindVariableDeclaration) && !isKind(owner, ast.KindFunctionDeclaration) {
		return false
	}
	if !isIdentifierNamed(owner.Name(), "getServerSideProps") && !isIdentifierNamed(owner.Name(), "getStaticProps") {
		return false
	}
	if ast.GetCombinedModifierFlags(owner)&ast.ModifierFlagsExport == 0 {
		return false
	}
	statements := tsx.Statements(tryBlock)
	success := returnedPageProps(last(statements))
	if len(success) <= len(fallback) {
		return false
	}
	// Allow local props preparation, but a standalone operation may have failed before rendering.
	for _, statement := range statements[:len(statements)-1] {
		if !isPagePropsPreparation(statement) {
			return false
		}
	}
	for name := range fallback {
		if !success[name] {
			return false
		}
	}
	return true
}

func isPagePropsPreparation(statement *ast.Node) bool {
	if ast.IsVariableStatement(statement) {
		return true
	}
	if coreresource2.IsLoggingCall(statement) {
		return !containsAwait(statement)
	}
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil || containsAwait(statement) {
		return false
	}
	branch := statement.AsIfStatement().ThenStatement
	if ast.IsBlock(branch) {
		statements := tsx.Statements(branch)
		if len(statements) != 1 {
			return false
		}
		branch = statements[0]
	}
	if !ast.IsReturnStatement(branch) {
		return false
	}
	result := sharedmisc.UnwrapExpression(branch.Expression())
	if !isKind(result, ast.KindObjectLiteralExpression) || len(result.Properties()) != 1 {
		return false
	}
	property := result.Properties()[0]
	return ast.IsPropertyAssignment(property) && (isIdentifierNamed(property.Name(), "props") ||
		(isIdentifierNamed(property.Name(), "notFound") && isKind(property.Initializer(), ast.KindTrueKeyword)))
}

func returnedPageProps(statement *ast.Node) map[string]bool {
	if !isKind(statement, ast.KindReturnStatement) {
		return nil
	}
	result := sharedmisc.UnwrapExpression(statement.Expression())
	if !isKind(result, ast.KindObjectLiteralExpression) || len(result.Properties()) != 1 {
		return nil
	}
	property := result.Properties()[0]
	if !ast.IsPropertyAssignment(property) || !isIdentifierNamed(property.Name(), "props") {
		return nil
	}
	props := sharedmisc.UnwrapExpression(property.Initializer())
	if !isKind(props, ast.KindObjectLiteralExpression) {
		return nil
	}
	names := make(map[string]bool, len(props.Properties()))
	for _, entry := range props.Properties() {
		if !ast.IsPropertyAssignment(entry) && !ast.IsShorthandPropertyAssignment(entry) {
			return nil
		}
		name := entry.Name()
		if !isKind(name, ast.KindIdentifier) || names[name.Text()] {
			return nil
		}
		names[name.Text()] = true
	}
	return names
}

func returnsOnSuccess(tryBlock *ast.Node) bool {
	owner := coresyntaxast.EnclosingFunction(tryBlock)
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindReturnStatement && coresyntaxast.EnclosingFunction(node) == owner {
			found = true
		}
		return false
	})
	return found
}

func allowsUndefinedFallback(owner *ast.Node) bool {
	returnType := tsx.DeclaredType(owner)
	if returnType != nil && returnType.Kind == ast.KindTypeReference &&
		isIdentifierNamed(returnType.AsTypeReferenceNode().TypeName, "Promise") &&
		ast.CanHaveModifiers(owner) && coresyntaxast.IsAsyncFunction(owner) {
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

// The declared return type allows the empty catch to fall through to undefined.
func hasDeclaredFallback(tryStatement *ast.Node) bool {
	parent := tsx.Parent(tryStatement)
	tryBlock, _, finallyBlock := tryParts(tryStatement)
	if finallyBlock != nil || !isKind(parent, ast.KindBlock) || continuesAfter(tryStatement) {
		return false
	}
	owner := tsx.Parent(parent)
	if !ast.IsFunctionLike(owner) || !allowsUndefinedFallback(owner) {
		return false
	}
	lastStatement := last(tsx.Statements(tryBlock))
	if lastStatement == nil || lastStatement.Kind != ast.KindReturnStatement || tsx.Unreparse(lastStatement.Expression()) == nil {
		return false
	}
	value := coreresource2.WithoutWrappers(tsx.Unreparse(lastStatement.Expression()))
	return value.Kind != ast.KindVoidExpression && !isIdentifierNamed(value, "undefined")
}

// `try { return parse(); } catch {} throw new Error()`, or a loop that tries each server and throws
// once all have
// failed: the failure still reaches the caller.
func rejectsMissingAssignment(context *rule.Context, statement *ast.Node) bool {
	block := tsx.Parent(statement)
	tryBlock, _, finallyBlock := tryParts(statement)
	if context.Checker == nil || !isKind(block, ast.KindBlock) || finallyBlock != nil || len(tsx.Statements(tryBlock)) != 1 {
		return false
	}
	targets, _ := plainAssignments(tsx.Statements(tryBlock))
	statements := tsx.Statements(block)
	previous := elementAt(statements, indexOf(statements, statement)-1)
	if len(targets) == 0 || previous == nil || previous.Kind != ast.KindVariableStatement {
		return false
	}
	target := targets[0]
	declaresTarget := false
	for _, entry := range declarationsOf(previous) {
		if identifier := declarationName(entry); tsx.Unreparse(entry.Initializer()) == nil && identifier != nil && identifier.Text() == target {
			declaresTarget = true
		}
	}
	if !declaresTarget {
		return false
	}
	guard := coreresource2.NextStatement(statement)
	if !isKind(guard, ast.KindIfStatement) || !coreresource2.ReportsFailure(guard.AsIfStatement().ThenStatement) {
		return false
	}
	condition := tsx.Unreparse(guard.AsIfStatement().Expression)
	if condition.Kind != ast.KindBinaryExpression {
		return false
	}
	binary := condition.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken && isIdentifierNamed(tsx.Unreparse(binary.Left), target) &&
		coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(binary.Right), "undefined", context.Checker)
}

func throwsAfter(tryStatement *ast.Node) bool {
	body := tsx.Parent(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	var loop *ast.Node
	if isKind(body, ast.KindBlock) && ast.IsIterationStatement(tsx.Parent(body), false) && returnsOnSuccess(tryBlock) {
		loop = tsx.Parent(body)
	}
	for _, statement := range []*ast.Node{tryStatement, loop} {
		if statement == nil {
			continue
		}
		if next := coreresource2.NextStatement(statement); next != nil && next.Kind == ast.KindThrowStatement {
			return true
		}
	}
	return false
}

// `while (true)` / `for (;;)`: the loop can only be left by returning, so no failure falls through
// to later code.
func isEndlessLoop(loop *ast.Node) bool {
	if loop.Kind == ast.KindForStatement {
		return loop.AsForStatement().Condition == nil
	}
	return loop.Kind == ast.KindWhileStatement && tsx.Unreparse(loop.AsWhileStatement().Expression).Kind == ast.KindTrueKeyword
}

// A polling loop that returns from the try retries after a failure, so the log is the per-attempt
// record.
func retriesInLoop(tryStatement *ast.Node) bool {
	body := tsx.Parent(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	return isKind(body, ast.KindBlock) && isEndlessLoop(tsx.Parent(body)) && returnsOnSuccess(tryBlock)
}

// `(req, res, next) => { try { prepare(); } catch { log } next(); }`: middleware that cannot
// prepare its extra work still passes the request on.
func passesToNext(context *rule.Context, tryStatement *ast.Node) bool {
	next := coreresource2.NextStatement(tryStatement)
	if next == nil {
		return false
	}
	call := coreresource2.CallOf(next)
	if call == nil || !isIdentifierNamed(expressionOf(call), "next") {
		return false
	}
	owner := coresyntaxast.EnclosingFunction(tryStatement)
	if owner == nil {
		return false
	}
	for _, parameter := range tsx.Parameters(owner) {
		if context.NodeText(parameter.Name()) == "next" {
			return true
		}
	}
	return false
}

// A cache read or write that fails falls back to the source of truth, so only cache calls may be
// awaited.
func projectsKeys(node *ast.Node) bool {
	mapAccess := expressionOf(node)
	projection := elementAt(tsx.Arguments(node), 0)
	if mapAccess.Kind != ast.KindPropertyAccessExpression || mapAccess.Name().Text() != "map" || projection == nil ||
		projection.Kind != ast.KindArrowFunction || len(tsx.Parameters(projection)) != 1 {
		return false
	}
	body := projection.Body()
	if body.Kind != ast.KindPropertyAccessExpression || expressionOf(body).Kind != ast.KindIdentifier {
		return false
	}
	name := tsx.Parameters(projection)[0].Name()
	return name.Kind == ast.KindIdentifier && expressionOf(body).Text() == name.Text()
}

// namesMatchCache is `calleeNames(call).some((name) => /cache/i.test(name))`.
func namesMatchCache(names []string) bool {
	for _, name := range names {
		if cacheName.Test(name) {
			return true
		}
	}
	return false
}

// A corrupt entry can be a cache miss. Only accept a parse of a local
// cache read, so a separate payload or reviver still reports.
func decodesCacheRead(context *rule.Context, call *ast.Node, awaited []*ast.Node) bool {
	if context.Checker == nil || len(awaited) == 0 || !isJSONParser(context, call.Expression()) {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) != 1 || !ast.IsIdentifier(args[0]) {
		return false
	}
	value := sharedmisc.ConstInitializer(args[0], context.Checker)
	if !isKind(value, ast.KindAwaitExpression) {
		return false
	}
	read := coreresource2.WithoutWrappers(value.Expression())
	if !ast.IsCallExpression(read) || !slices.Contains(awaited, read) {
		return false
	}
	member, known := coresyntaxast.MemberAccess(read.Expression())
	return known && member.Name == "get"
}

func onlyAwaitsCache(context *rule.Context, tryBlock *ast.Node) bool {
	var awaited []*ast.Node
	var refresh *ast.Node
	otherCacheOperation := false
	decoded := false
	otherConstructor := false
	otherCall := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if ast.IsNewExpression(node) && context.Checker != nil && !coresyntaxast.IsUnshadowedGlobal(node.Expression(), "Date", context.Checker) {
			otherConstructor = true
		}
		if ast.IsCallExpression(node) && namesMatchCache(coreresource2.CalleeNames(node)) {
			if len(awaited) == 0 || awaited[0] != node {
				if !decoded || refresh != nil || !isKind(tsx.Parent(node), ast.KindExpressionStatement) {
					otherCacheOperation = true
				}
				refresh = node
			}
		} else if ast.IsCallExpression(node) {
			parent := tsx.Parent(node)
			if projectsKeys(node) && isKind(parent, ast.KindCallExpression) && namesMatchCache(coreresource2.CalleeNames(parent)) {
				return false
			}
			// Cache entries often carry an expiration timestamp.
			callee := expressionOf(node)
			if decodesCacheRead(context, node, awaited) {
				decoded = true
				return false
			}
			if decoded {
				if coreresource2.IsLoggingCall(node) {
					return false
				}
				binding := coresyntaxast.ImportedMember(callee, context.Checker)
				if binding != nil && binding.Module == "date-fns" && binding.Exported != nil && *binding.Exported == "isPast" {
					return false
				}
			}
			if context.Checker == nil || callee.Kind != ast.KindPropertyAccessExpression || callee.Name().Text() != "now" ||
				!coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "Date", context.Checker) {
				otherCall = true
			}
		}
		if node.Kind == ast.KindAwaitExpression {
			awaited = append(awaited, coreresource2.WithoutWrappers(expressionOf(node)))
		}
		return false
	})
	if otherCall || len(awaited) == 0 {
		return false
	}
	for _, expression := range awaited {
		if expression.Kind != ast.KindCallExpression || !namesMatchCache(coreresource2.CalleeNames(expression)) {
			return false
		}
	}
	if !decoded {
		return true
	}
	if otherCacheOperation || len(awaited) != 1 {
		return false
	}
	// The fallback may follow an optional cache-enabled guard.
	statement := tsx.Parent(tryBlock)
	if block := tsx.Parent(statement); isKind(block, ast.KindBlock) && isKind(tsx.Parent(block), ast.KindIfStatement) &&
		last(tsx.Statements(block)) == statement {
		statement = tsx.Parent(block)
	}
	fallback := coreresource2.NextStatement(statement)
	if otherConstructor || !isKind(fallback, ast.KindReturnStatement) || fallback.Expression() == nil || !returnsOnSuccess(tryBlock) {
		return false
	}
	// A stale entry may trigger the same refresh used on a miss. A cache-like
	// name alone does not make an additional operation safe to ignore.
	return refresh == nil || (ast.IsCallExpression(fallback.Expression()) &&
		context.NodeText(refresh.Expression()) == context.NodeText(fallback.Expression().Expression()))
}

// isLoggerReceiver is `loggerNames.has(names[0]) || (names[0] === 'this' && /^_?(?:logger|log)$/i.test(names[1] ?? ""))`.
func isLoggerReceiver(names []string) bool {
	if len(names) == 0 {
		return false
	}
	return coreresource2.LoggerNames[names[0]] || (names[0] == "this" && thisLoggerName.Test(nameAt(names, 1)))
}

func onlySerializesTelemetry(tryBlock *ast.Node) bool {
	if len(tsx.Statements(tryBlock)) == 0 {
		return false
	}
	hasStringify := false
	hasOtherCall := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindCallExpression {
			return false
		}
		names := coreresource2.CalleeNames(node)
		if strings.Join(names, ".") == "JSON.stringify" {
			hasStringify = true
		} else if !isLoggerReceiver(names) {
			hasOtherCall = true
		}
		return false
	})
	return hasStringify && !hasOtherCall
}

func usesErrorFallback(statement *ast.Node) bool {
	tryBlock, _, _ := tryParts(statement)
	statements := tsx.Statements(tryBlock)
	parent := tsx.Parent(statement)
	if !isKind(parent, ast.KindBlock) || len(statements) != 2 {
		return false
	}
	read, assignment := statements[0], statements[1]
	if read.Kind != ast.KindVariableStatement || len(declarationsOf(read)) != 1 {
		return false
	}
	response := declarationsOf(read)[0]
	value := tsx.Unreparse(response.Initializer())
	if value == nil || value.Kind != ast.KindAwaitExpression || expressionOf(value).Kind != ast.KindCallExpression ||
		lastName(coreresource2.CalleeNames(expressionOf(value))) != "json" || declarationName(response) == nil {
		return false
	}
	targets, ok := plainAssignments([]*ast.Node{assignment})
	if !ok || len(targets) == 0 || assignment.Kind != ast.KindExpressionStatement || expressionOf(assignment).Kind != ast.KindBinaryExpression {
		return false
	}
	field := tsx.Unreparse(expressionOf(assignment).AsBinaryExpression().Right)
	if field.Kind != ast.KindPropertyAccessExpression || expressionOf(field).Kind != ast.KindIdentifier ||
		expressionOf(field).Text() != declarationName(response).Text() {
		return false
	}
	siblings := tsx.Statements(parent)
	previous := elementAt(siblings, indexOf(siblings, statement)-1)
	return previous != nil && declaresWithDefault(previous, targets[0])
}

func containsParser(context *rule.Context, tryBlock *ast.Node) bool {
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		found = isParserCall(context, node)
		return found
	})
	return found
}

func isJSONParser(context *rule.Context, callee *ast.Node) bool {
	member, known := coresyntaxast.MemberAccess(callee)
	if !known || member.Name != "parse" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(member.Receiver)
	return ast.IsIdentifier(receiver) && coresyntaxast.IsGlobalNamed(receiver, "JSON", context.Checker)
}

func isParserCall(context *rule.Context, node *ast.Node) bool {
	switch node.Kind {
	case ast.KindNewExpression:
		constructor := sharedmisc.UnwrapExpression(node.Expression())
		return ast.IsIdentifier(constructor) && coresyntaxast.IsGlobalNamed(constructor, "URL", context.Checker)
	case ast.KindCallExpression:
		callee := sharedmisc.UnwrapExpression(node.Expression())
		if !ast.IsIdentifier(callee) {
			return isJSONParser(context, callee)
		}
		switch callee.Text() {
		case "atob", "decodeURI", "decodeURIComponent":
			return coresyntaxast.IsGlobalNamed(callee, callee.Text(), context.Checker)
		}
	}
	return false
}

// `try { save(); return JSON.parse(raw); } catch {}`: a call that neither feeds the parser nor uses what it
// produced can fail on its own, and the fallback would hide that failure. One that only uses what the parser
// produced is probably part of the parse, but nothing proves it, so it makes the exemption contextual. Nil where
// TypeScript returns undefined.
func parseFallbackExemption(context *rule.Context, tryBlock *ast.Node) *coreresource2.Exemption {
	parsedDeclarations := map[*ast.Node]bool{}
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindVariableDeclaration && declarationName(node) != nil {
			parsedDeclarations[node] = true
		}
		return false
	})
	parsedNames := coreresource2.DeclaredNames(tryBlock)
	// With a checker the identifier must resolve to a declaration from this try block, not a shadowing local.
	isParsedName := func(identifier *ast.Node) bool {
		if !parsedNames[identifier.Text()] {
			return false
		}
		if context.Checker == nil {
			return true
		}
		symbol := sharedmisc.SymbolOf(identifier, context.Checker)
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
		if isParserCall(context, node) {
			return false
		}
		feedsParser := ast.FindAncestorOrQuit(tsx.Parent(node), func(ancestor *ast.Node) ast.FindAncestorResult {
			if ancestor == tryBlock {
				return ast.FindAncestorQuit
			}
			return ast.ToFindAncestorResult(isParserCall(context, ancestor))
		})
		if feedsParser != nil {
			return false
		}
		if cannotFail(context, node) {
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
		return nil
	}
	if usesParsedValue {
		return &coreresource2.Exemption{ContextualReason: parsedValueUseReason}
	}
	return &coreresource2.Exemption{}
}

// The shared reason for a try block that parses says the logged failure may only mean that no valid value was
// supplied. Beside an await or a call that has nothing to do with the parse, the failure can be that call's.
// Neither that nor any other excuse for going on holds when the code then fails on the missing value.
func loggedFailureReason(context *rule.Context, clause *ast.Node) string {
	if failsOnMissingValue(context, tsx.Parent(clause)) {
		return ""
	}
	tryBlock, _, _ := tryParts(tsx.Parent(clause))
	if containsParser(context, tryBlock) {
		if exemption := parseFallbackExemption(context, tryBlock); containsAwait(tryBlock) || exemption == nil || exemption.ContextualReason != "" {
			return ""
		}
	}
	reason, _ := coreresource2.LoggedFailureContext(clause, context.Checker)
	return reason
}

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

// The written value must come from the parser (`new URL(value).pathname`) or from a local the try declared for it.
func receivesParseResult(context *rule.Context, value *ast.Node, parsedNames map[string]bool) bool {
	found := false
	walkNodes(value, func(node *ast.Node) bool {
		if isParserCall(context, node) || (node.Kind == ast.KindIdentifier && parsedNames[node.Text()]) {
			found = true
		}
		return found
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
			if identifier := declarationName(declaration); identifier != nil && identifier.Text() == target.Text() && tsx.Unreparse(declaration.Initializer()) != nil {
				return true
			}
		}
	}
	return false
}

// `let path = value; try { path = new URL(value).pathname; } catch {}`: a value that does not parse
// leaves the declared variable as it was. Property targets are excluded because they may leave a
// half-converted object behind, and so is `let user;`, which leaves nothing usable behind. An unrelated call such
// as `save()` beside the parse could fail on its own, so that stays reported.
func parsesIntoDeclaredVariable(context *rule.Context, tryStatement *ast.Node) *coreresource2.Exemption {
	parent := tsx.Parent(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	if !isKind(parent, ast.KindBlock) || containsAwait(tryBlock) || !containsParser(context, tryBlock) {
		return nil
	}
	exemption := parseFallbackExemption(context, tryBlock)
	if exemption == nil {
		return nil
	}
	if optionalParseResult(context, tryStatement) {
		return &coreresource2.Exemption{ContextualReason: "Every later read of the parsed value uses optional chaining. Check whether a missing value is the intended fallback."}
	}
	siblings := tsx.Statements(parent)
	earlier := siblings[:indexOf(siblings, tryStatement)]
	parsedNames := coreresource2.DeclaredNames(tryBlock)
	targets := 0
	foreignWrite := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind != ast.KindBinaryExpression || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			return false
		}
		binary := node.AsBinaryExpression()
		targets++
		if !receivesParseResult(context, tsx.Unreparse(binary.Right), parsedNames) {
			foreignWrite = true
		}
		if !declaresMutableWithDefault(earlier, tsx.Unreparse(binary.Left)) {
			foreignWrite = true
		}
		return false
	})
	if targets > 0 && !foreignWrite {
		return exemption
	}
	return nil
}

// Whether `return value;` or `continue` leaves the function or loop on success. A `break` is left out
// because it ends a retry or search loop rather than producing a result.
func exitsOnSuccess(tryBlock *ast.Node) bool {
	owner := coresyntaxast.EnclosingFunction(tryBlock)
	found := false
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if coresyntaxast.EnclosingFunction(node) != owner {
			return false
		}
		if node.Kind == ast.KindReturnStatement && tsx.Unreparse(node.Expression()) != nil {
			found = true
		}
		if node.Kind != ast.KindContinueStatement || node.AsContinueStatement().Label != nil {
			return false
		}
		loop := tsx.FindAncestor(node, func(ancestor *ast.Node) bool { return ast.IsIterationStatement(ancestor, false) })
		if loop != nil && loop.Pos() < tryBlock.Pos() {
			found = true
		}
		return false
	})
	return found
}

// Code that follows the try, possibly after leaving enclosing blocks, is the alternative route.
func hasCodeAfter(tryStatement *ast.Node) bool {
	for node := tryStatement; tsx.Parent(node) != nil && !ast.IsFunctionLike(tsx.Parent(node)); node = tsx.Parent(node) {
		parent := tsx.Parent(node)
		if !isBlockOrSourceFile(parent) {
			continue
		}
		statements := tsx.Statements(parent)
		if indexOf(statements, node) < len(statements)-1 {
			return true
		}
	}
	return false
}

// `try { return JSON.parse(raw); } catch {} return fallback;`: when the try parses input and success
// leaves the function or loop, the code after it only runs as the deliberate alternative. Without a
// parser, or with other calls beside it, the failure could equally be a lost side effect, so those stay reported. An await means the
// block does other work (a fetch, a read) whose failure the fallback would hide.
func fallsBackAfterSuccessExit(context *rule.Context, tryStatement *ast.Node) *coreresource2.Exemption {
	tryBlock, _, finallyBlock := tryParts(tryStatement)
	if finallyBlock != nil || containsAwait(tryBlock) || !containsParser(context, tryBlock) {
		return nil
	}
	if !exitsOnSuccess(tryBlock) || !hasCodeAfter(tryStatement) {
		return nil
	}
	return parseFallbackExemption(context, tryBlock)
}

type flagUseName string

const (
	flagRead        flagUseName = "read"
	flagOverwritten flagUseName = "overwritten"
)

// `let success = false; try { run(); success = true; } catch { log } record(success);`
func recordsOutcomeFlag(context *rule.Context, tryStatement *ast.Node) *coreresource2.Exemption {
	parent := tsx.Parent(tryStatement)
	tryBlock, _, _ := tryParts(tryStatement)
	lastStatement := last(tsx.Statements(tryBlock))
	if !isKind(parent, ast.KindBlock) || lastStatement == nil || lastStatement.Kind != ast.KindExpressionStatement {
		return nil
	}
	assignment := expressionOf(lastStatement)
	if assignment.Kind != ast.KindBinaryExpression {
		return nil
	}
	binary := assignment.AsBinaryExpression()
	left := tsx.Unreparse(binary.Left)
	if binary.OperatorToken.Kind != ast.KindEqualsToken || left.Kind != ast.KindIdentifier || tsx.Unreparse(binary.Right).Kind != ast.KindTrueKeyword {
		return nil
	}
	flag := left.Text()
	statements := tsx.Statements(parent)
	index := indexOf(statements, tryStatement)
	declaredFalse := declaresFlagFalse(statements[:index], flag)
	var flagSymbol *ast.Symbol
	if context.Checker != nil {
		flagSymbol = sharedmisc.SymbolOf(left, context.Checker)
	}
	isSameFlag := func(identifier *ast.Node) bool {
		return context.Checker == nil || flagSymbol == nil || isKind(tsx.Parent(identifier), ast.KindShorthandPropertyAssignment) ||
			sharedmisc.SymbolOf(identifier, context.Checker) == flagSymbol
	}
	later := statements[index+1:]
	if !declaredFalse || !readsBeforeOverwrite(later, flag, isSameFlag) {
		return nil
	}
	// Without a checker a read of the same name may be a different variable, so only a name that nothing after the
	// try declares again is known to be the flag.
	mayBeShadowed := false
	if flagSymbol == nil {
		for _, statement := range later {
			if coreresource2.DeclaresAnyName(statement, map[string]bool{flag: true}) {
				mayBeShadowed = true
				break
			}
		}
	}
	if mayBeShadowed {
		return &coreresource2.Exemption{ContextualReason: outcomeFlagShadowReason}
	}
	return &coreresource2.Exemption{}
}

// declaresFlagFalse is the `declaredFalse` of recordsOutcomeFlag: an earlier statement declares the flag as false.
func declaresFlagFalse(earlier []*ast.Node, flag string) bool {
	for _, statement := range earlier {
		if statement.Kind != ast.KindVariableStatement {
			continue
		}
		for _, declaration := range declarationsOf(statement) {
			initializer := tsx.Unreparse(declaration.Initializer())
			if identifier := declarationName(declaration); identifier != nil && identifier.Text() == flag &&
				initializer != nil && initializer.Kind == ast.KindFalseKeyword {
				return true
			}
		}
	}
	return false
}

// `return { ok: true }` names a property, and `ok = true; record(ok)` reads a value the catch never chose.
func readsBeforeOverwrite(statements []*ast.Node, flag string, isSameFlag func(identifier *ast.Node) bool) bool {
	var outcome flagUseName
	for _, statement := range statements {
		walkNodes(statement, func(node *ast.Node) bool {
			if outcome != "" || node.Kind != ast.KindIdentifier || node.Text() != flag || !isSameFlag(node) {
				return false
			}
			outcome = flagUse(node)
			return outcome != ""
		})
	}
	return outcome == flagRead
}

// flagUse is "" where TypeScript returns undefined.
func flagUse(identifier *ast.Node) flagUseName {
	parent := tsx.Parent(identifier)
	switch parent.Kind {
	case ast.KindPropertyAssignment, ast.KindPropertyAccessExpression, ast.KindVariableDeclaration:
		if parent.Name() == identifier {
			return ""
		}
	case ast.KindParameter:
		return ""
	}
	if parent.Kind == ast.KindBinaryExpression && tsx.Unreparse(parent.AsBinaryExpression().Left) == identifier &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return flagOverwritten
	}
	return flagRead
}

// swallowKind mirrors swallowKind; ok is false where TypeScript returns undefined.
func swallowKind(context *rule.Context, clause *ast.Node) (result swallow, ok bool) {
	tryStatement := tsx.Parent(clause)
	tryBlock, _, _ := tryParts(tryStatement)
	catchBlock := clause.AsCatchClause().Block
	statements := tsx.Statements(catchBlock)
	if coreresource2.HasComment(context.File, catchBlock) {
		return swallow{}, false
	}
	// A comment directly above the try, such as "non-blocking", explains the catch only when it mentions error/fallback handling.
	if coreresource2.HasExplanatoryLeadingComment(context.File, tryStatement.Pos()) {
		return swallow{}, false
	}
	if probesOptionalModule(tryBlock) || coreresource2.InsideCleanupPath(tryStatement) {
		return swallow{}, false
	}
	tryStatements := tsx.Statements(tryBlock)
	if len(tryStatements) > 0 && everyStatement(tryStatements, coreresource2.IsCleanupCall) {
		return swallow{}, false
	}
	if assignsOverDefault(tryStatement) || throwsAfter(tryStatement) || returnsEmptyAfter(tryStatement) ||
		rejectsMissingAssignment(context, tryStatement) {
		return swallow{}, false
	}
	if retriesInLoop(tryStatement) || passesToNext(context, tryStatement) {
		return swallow{}, false
	}
	var exemptions []*coreresource2.Exemption
	for _, accepted := range []*coreresource2.Exemption{
		coreresource2.OnlyTouchesBrowserStorage(tryBlock, context.Checker),
		fallsBackAfterSuccessExit(context, tryStatement),
		recordsOutcomeFlag(context, tryStatement),
		parsesIntoDeclaredVariable(context, tryStatement),
	} {
		if accepted != nil {
			exemptions = append(exemptions, accepted)
		}
	}
	for _, accepted := range exemptions {
		if accepted.ContextualReason == "" {
			return swallow{}, false
		}
	}
	exemptionReason := ""
	if len(exemptions) > 0 {
		exemptionReason = exemptions[0].ContextualReason
	}
	if onlyAwaitsCache(context, tryBlock) || onlySerializesTelemetry(tryBlock) {
		return swallow{}, false
	}
	if len(statements) == 0 {
		if hasDeclaredFallback(tryStatement) || usesErrorFallback(tryStatement) {
			return swallow{}, false
		}
		return swallow{kind: swallowEmpty, contextualReason: exemptionReason}, true
	}
	if everyStatement(statements, coreresource2.IsLoggingCall) && continuesAfter(tryStatement) && !coreresource2.LogExplainsFallback(statements) {
		if returnsReducedPageProps(tryStatement) {
			return swallow{}, false
		}
		if exemptionReason == "" {
			exemptionReason = loggedFailureReason(context, clause)
		}
		return swallow{kind: swallowLogs, contextualReason: exemptionReason}, true
	}
	return swallow{}, false
}

// Preserved version banners and bundler license references identify copied builds. A plain license
// comment or mention is also common in authored JavaScript, so it is insufficient by itself.
func hasBundleBanner(context *rule.Context, file string) bool {
	if !javaScriptFile.Test(file) {
		return false
	}
	text := context.Text
	position := 0
	if strings.HasPrefix(text, "#!") {
		position = strings.IndexByte(text, '\n') + 1
	}
	for first := range scanner.GetLeadingCommentRanges(nil, text, position) {
		comment := text[first.Pos():first.End()]
		return bundleLicenseNotice.Test(comment) ||
			(bundleVersion.Test(comment) && (strings.HasPrefix(comment, "/*!") || licenseTag.Test(comment)))
	}
	return false
}

// SwallowedErrorApplies is swallowedErrorApplies; sourceFile is context.File and isGenerated is nil where the TS
// omits it.
func SwallowedErrorApplies(context *rule.Context, file string, isGenerated *bool) bool {
	return sharedmisc.TestPathKindOf(file) == sharedmisc.TestPathNone &&
		sharedmisc.TestPathKindInProjectOf(context, context.FileName(), nil) == sharedmisc.TestPathNone &&
		!sharedcoreresource.VendoredFolder.Test(system.NormalizeSlashes(file)) &&
		!hasBundleBanner(context, file) &&
		!generatedFile(context, file, isGenerated)
}

// generatedFile is `isGenerated ?? generatedSource(sourceFile, file)`.
func generatedFile(context *rule.Context, file string, isGenerated *bool) bool {
	if isGenerated != nil {
		return *isGenerated
	}
	return analysis.GeneratedSource(context.File, file)
}

// Escapes can spell a handler name in either an identifier or a literal key.
func mayHaveRejectionHandlers(text string) bool {
	return strings.Contains(text, "catch") || strings.Contains(text, "then") || strings.Contains(text, "\\")
}

// CheckSwallowedErrors is checkSwallowedErrors; the checker is context.Checker, nil for a standalone file.
func CheckSwallowedErrors(context *rule.Context, file string, isGenerated *bool) []*rule.Finding {
	if !SwallowedErrorApplies(context, file, isGenerated) || !mayHaveRejectionHandlers(context.Text) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	hasHandler := false
	visit := func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindCatchClause:
			hasHandler = true
			if result, ok := swallowKind(context, node); ok {
				findings = append(findings, catchFinding(context, node, file, result))
			}
		case ast.KindCallExpression:
			access := sharedmisc.UnwrapExpression(expressionOf(node))
			method, known := coresyntaxast.StaticMemberName(access)
			if !known {
				return false
			}
			callback := inlineRejectionCallback(node, method)
			if callback == nil {
				return false
			}
			// Whether an inline handler swallows a rejection can depend on imported types.
			hasHandler = true
			if finding := swallowedRejection(context, rejectionCall{node: node, access: access, callback: callback, method: method}, file); finding != nil {
				findings = append(findings, finding)
			}
		}
		return false
	}
	root := context.File.AsNode()
	if context.Scan == nil || context.Scan.Functions == nil || len(context.File.Diagnostics()) != 0 || len(context.File.JSDiagnostics()) != 0 {
		walkNodes(root, visit)
		return findings
	}
	index := context.Scan.Functions
	tsx.ForEachChild(root, func(declaration *ast.Node) {
		if !ast.IsFunctionDeclaration(declaration) || declaration.Body() == nil {
			walkNodes(declaration, visit)
			return
		}
		if !mayHaveRejectionHandlers(context.File.Text()[declaration.Pos():declaration.End()]) ||
			index.Unchanged(context.File, declaration, functioncache.NoRejectionHandlers) {
			return
		}
		hasHandler = false
		walkNodes(declaration, visit)
		if !hasHandler {
			index.Remember(context.File, declaration, functioncache.NoRejectionHandlers)
		}
	})
	return findings
}

// catchFinding builds the finding checkSwallowedErrors pushes for a swallowed catch clause.
func catchFinding(context *rule.Context, clause *ast.Node, file string, result swallow) *rule.Finding {
	line, character := tsx.ECMALineAndCharacter(context.File, context.Start(clause))
	message := emptyCatchMessage
	if result.kind != swallowEmpty {
		message = loggingCatchMessage
	}
	finding := rule.NewFinding(file, line+1, character+1, "swallowed-error", message+coreresource2.Advice)
	finding.Set("contextualReason", reasonValue(result.contextualReason))
	if result.contextualReason != "" {
		return finding
	}
	if failsOnMissingValue(context, tsx.Parent(clause)) {
		finding.Set("confidence", "confirmed").Set("confidenceReason", missingValueEvidence)
	} else if result.kind == swallowEmpty && skipsPromiseSettlement(context, tsx.Parent(clause)) {
		finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.UnsettledExecutor)
	}
	return finding
}

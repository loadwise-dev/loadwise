// Port of lib/security/route-action-predicates.ts.
package securitybindingsexpress

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopstransaction"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// A call or receiver with one of these names is taken as an auth, session or signature check.
var authName = jsre.MustCompile(`auth|session|user|login|permission|guard|protect|verify|signature|constructEvent|^require|^ensure`, "i")
var localAuthGuard = jsre.MustCompile(`^(?:auth|authenticate|authorize|(?:require|ensure|assert|check|verify|authenticate|authorize)(?:Current)?(?:User|UserId|Session|Auth|Authorization|Permission|Permissions|Signature))$`, "i")
var localsAuthName = jsre.MustCompile(`user|session|auth`, "i")

// Unambiguous ORM and driver write methods (Mongoose, MongoDB, Prisma bulk, Kysely).
var namedWriteMethods = map[string]bool{
	"updateMany":        true,
	"deleteMany":        true,
	"updateOne":         true,
	"deleteOne":         true,
	"replaceOne":        true,
	"findByIdAndUpdate": true,
	"findByIdAndDelete": true,
	"findOneAndUpdate":  true,
	"findOneAndDelete":  true,
	"findOneAndReplace": true,
	"updateTable":       true,
	"deleteFrom":        true,
}

// Writes that need a `where` object to tell them apart from `Map#delete` and the like (Prisma, Sequelize).
var whereWriteMethods = map[string]bool{"update": true, "delete": true, "upsert": true, "destroy": true}

// `db.update(table).set(...)` (Drizzle) and `knex('t').where(...).del()`.
var chainedWriteMethods = map[string]bool{"update": true, "delete": true, "del": true}
var drizzleChainNext = map[string]bool{"set": true, "where": true, "returning": true}

// localParameters is LocalParameters of route-action-predicates.ts: a set of parameter declarations, nil for
// undefined. An empty set is not nil (the TypeScript tells `new Set()` from undefined).
type localParameters map[*ast.Node]bool

// nodeText is node.getText().
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// callName is callName of route-action-predicates.ts: "" stands for undefined (every caller treats both alike).
func callName(call *ast.Node) string {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		name, _ := coresyntaxast.StaticMemberName(callee)
		return name
	}
	return ""
}

func hasWhereObject(call *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(argument))
		if !ast.IsObjectLiteralExpression(value) {
			continue
		}
		for _, property := range value.Properties() {
			if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok && name == "where" {
				return true
			}
		}
	}
	return false
}

func isChainedWrite(call *ast.Node, method string, checker *checker.Checker) bool {
	if !chainedWriteMethods[method] {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
	if ast.IsCallExpression(receiver) && knexFilters[callName(receiver)] {
		return true
	}
	if method == "delete" || method == "del" {
		builder := ResolveRouteValue(receiver, checker, false, nil)
		if ast.IsCallExpression(builder) && isKnexBuilder(builder, checker) {
			return true
		}
	}
	next := tsx.Parent(call)
	if method == "del" || len(tsx.Arguments(call)) != 1 || next == nil {
		return false
	}
	if !ast.IsPropertyAccessExpression(next) && !ast.IsElementAccessExpression(next) {
		return false
	}
	if tsx.Unreparse(next.Expression()) != call {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(next)
	return drizzleChainNext[name]
}

func isDataWrite(call *ast.Node, checker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	if method == "" {
		return false
	}
	if namedWriteMethods[method] {
		return true
	}
	if whereWriteMethods[method] && hasWhereObject(call) {
		return true
	}
	return isChainedWrite(call, method, checker)
}

func isActionLocalsBinding(declaration *ast.Node, action ActionFunction) bool {
	current := declaration
	for current != nil && ast.IsBindingElement(current) {
		current = current.Parent.Parent
	}
	return current != nil && ast.IsParameterDeclaration(current) && current.Parent == action
}

func isLocalsRootIdentifier(identifier *ast.Node, declaration *ast.Node, action ActionFunction) bool {
	if identifier.Text() == "locals" {
		return true
	}
	if declaration == nil || !ast.IsBindingElement(declaration) || !isActionLocalsBinding(declaration, action) {
		return false
	}
	return nodeText(bindingElementKey(declaration)) == "locals"
}

// bindingElementKey is `element.propertyName ?? element.name`.
func bindingElementKey(element *ast.Node) *ast.Node {
	if element.PropertyName() != nil {
		return element.PropertyName()
	}
	return element.Name()
}

func isImmutableVariable(declaration *ast.Node) bool {
	return ast.IsVariableDeclaration(declaration) &&
		declaration.Initializer() != nil &&
		ast.IsVariableDeclarationList(declaration.Parent) &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0
}

const maxLocalsAliasDepth = 16

// localsAlias is the { expr, sawLocalsMember } object of nextLocalsAlias.
type localsAlias struct {
	expr            *ast.Node
	sawLocalsMember bool
}

func nextLocalsAlias(declaration *ast.Node, sawLocalsMember bool) (localsAlias, bool) {
	if isImmutableVariable(declaration) && declaration.Initializer() != nil {
		return localsAlias{expr: tsx.Unreparse(declaration.Initializer()), sawLocalsMember: sawLocalsMember}, true
	}
	if !ast.IsBindingElement(declaration) ||
		!ast.IsObjectBindingPattern(declaration.Parent) ||
		!isImmutableVariable(declaration.Parent.Parent) {
		return localsAlias{}, false
	}
	variable := declaration.Parent.Parent
	propName := bindingElementKey(declaration)
	key, hasKey := "", false
	if !ast.IsObjectBindingPattern(propName) && !ast.IsArrayBindingPattern(propName) {
		key, hasKey = coresyntaxast.StaticPropertyName(propName, nil)
	}
	isLocalsKey := hasKey && key == "locals"
	if variable.Initializer() == nil || (!sawLocalsMember && !isLocalsKey) {
		return localsAlias{}, false
	}
	return localsAlias{expr: tsx.Unreparse(variable.Initializer()), sawLocalsMember: sawLocalsMember || isLocalsKey}, true
}

// chainMentionsLocals is chainMentionsLocals of route-action-predicates.ts. noteBudget is nil when omitted.
func chainMentionsLocals(expression *ast.Node, checker *checker.Checker, trusted localParameters, action ActionFunction, noteBudget func()) bool {
	seen := map[*ast.Node]bool{}
	currentExpr := expression
	sawLocalsMember := false
	steps := 0
	for {
		current := sharedmisc.UnwrapExpression(currentExpr)
		for ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) || ast.IsCallExpression(current) {
			if !ast.IsCallExpression(current) {
				if name, ok := coresyntaxast.StaticMemberName(current); ok && name == "locals" {
					sawLocalsMember = true
				}
			}
			current = sharedmisc.UnwrapExpression(tsx.Unreparse(current.Expression()))
		}
		if !ast.IsIdentifier(current) {
			return false
		}
		var declaration *ast.Node
		if symbol := checker.GetSymbolAtLocation(current); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil {
			return trusted == nil && current.Text() == "locals"
		}
		if trusted != nil && ast.IsParameterDeclaration(declaration) && trusted[declaration] {
			return true
		}
		if isActionLocalsBinding(declaration, action) {
			return sawLocalsMember || isLocalsRootIdentifier(current, declaration, action)
		}
		if seen[declaration] {
			return false
		}
		seen[declaration] = true
		next, ok := nextLocalsAlias(declaration, sawLocalsMember)
		if !ok {
			return false
		}
		if steps >= maxLocalsAliasDepth {
			if noteBudget != nil {
				noteBudget()
			}
			return false
		}
		steps++
		currentExpr = next.expr
		sawLocalsMember = next.sawLocalsMember
	}
}

func destructuresLocals(holder *ast.Node, checker *checker.Checker, trusted localParameters, action ActionFunction, noteBudget func()) bool {
	if ast.IsBindingElement(holder) {
		if nodeText(bindingElementKey(holder)) != "locals" {
			return false
		}
		return (trusted != nil && ast.IsParameterDeclaration(holder.Parent.Parent) && trusted[holder.Parent.Parent]) ||
			isActionLocalsBinding(holder, action)
	}
	if ast.IsParameterDeclaration(holder) {
		return trusted[holder]
	}
	return ast.IsVariableDeclaration(holder) &&
		holder.Initializer() != nil &&
		chainMentionsLocals(tsx.Unreparse(holder.Initializer()), checker, trusted, action, noteBudget)
}

func isMemberWriteTarget(node *ast.Node) bool {
	target := sharedmisc.OutermostExpression(node)
	for {
		parent := tsx.Parent(target)
		if parent == nil || (!ast.IsPropertyAccessExpression(parent) && !ast.IsElementAccessExpression(parent)) || tsx.Unreparse(parent.Expression()) != target {
			break
		}
		target = sharedmisc.OutermostExpression(parent)
	}
	parent := tsx.Parent(target)
	return ast.IsAssignmentTarget(target) || (parent != nil && ast.IsDeleteExpression(parent))
}

// `locals.user`, `locals['user']`, `event.locals.session`, `locals.pb.authStore`, or a destructured
// `user` from `locals`.
func isLocalsAuthRead(node *ast.Node, checker *checker.Checker, trusted localParameters, action ActionFunction, noteBudget func()) bool {
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		member, _ := coresyntaxast.StaticMemberName(node)
		return member != "" &&
			localsAuthName.Test(member) &&
			chainMentionsLocals(tsx.Unreparse(node.Expression()), checker, trusted, action, noteBudget) &&
			!isMemberWriteTarget(node)
	}
	if !ast.IsBindingElement(node) || !ast.IsObjectBindingPattern(node.Parent) {
		return false
	}
	ownName := bindingElementKey(node)
	return destructuresLocals(node.Parent.Parent, checker, trusted, action, noteBudget) &&
		!ast.IsObjectBindingPattern(ownName) &&
		!ast.IsArrayBindingPattern(ownName) &&
		localsAuthName.Test(nodeText(ownName))
}

func isAuthCall(call *ast.Node) bool {
	name := callName(call)
	if name == "require" {
		return false
	}
	receiver := ""
	if identifier := queryloopstransaction.IdentifierReceiver(call); identifier != nil {
		receiver = identifier.Text()
	}
	return (name != "" && authName.Test(name)) || (receiver != "" && authName.Test(receiver))
}

func isAwaited(call *ast.Node) bool {
	outer := call
	for {
		parent := tsx.Parent(outer)
		if parent == nil || sharedmisc.UnwrapExpression(parent) != call {
			break
		}
		outer = parent
	}
	parent := tsx.Parent(outer)
	return parent != nil && ast.IsAwaitExpression(parent)
}

func shortCircuits(operator ast.Kind) bool {
	return operator == ast.KindAmpersandAmpersandToken ||
		operator == ast.KindBarBarToken ||
		operator == ast.KindQuestionQuestionToken
}

func isLogicalAssignment(operator ast.Kind) bool {
	return operator == ast.KindAmpersandAmpersandEqualsToken ||
		operator == ast.KindBarBarEqualsToken ||
		operator == ast.KindQuestionQuestionEqualsToken
}

func isAuthIdentifierNode(node *ast.Node) bool {
	return requestsql.ContainsMatchingNode(node, func(child *ast.Node) bool {
		return ast.IsIdentifier(child) && localsAuthName.Test(child.Text())
	}, true)
}

func isNullishCheck(left *ast.Node, right *ast.Node, checker *checker.Checker) bool {
	lhs := sharedmisc.UnwrapExpression(left)
	rhs := sharedmisc.UnwrapExpression(right)
	if coresyntaxast.StaticNullish(rhs, checker) && isAuthIdentifierNode(lhs) {
		return true
	}
	if coresyntaxast.StaticNullish(lhs, checker) && isAuthIdentifierNode(rhs) {
		return true
	}
	if ast.IsTypeOfExpression(lhs) &&
		ast.IsStringLiteral(rhs) &&
		rhs.Text() == "undefined" &&
		isAuthIdentifierNode(tsx.Unreparse(lhs.Expression())) {
		return true
	}
	return ast.IsTypeOfExpression(rhs) &&
		ast.IsStringLiteral(lhs) &&
		lhs.Text() == "undefined" &&
		isAuthIdentifierNode(tsx.Unreparse(rhs.Expression()))
}

func rejectsMissingCredential(expression *ast.Node, checker *checker.Checker) bool {
	current := sharedmisc.UnwrapExpression(expression)
	if ast.IsPrefixUnaryExpression(current) && current.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		operand := sharedmisc.UnwrapExpression(tsx.Unreparse(current.AsPrefixUnaryExpression().Operand))
		if ast.IsPrefixUnaryExpression(operand) && operand.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
			return false
		}
		return isAuthIdentifierNode(operand)
	}
	if !ast.IsBinaryExpression(current) {
		return false
	}
	binary := current.AsBinaryExpression()
	left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
	operator := binary.OperatorToken.Kind
	if operator == ast.KindBarBarToken {
		return rejectsMissingCredential(left, checker) || rejectsMissingCredential(right, checker)
	}
	if operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken {
		return isNullishCheck(left, right, checker)
	}
	return false
}

func declaresFailureBranch(handler ActionFunction, checker *checker.Checker) bool {
	body := handler.Body()
	var first *ast.Node
	if body != nil && ast.IsBlock(body) {
		if statements := tsx.Statements(body); len(statements) > 0 {
			first = statements[0]
		}
	}
	if first == nil || !ast.IsIfStatement(first) || coresyntaxast.StaticFalsy(tsx.Unreparse(first.Expression()), checker) {
		return false
	}
	if !rejectsMissingCredential(tsx.Unreparse(first.Expression()), checker) {
		return false
	}
	failure := first.AsIfStatement().ThenStatement
	if ast.IsThrowStatement(failure) {
		return true
	}
	if !ast.IsBlock(failure) {
		return false
	}
	failureStatements := tsx.Statements(failure)
	return len(failureStatements) == 1 && ast.IsThrowStatement(failureStatements[0])
}

// A jump only skips this branch's throw when it leaves the branch itself. A `break` or `continue`
// that targets a loop, switch or label inside the branch falls through to the throw instead.
func jumpBypassesBranch(jump *ast.Node, branch *ast.Node) bool {
	target := resolveJumpTarget(jump)
	return target == nil || !isDescendantOf(target, branch)
}

func bypassesBranch(node *ast.Node, branch *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsReturnStatement(node) {
		return true
	}
	if ast.IsBreakStatement(node) || ast.IsContinueStatement(node) {
		return jumpBypassesBranch(node, branch)
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && bypassesBranch(child, branch) {
			found = true
		}
	})
	return found
}

// A switch rejects every path only when it has a default and each clause it can enter reaches a
// throw before a jump leaves the switch. Fall-through continues into the later clauses.
func switchEntryRejects(node *ast.Node, entry int) bool {
	clauses := node.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
	for index := entry; index < len(clauses); index++ {
		for _, statement := range tsx.Statements(clauses[index]) {
			if isThrowBranch(statement) {
				return true
			}
			if bypassesBranch(statement, node) {
				return false
			}
		}
	}
	return false
}

func switchRejectsEveryPath(node *ast.Node) bool {
	clauses := node.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes
	hasDefault := false
	for _, clause := range clauses {
		if ast.IsDefaultClause(clause) {
			hasDefault = true
			break
		}
	}
	if !hasDefault {
		return false
	}
	for entry := range clauses {
		if !switchEntryRejects(node, entry) {
			return false
		}
	}
	return true
}

func isThrowBranch(node *ast.Node) bool {
	if node == nil {
		return false
	}
	if ast.IsThrowStatement(node) {
		return true
	}
	if ast.IsBlock(node) {
		for _, statement := range tsx.Statements(node) {
			if isThrowBranch(statement) {
				return true
			}
			if bypassesBranch(statement, node) {
				return false
			}
		}
		return false
	}
	if ast.IsIfStatement(node) {
		ifStatement := node.AsIfStatement()
		return isThrowBranch(ifStatement.ThenStatement) && isThrowBranch(ifStatement.ElseStatement)
	}
	if ast.IsSwitchStatement(node) {
		return switchRejectsEveryPath(node)
	}
	if ast.IsTryStatement(node) {
		tryStatement := node.AsTryStatement()
		// A `finally` that only cleans up lets the throw escape, but one that returns or jumps out
		// replaces it. A `catch` clause also decides whether the throw can leave the branch at all.
		if tryStatement.FinallyBlock != nil && bypassesBranch(tryStatement.FinallyBlock, node) {
			return false
		}
		if !isThrowBranch(tryStatement.TryBlock) {
			return false
		}
		if tryStatement.CatchClause != nil {
			return isThrowBranch(tryStatement.CatchClause.AsCatchClause().Block)
		}
		return true
	}
	return false
}

var booleanAuthName = jsre.MustCompile(`^(?:is|has|can)(?=[A-Z_])`, "")

// doLoopContext is DoLoopContext of route-action-predicates.ts.
type doLoopContext struct {
	node                *ast.Node
	ownLabels           map[string]bool
	continuedToLoop     bool
	continueWithoutAuth bool
	exitsLoop           bool
	exitsWithoutAuth    bool
}

// typeCases is `type.isUnion() ? (type.types ?? []) : [type]`.
func typeCases(unionOrMember *checker.Type) []*checker.Type {
	if unionOrMember.IsUnion() {
		return unionOrMember.Types()
	}
	return []*checker.Type{unionOrMember}
}

func isBooleanAuthCall(call *ast.Node, typeChecker *checker.Checker) bool {
	helper := ResolveRouteValue(tsx.Unreparse(call.Expression()), typeChecker, false, nil)
	if RouteActionValuesActionFunction(helper) && declaresFailureBranch(helper, typeChecker) {
		return false
	}
	result := typeChecker.GetTypeAtLocation(call)
	cases := typeCases(result)
	for _, entry := range cases {
		if entry.Flags()&checker.TypeFlagsBooleanLike != 0 {
			return true
		}
	}
	name := callName(call)
	if name == "" || !booleanAuthName.Test(name) {
		return false
	}
	// The name fallback covers predicates the checker cannot classify: unresolved, `any` or `unknown`
	// results and thenables, where `BooleanLike` does not see through the promise. A resolved
	// synchronous non-Boolean result is ordinary evidence, so its name cannot make it Boolean-only.
	for _, entry := range cases {
		if typeChecker.GetPropertyOfType(entry, "then") != nil || entry.Flags()&(checker.TypeFlagsUnknown|checker.TypeFlagsAny) != 0 {
			return true
		}
	}
	return false
}

func collectOwnLabels(node *ast.Node) map[string]bool {
	labels := map[string]bool{}
	current := node.Parent
	for current != nil && ast.IsLabeledStatement(current) {
		labels[current.AsLabeledStatement().Label.Text()] = true
		current = current.Parent
	}
	return labels
}

func isDescendantOf(node *ast.Node, ancestor *ast.Node) bool {
	current := node.Parent
	for current != nil {
		if current == ancestor {
			return true
		}
		current = current.Parent
	}
	return false
}

func resolveJumpTarget(jump *ast.Node) *ast.Node {
	label := ""
	if jump.Label() != nil {
		label = jump.Label().Text()
	}
	current := jump.Parent
	for current != nil && !ast.IsFunctionLike(current) {
		if label != "" {
			if ast.IsLabeledStatement(current) && current.AsLabeledStatement().Label.Text() == label {
				return current
			}
		} else if ast.IsIterationStatement(current, false) || (ast.IsBreakStatement(jump) && ast.IsSwitchStatement(current)) {
			return current
		}
		current = current.Parent
	}
	return nil
}

// A `continue` re-runs the do-loop condition; a `break` (or a jump out of a nested loop to a
// descendant of the do body) skips it. Track both so the condition guard is only credited when
// every path that reaches it has run it.
func recordDoLoopJump(jump *ast.Node, activeDoLoops []*doLoopContext, authSeen bool) {
	target := resolveJumpTarget(jump)
	if target == nil {
		return
	}
	isContinue := ast.IsContinueStatement(jump)
	for _, context := range activeDoLoops {
		targetsThisDo := isContinue && (target == context.node || (ast.IsLabeledStatement(target) && context.ownLabels[target.AsLabeledStatement().Label.Text()]))
		if targetsThisDo {
			context.continuedToLoop = true
			if !authSeen {
				context.continueWithoutAuth = true
			}
			continue
		}
		if target == context.node || isDescendantOf(context.node, target) {
			context.exitsLoop = true
			if !authSeen {
				context.exitsWithoutAuth = true
			}
		}
	}
}

var SVELTEKIT_PAGE_SERVER = jsre.MustCompile(`^\+page\.server\.[cm]?[jt]s$`, "")
var routeFileName = jsre.MustCompile(`^route\.(?:[cm]?[jt]s|[jt]sx)$`, "")

// Route name words for routes that are public by design, or authenticate by a signature or token
// instead of a session.
var publicRouteWords = map[string]bool{
	"webhook":     true,
	"webhooks":    true,
	"unsubscribe": true,
	"reset":       true,
	"verify":      true,
	"confirm":     true,
	"callback":    true,
	"login":       true,
	"signin":      true,
	"signup":      true,
	"register":    true,
	"join":        true,
	"forgot":      true,
	"invite":      true,
	"oauth":       true,
	"auth":        true,
}

// `sign-in`, `sign_up` and the like; a bare `sign` segment (document signing) is not public.
var splitSignInUp = jsre.MustCompile(`^sign[-_.](?:in|up)$`, "")
var publicCompoundRoutes = jsre.MustCompile(`^(?:forgot|reset)[-_.]password$`, "")

// IsPublicRoute is isPublicRoute of route-action-predicates.ts. Route name words for routes that are public by
// design, or authenticate by a signature or token instead of a session.
//
// Ignore public-looking parent directories and flat Remix route parents. Retain the conventional
// two-part webhook basename, where the suffix identifies the provider.
func IsPublicRoute(fileName string) bool {
	normalized := strings.ReplaceAll(fileName, "\\", "/")
	base := posixBasename(normalized)
	var slug string
	if SVELTEKIT_PAGE_SERVER.Test(base) || routeFileName.Test(base) {
		slug = posixBasename(posixDirname(normalized))
	} else {
		slug = posixBasenameWithoutExtension(base)
	}
	parts := strings.Split(jskit.ToLowerCase(slug), ".")
	if len(parts) == 2 && (parts[0] == "webhook" || parts[0] == "webhooks") {
		return true
	}
	leaf := ""
	for _, part := range parts {
		if part != "_index" {
			leaf = part
		}
	}
	return publicRouteWords[leaf] || splitSignInUp.Test(leaf) || publicCompoundRoutes.Test(leaf)
}

// posixBasename is path.posix.basename(path).
func posixBasename(path string) string {
	start := 0
	end := -1
	matchedSlash := true
	for index := len(path) - 1; index >= 0; index-- {
		if path[index] == '/' {
			if !matchedSlash {
				start = index + 1
				break
			}
		} else if end == -1 {
			matchedSlash = false
			end = index + 1
		}
	}
	if end == -1 {
		return ""
	}
	return path[start:end]
}

// posixBasenameWithoutExtension is path.posix.basename(base, path.posix.extname(base)).
func posixBasenameWithoutExtension(base string) string {
	extension := posixExtname(base)
	if extension == "" || !strings.HasSuffix(base, extension) {
		return posixBasename(base)
	}
	if extension == base {
		return ""
	}
	return base[:len(base)-len(extension)]
}

// posixDirname is path.posix.dirname.
func posixDirname(path string) string {
	if len(path) == 0 {
		return "."
	}
	hasRoot := path[0] == '/'
	end := -1
	matchedSlash := true
	for index := len(path) - 1; index >= 1; index-- {
		if path[index] == '/' {
			if !matchedSlash {
				end = index
				break
			}
		} else {
			matchedSlash = false
		}
	}
	if end == -1 {
		if hasRoot {
			return "/"
		}
		return "."
	}
	if hasRoot && end == 1 {
		return "//"
	}
	return path[:end]
}

// posixExtname is path.posix.extname.
func posixExtname(path string) string {
	startDot := -1
	startPart := 0
	end := -1
	matchedSlash := true
	// The state of the characters before the first dot found from the end: 0 none, 1 dot seen, -1 other characters
	// came before it.
	preDotState := 0
	for index := len(path) - 1; index >= 0; index-- {
		character := path[index]
		if character == '/' {
			if !matchedSlash {
				startPart = index + 1
				break
			}
			continue
		}
		if end == -1 {
			matchedSlash = false
			end = index + 1
		}
		if character == '.' {
			if startDot == -1 {
				startDot = index
			} else if preDotState != 1 {
				preDotState = 1
			}
		} else if startDot != -1 {
			preDotState = -1
		}
	}
	if startDot == -1 || end == -1 || preDotState == 0 ||
		(preDotState == 1 && startDot == end-1 && startDot == startPart+1) {
		return ""
	}
	return path[startDot:end]
}

func isAssignmentOrDestructuringTarget(node *ast.Node) bool {
	target := sharedmisc.OutermostExpression(node)
	for {
		parent := tsx.Parent(target)
		if parent == nil {
			break
		}
		if ast.IsArrayLiteralExpression(parent) || ast.IsObjectLiteralExpression(parent) {
			target = sharedmisc.OutermostExpression(parent)
		} else if (ast.IsSpreadElement(parent) || ast.IsSpreadAssignment(parent)) && tsx.Unreparse(parent.Expression()) == target {
			target = parent
		} else if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == target {
			target = parent
		} else if ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == target {
			target = parent
		} else {
			break
		}
	}
	if ast.IsAssignmentTarget(target) {
		return true
	}
	parent := tsx.Parent(target)
	return parent != nil &&
		(ast.IsForInStatement(parent) || ast.IsForOfStatement(parent)) &&
		tsx.Unreparse(parent.Initializer()) == target
}

var arrayCallbackMethods = map[string]bool{
	"forEach":       true,
	"map":           true,
	"flatMap":       true,
	"filter":        true,
	"some":          true,
	"every":         true,
	"find":          true,
	"findIndex":     true,
	"findLast":      true,
	"findLastIndex": true,
	"reduce":        true,
	"reduceRight":   true,
}

var promiseCallbackMethods = map[string]bool{"then": true, "catch": true, "finally": true}

func hasArrayContract(receiver *ast.Node, typeChecker *checker.Checker) bool {
	unwrapped := sharedmisc.UnwrapExpression(receiver)
	if ast.IsArrayLiteralExpression(unwrapped) {
		return true
	}
	for _, entry := range typeCases(typeChecker.GetTypeAtLocation(unwrapped)) {
		if typeChecker.IsArrayType(entry) || checker.IsTupleType(entry) {
			return true
		}
	}
	return false
}

func hasPromiseContract(receiver *ast.Node, typeChecker *checker.Checker) bool {
	for _, entry := range typeCases(typeChecker.GetTypeAtLocation(sharedmisc.UnwrapExpression(receiver))) {
		if typeChecker.GetPropertyOfType(entry, "then") != nil {
			return true
		}
	}
	return false
}

func isOptionalCall(call *ast.Node) bool {
	return ast.IsOptionalChain(call) ||
		call.AsCallExpression().QuestionDotToken != nil ||
		ast.IsOptionalChain(sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression())))
}

// invokedCallbackIndexes is invokedCallbackIndexes of route-action-predicates.ts; nil stands for undefined.
func invokedCallbackIndexes(call *ast.Node, typeChecker *checker.Checker) []int {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		name := callName(call)
		receiver := tsx.Unreparse(callee.Expression())
		if name != "" && arrayCallbackMethods[name] && hasArrayContract(receiver, typeChecker) {
			return []int{0}
		}
		if name != "" && promiseCallbackMethods[name] && hasPromiseContract(receiver, typeChecker) {
			if name == "then" {
				return []int{0, 1}
			}
			return []int{0}
		}
		if name == "from" &&
			ast.IsIdentifier(receiver) &&
			receiver.Text() == "Array" &&
			coresyntaxast.IsUnshadowedGlobal(receiver, "Array", typeChecker) {
			return []int{1}
		}
		return nil
	}
	if ast.IsIdentifier(callee) &&
		callee.Text() == "queueMicrotask" &&
		coresyntaxast.IsUnshadowedGlobal(callee, "queueMicrotask", typeChecker) {
		return []int{0}
	}
	return nil
}

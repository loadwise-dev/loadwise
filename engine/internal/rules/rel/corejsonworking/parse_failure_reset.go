package corejsonworking

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// What a `catch` block or a `.catch()` handler does with the failure.
type fallback struct {
	returns  bool
	assigned []*ast.Node
	// Targets set to a falsy value that later code can distinguish from data.
	cleared []*ast.Node
}

var transientWords = jskit.NewSet("cache", "cached", "caches", "temp", "temporary", "tmp", "tmpdir")

var (
	readCallPattern       = jsre.MustCompile(`read(?:FileSync|File|Json|JSON)`, "")
	identifierWords       = jsre.MustCompile(`[A-Z]?[a-z]+|[A-Z]+(?![a-z])`, "g")
	settingsLoaderPattern = jsre.MustCompile(`^(?:load|read)(config|settings|preferences)$`, "i")
	settingsPathPattern   = jsre.MustCompile(`^(?:config|settings|preferences)(?:path|file)$`, "i")
	settingsPathKind      = jsre.MustCompile(`^(config|settings|preferences)(?:path|file)$`, "i")
)

func unwrapAwait(expression *ast.Node) *ast.Node {
	value := unwrapped(expression)
	if ast.IsAwaitExpression(value) {
		return unwrapped(value.Expression())
	}
	return value
}

func isPromiseRejection(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := unwrapAwait(expression)
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := unwrapped(value.Expression())
	if !coreresource.IsAccess(callee) {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	return name == "reject" && coresyntaxast.IsUnshadowedGlobal(unwrapped(callee.Expression()), "Promise", typeChecker)
}

func preservesInput(call *ast.Node, path *ast.Node, scan *model.Scan) bool {
	if !isCopy(call, scan.Checker) {
		return false
	}
	source, destination := argumentAt(call, 0), argumentAt(call, 1)
	if source == nil || destination == nil {
		return false
	}
	keys := coreboundary.PathKeys(path, scan, false, 0)
	isInput := func(value *ast.Node) bool {
		for _, key := range coreboundary.PathKeys(value, scan, false, 0) {
			if containsString(keys, key) {
				return true
			}
		}
		return false
	}
	if !isInput(source) {
		return false
	}
	target := unwrapped(destination)
	if ast.IsStringLiteralLike(target) {
		for _, key := range keys {
			if strings.HasPrefix(key, "s:") && key != "s:"+target.Text() {
				return true
			}
		}
		return false
	}
	if !ast.IsBinaryExpression(target) || target.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
		return false
	}
	right := tsx.Unreparse(target.AsBinaryExpression().Right)
	return isInput(tsx.Unreparse(target.AsBinaryExpression().Left)) &&
		ast.IsStringLiteralLike(right) &&
		len(right.Text()) > 0
}

func containsString(list []string, value string) bool {
	for _, member := range list {
		if member == value {
			return true
		}
	}
	return false
}

// The error only reaches a statement-level call such as `console.warn(error)` or `logger.error({ err: error }, ...)`:
// it is reported, not inspected.
func isReportOnly(reference *ast.Node, typeChecker *checker.Checker) bool {
	node := reference
	for {
		parent := tsx.Parent(node)
		if (coreresource.IsAccess(parent) && tsx.Unreparse(parent.Expression()) == node) ||
			ast.IsTemplateSpan(parent) ||
			ast.IsTemplateExpression(parent) ||
			ast.IsArrayLiteralExpression(parent) ||
			ast.IsObjectLiteralExpression(parent) ||
			ast.IsShorthandPropertyAssignment(parent) ||
			(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == node) ||
			(ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken) ||
			unwrapped(parent) != parent ||
			ast.IsParenthesizedExpression(parent) {
			node = parent
			continue
		}
		if !ast.IsCallExpression(parent) || tsx.Unreparse(parent.Expression()) == node {
			return false
		}
		if coresyntaxast.IsUnshadowedGlobal(unwrapped(parent.Expression()), "String", typeChecker) {
			node = parent
			continue
		}
		statement := tsx.Parent(parent)
		if ast.IsAwaitExpression(statement) {
			statement = tsx.Parent(statement)
		}
		return ast.IsExpressionStatement(statement)
	}
}

// What the handler does when every error lands in it, or nil when it rethrows, inspects the error (an ENOENT or
// SyntaxError check), exits, leaves the loop, keeps a copy of the file or gives back no default. variable is the
// BindingName of the error, nil when the handler has none.
func fallbackOf(body *ast.Node, variable *ast.Node, path *ast.Node, scan *model.Scan) *fallback {
	if variable != nil && !ast.IsIdentifier(variable) {
		return nil
	}
	if variable != nil {
		declaration := firstDeclaration(scan.Checker.GetSymbolAtLocation(variable))
		var used []*ast.Node
		if declaration != nil {
			used = coreboundary.ReferencesOf(declaration, variable, scan, body)
		}
		for _, reference := range used {
			if !isReportOnly(reference, scan.Checker) {
				return nil
			}
		}
	}
	if !ast.IsBlock(body) {
		value := unwrapped(body)
		if coresyntaxast.StaticFalsy(value, scan.Checker) || isPromiseRejection(value, scan.Checker) {
			return nil
		}
		call := unwrapAwait(value)
		if ast.IsCallExpression(call) && (isProcessExit(call, scan.Checker) || preservesInput(call, path, scan)) {
			return nil
		}
		return &fallback{returns: true, assigned: []*ast.Node{}, cleared: []*ast.Node{}}
	}
	swallows := true
	returns := false
	defaulted := false
	cleared := []*ast.Node{}
	assigned := []*ast.Node{}
	var first *ast.Node
	if statements := tsx.Statements(body); len(statements) > 0 {
		first = statements[0]
	}
	coresyntaxast.ForEachExecutedNode(body, func(node *ast.Node) {
		if ast.IsThrowStatement(node) || ast.IsBreakStatement(node) || ast.IsContinueStatement(node) {
			swallows = false
		} else if ast.IsCallExpression(node) &&
			(isProcessExit(node, scan.Checker) ||
				(first != nil &&
					ast.IsExpressionStatement(first) &&
					unwrapAwait(first.Expression()) == node &&
					preservesInput(node, path, scan))) {
			swallows = false
		} else if ast.IsReturnStatement(node) {
			returns = true
			if node.Expression() != nil &&
				!coresyntaxast.StaticFalsy(node.Expression(), scan.Checker) &&
				!isPromiseRejection(node.Expression(), scan.Checker) {
				defaulted = true
			}
		} else if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			value := unwrapped(node.AsBinaryExpression().Right)
			target := unwrapped(node.AsBinaryExpression().Left)
			if value.Kind == ast.KindTrueKeyword {
				return
			}
			if coresyntaxast.StaticFalsy(value, scan.Checker) {
				cleared = append(cleared, target)
			} else {
				assigned = append(assigned, target)
			}
		}
	})
	if !swallows || (returns && !defaulted) {
		return nil
	}
	return &fallback{returns: returns, assigned: assigned, cleared: cleared}
}

// booleanValue returns the value and false where the TS returns undefined.
func booleanValue(value *ast.Node) (bool, bool) {
	kind := unwrapped(value).Kind
	if kind == ast.KindTrueKeyword {
		return true, true
	}
	if kind == ast.KindFalseKeyword {
		return false, true
	}
	return false, false
}

// success is the optional `{ statement, parse }` argument of failureGuards.
type tryParse struct {
	statement *ast.Node
	parse     *ast.Node
}

func failureGuards(site *ast.Node, failure *ast.Node, scan *model.Scan, success *tryParse) *jskit.Map[*ast.Node, bool] {
	values := jskit.NewMap[*ast.Node, bool]()
	if !ast.IsBlock(failure) {
		return values
	}
	failureStatements := tsx.Statements(failure)
	var actions []*ast.Node
	if success != nil {
		actions = append(actions, tsx.Statements(success.statement.AsTryStatement().TryBlock)...)
		actions = append(actions, failureStatements...)
	} else {
		firstControlStatement := -1
		for index, action := range failureStatements {
			if !ast.IsExpressionStatement(action) && !ast.IsVariableStatement(action) {
				firstControlStatement = index
				break
			}
		}
		if firstControlStatement < 0 {
			actions = failureStatements
		} else {
			actions = failureStatements[:firstControlStatement]
		}
	}
	for _, action := range actions {
		if !ast.IsExpressionStatement(action) {
			continue
		}
		assignment := unwrapped(action.Expression())
		if !ast.IsBinaryExpression(assignment) ||
			assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
			!ast.IsIdentifier(tsx.Unreparse(assignment.AsBinaryExpression().Left)) {
			continue
		}
		left := tsx.Unreparse(assignment.AsBinaryExpression().Left)
		flag := firstDeclaration(scan.Checker.GetSymbolAtLocation(left))
		value, hasValue := booleanValue(assignment.AsBinaryExpression().Right)
		if !hasValue ||
			flag == nil ||
			!ast.IsVariableDeclaration(flag) ||
			!ast.IsIdentifier(flag.Name()) ||
			flag.End() > startOf(site) ||
			coreboundary.ExecutedOwner(flag) != coreboundary.ExecutedOwner(site) ||
			isReassignedElsewhere(flag, left, scan) {
			continue
		}
		if tsx.Parent(action) == failure {
			values.Set(flag, value)
		} else if success != nil &&
			startOf(action) > success.parse.End() &&
			flag.Initializer() != nil &&
			parentOf(tsx.FindAncestor(flag, ast.IsVariableStatement)) == tsx.Parent(success.statement) &&
			parentOf(tsx.FindAncestor(success.parse, ast.IsStatement)) == success.statement.AsTryStatement().TryBlock {
			if initial, hasInitial := booleanValue(flag.Initializer()); hasInitial {
				values.Set(flag, initial)
			}
		}
	}
	return values
}

// isReassignedElsewhere is `referencesOf(flag, flag.name, scan).some((use) => use !== assignment.left && ts.isAssignmentTarget(use))`.
func isReassignedElsewhere(flag *ast.Node, assignmentTarget *ast.Node, scan *model.Scan) bool {
	for _, use := range coreboundary.ReferencesOf(flag, flag.Name(), scan, scan.SourceFile.AsNode()) {
		if use != assignmentTarget && ast.IsAssignmentTarget(use) {
			return true
		}
	}
	return false
}

// parentOf is `node?.parent`.
func parentOf(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return tsx.Parent(node)
}

// rootDeclarationResult is the `Node | 'this' | undefined` of rootDeclaration.
type rootDeclarationResult struct {
	node   *ast.Node
	isThis bool
}

func rootDeclaration(target *ast.Node, typeChecker *checker.Checker) rootDeclarationResult {
	value := unwrapped(target)
	for coreresource.IsAccess(value) {
		value = unwrapped(value.Expression())
	}
	if value.Kind == ast.KindThisKeyword {
		return rootDeclarationResult{isThis: true}
	}
	if ast.IsIdentifier(value) {
		return rootDeclarationResult{node: firstDeclaration(typeChecker.GetSymbolAtLocation(value))}
	}
	return rootDeclarationResult{}
}

func hasDefaultInitializer(target *ast.Node, typeChecker *checker.Checker) bool {
	value := unwrapped(target)
	if !ast.IsIdentifier(value) {
		return false
	}
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(value))
	return declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		declaration.Initializer() != nil &&
		!coresyntaxast.StaticFalsy(declaration.Initializer(), typeChecker)
}

func sameAssignmentTarget(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	first := unwrapped(left)
	second := unwrapped(right)
	if first.Kind == ast.KindThisKeyword {
		return second.Kind == first.Kind
	}
	if ast.IsIdentifier(first) && ast.IsIdentifier(second) {
		binding := firstDeclaration(typeChecker.GetSymbolAtLocation(first))
		return binding != nil && firstDeclaration(typeChecker.GetSymbolAtLocation(second)) == binding
	}
	if !coreresource.IsAccess(first) || !coreresource.IsAccess(second) {
		return false
	}
	member, hasMember := coresyntaxast.StaticMemberName(first)
	otherMember, hasOtherMember := coresyntaxast.StaticMemberName(second)
	return hasMember &&
		hasOtherMember && member == otherMember &&
		sameAssignmentTarget(first.Expression(), second.Expression(), typeChecker)
}

func returnsAfter(owner *ast.Node, position int, matches func(value *ast.Node) bool) bool {
	if owner == nil || owner.Body() == nil {
		return false
	}
	found := false
	coresyntaxast.ForEachExecutedNode(owner.Body(), func(node *ast.Node) {
		if !found && ast.IsReturnStatement(node) && node.Pos() >= position && node.Expression() != nil && matches(node.Expression()) {
			found = true
		}
	})
	return found
}

func functionName(fn *ast.Node) string {
	if fn == nil {
		return ""
	}
	if named := coreboundary.NamedFunction(fn); named != nil {
		return named.Name.Text()
	}
	if member := coreboundary.MemberOf(fn); member != nil {
		return member.Name
	}
	return ""
}

// Where a default that stays in `owner` goes after `position`: kept in a variable (or property) the rest of the
// function or module reads, or returned. base carries report, path, owner, region, fallback, guards and asyncFallback.
func flowSite(base model.Site, target *ast.Node, position int, scan *model.Scan) *model.Site {
	root := rootDeclaration(target, scan.Checker)
	owner := base.Owner
	moduleState := root.isThis || owner == nil || (root.node != nil && !coreresource.Within(root.node, owner))
	returnsDefault := root.node != nil && !root.isThis &&
		returnsAfter(owner, position, func(value *ast.Node) bool {
			returned := unwrapped(value)
			return ast.IsIdentifier(returned) && firstDeclaration(scan.Checker.GetSymbolAtLocation(returned)) == root.node
		})
	site := base
	site.Continues = true
	site.ReturnsDefault = returnsDefault
	site.ModuleState = moduleState
	site.Names = append(pathTexts(base.Path, scan), tsx.Text(scan.SourceFile, target), functionName(owner))
	return &site
}

func assignedTarget(tryBlock *ast.Node, parse *ast.Node) *ast.Node {
	var target *ast.Node
	coresyntaxast.ForEachExecutedNode(tryBlock, func(node *ast.Node) {
		if target == nil &&
			ast.IsBinaryExpression(node) &&
			node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			coreresource.Within(parse, node.AsBinaryExpression().Right) {
			target = node.AsBinaryExpression().Left
		}
	})
	return target
}

func trySite(statement *ast.Node, scan *model.Scan) *model.Site {
	tryStatement := statement.AsTryStatement()
	clause := tryStatement.CatchClause
	if clause == nil {
		return nil
	}
	var parse *ast.Node
	var path *ast.Node
	coresyntaxast.ForEachExecutedNode(tryStatement.TryBlock, func(node *ast.Node) {
		if path != nil || !ast.IsCallExpression(node) {
			return
		}
		path = coreboundary.ParsedReadPath(node, scan.Checker)
		if path != nil {
			parse = node
		}
	})
	if parse == nil || path == nil {
		return nil
	}
	block := clause.AsCatchClause().Block
	var errorName *ast.Node
	if declaration := clause.AsCatchClause().VariableDeclaration; declaration != nil {
		errorName = declaration.Name()
	}
	handler := fallbackOf(block, errorName, path, scan)
	if handler == nil {
		return nil
	}
	owner := coreboundary.ExecutedOwner(statement)
	base := model.Site{
		Report:        parse,
		Path:          path,
		Owner:         owner,
		Region:        tryStatement.TryBlock,
		Fallback:      block,
		Guards:        failureGuards(statement, block, scan, &tryParse{statement: statement, parse: parse}),
		AsyncFallback: owner != nil && ast.HasSyntacticModifier(owner, ast.ModifierFlagsAsync),
	}
	names := append(pathTexts(path, scan), functionName(owner))
	withOutcome := func(continues bool, returnsDefault bool, moduleState bool) *model.Site {
		site := base
		site.Continues = continues
		site.ReturnsDefault = returnsDefault
		site.ModuleState = moduleState
		site.Names = names
		return &site
	}
	catchReplacement := false
	for _, action := range tsx.Statements(block) {
		if !ast.IsExpressionStatement(action) {
			continue
		}
		candidate := unwrapAwait(action.Expression())
		if !ast.IsCallExpression(candidate) || !isCopy(candidate, scan.Checker) {
			continue
		}
		keys := coreboundary.PathKeys(path, scan, false, 0)
		for _, key := range coreboundary.PathKeys(argumentAt(candidate, 1), scan, false, 0) {
			if containsString(keys, key) {
				catchReplacement = true
			}
		}
		if catchReplacement {
			break
		}
	}
	var catchOnly *model.Site
	if catchReplacement {
		catchOnly = withOutcome(false, false, false)
	}
	if handler.returns {
		return withOutcome(false, true, false)
	}
	if tsx.FindAncestor(parse, func(node *ast.Node) bool {
		return node == tryStatement.TryBlock || ast.IsReturnStatement(node)
	}) != tryStatement.TryBlock {
		defaultReturned := returnsAfter(owner, statement.End(), func(value *ast.Node) bool {
			return !coresyntaxast.StaticFalsy(value, scan.Checker)
		})
		if defaultReturned {
			return withOutcome(false, true, false)
		}
		return catchOnly
	}
	target := assignedTarget(tryStatement.TryBlock, parse)
	if target == nil {
		return catchOnly
	}
	writesTarget := func(assignment *ast.Node) bool {
		return sameAssignmentTarget(assignment, target, scan.Checker)
	}
	if !anyNode(handler.assigned, writesTarget) &&
		(anyNode(handler.cleared, writesTarget) || !hasDefaultInitializer(target, scan.Checker)) {
		return catchOnly
	}
	return flowSite(base, target, statement.End(), scan)
}

// anyNode is `nodes.some(test)`.
func anyNode(nodes []*ast.Node, test func(node *ast.Node) bool) bool {
	for _, node := range nodes {
		if test(node) {
			return true
		}
	}
	return false
}

// `readFile(path, 'utf8').then(JSON.parse).catch(() => ({}))`.
func parsesPromiseValue(handler *ast.Node, typeChecker *checker.Checker) bool {
	parser := unwrapped(handler)
	if parser == nil {
		return false
	}
	if coreboundary.IsParser(parser, typeChecker) {
		return true
	}
	if !ast.IsArrowFunction(parser) && !ast.IsFunctionExpression(parser) {
		return false
	}
	parameters := tsx.Parameters(parser)
	if len(parameters) == 0 {
		return false
	}
	parameter := parameters[0]
	if !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	body := parser.Body()
	var result *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			result = unwrapped(statements[0].Expression())
		}
	} else {
		result = unwrapped(body)
	}
	if result == nil || !ast.IsCallExpression(result) || !coreboundary.IsParser(expressionOf(result), typeChecker) {
		return false
	}
	text := unwrapped(argumentAt(result, 0))
	if text == nil || !ast.IsIdentifier(text) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(text)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if declaration == parameter {
			return true
		}
	}
	return false
}

func promiseReadPath(chain *ast.Node, typeChecker *checker.Checker) *ast.Node {
	parsed := unwrapped(chain)
	if !ast.IsCallExpression(parsed) {
		return nil
	}
	if coreboundary.ReadKind(parsed, typeChecker) == "json" {
		return argumentAt(parsed, 0)
	}
	then := unwrapped(parsed.Expression())
	if !coreresource.IsAccess(then) {
		return nil
	}
	if name, _ := coresyntaxast.StaticMemberName(then); name != "then" || !parsesPromiseValue(argumentAt(parsed, 0), typeChecker) {
		return nil
	}
	read := unwrapped(then.Expression())
	if ast.IsCallExpression(read) && coreboundary.ReadKind(read, typeChecker) == "text" {
		return argumentAt(read, 0)
	}
	return nil
}

func chainSite(call *ast.Node, scan *model.Scan) *model.Site {
	callee := unwrapped(call.Expression())
	if !coreresource.IsAccess(callee) {
		return nil
	}
	if name, _ := coresyntaxast.StaticMemberName(callee); name != "catch" {
		return nil
	}
	handler := unwrapped(argumentAt(call, 0))
	if handler == nil || (!ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler)) {
		return nil
	}
	chain := expressionOf(callee)
	path := promiseReadPath(chain, scan.Checker)
	if path == nil {
		return nil
	}
	var errorName *ast.Node
	if parameters := tsx.Parameters(handler); len(parameters) > 0 {
		errorName = parameters[0].Name()
	}
	handled := fallbackOf(handler.Body(), errorName, path, scan)
	if handled == nil || !handled.returns {
		return nil
	}
	owner := coreboundary.ExecutedOwner(call)
	base := model.Site{
		Report:        call,
		Path:          path,
		Owner:         owner,
		Region:        chain,
		Fallback:      handler,
		Guards:        failureGuards(call, handler.Body(), scan, nil),
		AsyncFallback: true,
	}
	outer := coreboundary.Outermost(call)
	awaited := ast.IsAwaitExpression(tsx.Parent(outer))
	if awaited {
		outer = coreboundary.Outermost(tsx.Parent(outer))
	}
	user := tsx.Parent(outer)
	if ast.IsReturnStatement(user) || (ast.IsArrowFunction(user) && tsx.Unreparse(user.Body()) == outer) {
		site := base
		site.Continues = false
		site.ReturnsDefault = true
		site.ModuleState = false
		site.Names = append(pathTexts(path, scan), functionName(owner))
		return &site
	}
	if !awaited {
		return nil
	}
	var target *ast.Node
	if ast.IsVariableDeclaration(user) && tsx.Unreparse(user.Initializer()) == outer && ast.IsIdentifier(user.Name()) {
		target = user.Name()
	} else if ast.IsBinaryExpression(user) && tsx.Unreparse(user.AsBinaryExpression().Right) == outer &&
		user.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		target = user.AsBinaryExpression().Left
	}
	if target == nil {
		return nil
	}
	return flowSite(base, target, call.End(), scan)
}

// The path as written, and what a `const` it names was set to.
func pathTexts(path *ast.Node, scan *model.Scan) []string {
	texts := []string{tsx.Text(scan.SourceFile, path)}
	value := unwrapped(path)
	var declaration *ast.Node
	if ast.IsIdentifier(value) {
		declaration = firstDeclaration(scan.Checker.GetSymbolAtLocation(value))
	}
	if declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		coresyntaxast.IsConstDeclaration(declaration) &&
		declaration.Initializer() != nil {
		texts = append(texts, tsx.Text(ast.GetSourceFileOfNode(declaration), declaration.Initializer()))
	}
	return texts
}

func hasTransientName(texts []string) bool {
	for _, text := range texts {
		for _, word := range identifierWords.All(text) {
			if transientWords.Has(jskit.ToLowerCase(word.Groups[0])) {
				return true
			}
		}
	}
	return false
}

// A named settings path plus a loader returning defaults signals persistent
// preferences, unlike a generic read/write helper for rebuildable state.
func resetsPreferences(site *model.Site, typeChecker *checker.Checker) bool {
	path := unwrapped(site.Path)
	if !site.ReturnsDefault || !ast.IsIdentifier(path) {
		return false
	}
	loader := settingsLoaderPattern.Exec(functionName(site.Owner))
	pathMatch := settingsPathKind.Exec(strings.ReplaceAll(path.Text(), "_", ""))
	if loader == nil || pathMatch == nil || jskit.ToLowerCase(loader.Groups[1]) != jskit.ToLowerCase(pathMatch.Groups[1]) {
		return false
	}
	initial := unwrapped(coreresource.ConstInitializer(path, typeChecker))
	if initial == nil {
		return false
	}
	if ast.IsStringLiteralLike(initial) {
		return len(initial.Text()) > 0
	}
	_, found := coreboundary.SourceRelativePath(initial, typeChecker, 0)
	return found
}

// win32RootLength is `win32.parse(path).root.length` for a path that win32.isAbsolute accepts.
func win32RootLength(path string) int {
	if !isWin32Separator(path, 0) {
		// A drive letter and a separator: `C:\` or `C:/`.
		return 3
	}
	if len(path) > 1 && isWin32Separator(path, 1) {
		return uncRootLength(path)
	}
	return 1
}

func isWin32Separator(path string, index int) bool {
	return index < len(path) && (path[index] == '/' || path[index] == '\\')
}

// uncRootLength is the root length of a path that starts with two separators.
func uncRootLength(path string) int {
	length := len(path)
	// Matched double path separator at beginning
	cursor := 2
	last := cursor
	for cursor < length && !isWin32Separator(path, cursor) {
		cursor++
	}
	if cursor >= length || cursor == last {
		return 1
	}
	last = cursor
	for cursor < length && isWin32Separator(path, cursor) {
		cursor++
	}
	if cursor >= length || cursor == last {
		return 1
	}
	last = cursor
	for cursor < length && !isWin32Separator(path, cursor) {
		cursor++
	}
	if cursor == length {
		return cursor
	}
	if cursor != last {
		return cursor + 1
	}
	return 1
}

func isWin32Absolute(path string) bool {
	if len(path) == 0 {
		return false
	}
	if path[0] == '/' || path[0] == '\\' {
		return true
	}
	first := path[0]
	isDriveLetter := (first >= 'A' && first <= 'Z') || (first >= 'a' && first <= 'z')
	return isDriveLetter && len(path) > 2 && path[1] == ':' && (path[2] == '/' || path[2] == '\\')
}

func absolutePathKey(key string) bool {
	if !strings.HasPrefix(key, "s:") {
		return false
	}
	path := key[2:]
	return strings.HasPrefix(path, "/") || (isWin32Absolute(path) && win32RootLength(path) > 1)
}

// A relative key can match first even when a later absolute key proves that changing
// directories cannot affect the match.
func matchingWritePath(readKeys, writeKeys *jskit.Set[string], directoryChanges bool) (matches, stable bool) {
	for _, key := range writeKeys.Values() {
		if !readKeys.Has(key) {
			continue
		}
		if !directoryChanges || absolutePathKey(key) {
			return true, true
		}
		matches = true
	}
	return matches, false
}

// overwritingWrite is the first write that can follow the site's failure on the path it read.
func overwritingWrite(site *model.Site, writes []*model.Write, directoryChanges []*ast.Node, scan *model.Scan) *model.Write {
	readKeys := jskit.NewSet(coreboundary.PathKeys(site.Path, scan, true, 0)...)
	for _, candidate := range writes {
		matches, stable := matchingWritePath(readKeys, candidate.Keys, len(directoryChanges) > 0)
		if !matches {
			continue
		}
		var follows bool
		if stable {
			follows = followsFailure(site, candidate, scan, nil)
		} else {
			stableTo := func(call *ast.Node, readCall *ast.Node) bool {
				return stableDirectoryBetween(site.Path, call, directoryChanges, readCall)
			}
			follows = followsFailure(site, candidate, scan, stableTo)
		}
		if follows {
			return candidate
		}
	}
	return nil
}

func CheckParseFailureReset(context *rule.Context, file string) []*rule.Finding {
	sourceFile := context.File
	text := sourceFile.Text()
	if !strings.Contains(text, "catch") || !readCallPattern.Test(text) || coreresource.IsIgnoredSource(context.FS(), sourceFile, file) {
		return []*rule.Finding{}
	}
	scan := &model.Scan{
		SourceFile: sourceFile,
		Checker:    context.Checker,
		Ids:        jskit.NewMap[*ast.Node, int](),
		References: jskit.NewMap[*ast.Node, []*ast.Node](),
		CallSites:  jskit.NewMap[*ast.Node, []*ast.Node](),
		Wrappers:   jskit.NewMap[*ast.Node, []int](),
	}
	sites := []*model.Site{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		var site *model.Site
		if ast.IsTryStatement(node) {
			site = trySite(node, scan)
		} else if ast.IsCallExpression(node) {
			site = chainSite(node, scan)
		}
		if site != nil && !hasTransientName(site.Names) {
			sites = append(sites, site)
		}
		return false
	}, nil)
	if len(sites) == 0 {
		return []*rule.Finding{}
	}
	directoryChanges := directoryChangeSites(scan)
	writes := []*model.Write{}
	for _, write := range collectWrites(scan) {
		if !hasTransientName(pathTexts(write.Path, scan)) {
			writes = append(writes, write)
		}
	}
	findings := []*rule.Finding{}
	for _, site := range sites {
		found := overwritingWrite(site, writes, directoryChanges, scan)
		if found == nil {
			continue
		}
		writeLine := tsx.ECMALine(sourceFile, startOf(found.Call)) + 1
		finding := coreresource.FindingAt(
			sourceFile,
			file,
			site.Report,
			"parse-failure-resets-file",
			"After a read or parse failure, line "+strconv.Itoa(writeLine)+" can write to the same path and replace unreadable contents. Fall back only when the error code is ENOENT, or skip the write when parsing failed.",
		)
		if resetsPreferences(site, scan.Checker) {
			finding.Set("contextualReason", rule.Undefined)
			if sameMissingFileFallback(site, found, scan.Checker) {
				finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.PreferenceReset)
			}
		} else {
			finding.Set("contextualReason", "Resetting is harmless when the file only holds state the program can rebuild; it loses data when the file holds user edits or records that cannot be recreated.")
		}
		findings = append(findings, finding)
	}
	jskit.SortStable(findings, func(left *rule.Finding, right *rule.Finding) int {
		if lines := left.Line() - right.Line(); lines != 0 {
			return lines
		}
		return left.Column() - right.Column()
	})
	return findings
}

package requestnode2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/queryloopsrequest"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	httpModules          = []string{"got", "ky", "undici", "node-fetch", "axios", "superagent"}
	httpClientMethods    = []string{"get", "post", "put", "patch", "delete", "del", "request", "head", "options"}
	axiosTypes           = []string{"AxiosInstance", "AxiosStatic"}
	superagentPackages   = []string{"superagent", "@types/superagent"}
	superagentAgentTypes = []string{"Agent", "SAgent", "SuperAgent"}
	jsxFileRE            = jsre.MustCompile("\\.[jt]sx$", "i")
	sequentialHttpJSX    = rule.NewKey[bool](unitID + ".sequentialHttpJSX")
)

func propertyAccessCallee(call *ast.Node) *ast.Node {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsPropertyAccessExpression(callee) {
		return callee
	}
	return nil
}

func importedHttpModule(expression *ast.Node, typeChecker *checker.Checker) bool {
	binding := securitybindings.ImportedFrom(expression, typeChecker)
	return binding != nil && slices.Contains(httpModules, binding.Module)
}

func isHttpRequest(call *ast.Node, context *rule.Context) bool {
	if described := queryloopsrequest.DescribeCall(call, nil, nil); described != nil {
		if described.Library == model.HttpLibraryFetch {
			if queryloopsrequest.IsGlobalFetch(described.Receiver, context) {
				return true
			}
		} else if requestsql.IsDefaultAxios(described.Receiver, context) {
			return true
		}
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsIdentifier(callee) {
		binding := securitybindings.ImportedFrom(callee, context.Checker)
		if binding == nil || !slices.Contains(httpModules, binding.Module) {
			return false
		}
		if binding.Exported == nil {
			return true
		}
		exported := *binding.Exported
		if binding.Module == "axios" {
			// Named helpers such as isAxiosError and all do not send requests.
			switch exported {
			case "default", "postForm", "putForm", "patchForm":
				return true
			}
			return slices.Contains(httpClientMethods, exported)
		}
		return binding.Module != "superagent" || exported != "agent"
	}
	if !ast.IsPropertyAccessExpression(callee) || !slices.Contains(httpClientMethods, callee.Name().Text()) {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	return isPackageType(context, receiver, []string{"axios"}, axiosTypes) ||
		importedHttpModule(receiver, context.Checker) ||
		isPackageType(context, receiver, superagentPackages, superagentAgentTypes)
}

// `await fetch(url)`, `(await fetch(url)).json()` and `await fetch(url).then(parse)` all wait for
// the request.
func isAwaitedRequest(call *ast.Node) bool {
	node := call
	for {
		parent := tsx.Parent(node)
		switch {
		case ast.IsParenthesizedExpression(parent):
			node = parent
		case ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == node && ast.IsCallExpression(tsx.Parent(parent)):
			node = tsx.Parent(parent)
		default:
			return ast.IsAwaitExpression(parent)
		}
	}
}

// The request builder calls chained after the request: `client.get(url).set('X-Cursor', next)`.
// Their arguments carry values the request still depends on.
func requestChainCalls(call *ast.Node) []*ast.Node {
	calls := []*ast.Node{call}
	node := call
	for {
		parent := tsx.Parent(node)
		if ast.IsParenthesizedExpression(parent) {
			node = parent
			continue
		}
		if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == node {
			outer := ast.SkipOuterExpressions(tsx.Parent(parent), ast.OEKAll)
			if ast.IsCallExpression(outer) && tsx.Unreparse(outer.Expression()) == parent {
				calls = append(calls, outer)
				node = outer
				continue
			}
			node = parent
			continue
		}
		return calls
	}
}

func requestChainArguments(call *ast.Node) []*ast.Node {
	var argumentsList []*ast.Node
	for _, request := range requestChainCalls(call) {
		for _, argument := range tsx.Arguments(request) {
			argumentsList = append(argumentsList, tsx.Unreparse(argument))
		}
	}
	return argumentsList
}

// A return or break after one response is a fallback chain: the next request only runs if this one
// fails.
func leavesLoopEarly(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsReturnStatement(node) || ast.IsBreakStatement(node) {
		return true
	}
	return tsx.ForEachChildUntil(node, leavesLoopEarly)
}

func isAssignmentExpression(node *ast.Node) bool {
	if !ast.IsBinaryExpression(node) {
		return false
	}
	kind := node.AsBinaryExpression().OperatorToken.Kind
	return kind >= ast.KindFirstAssignment && kind <= ast.KindLastAssignment
}

func rootIdentifier(node *ast.Node) *ast.Node {
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	for ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		value = ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	}
	if ast.IsIdentifier(value) {
		return value
	}
	return nil
}

// A written binding keeps its symbol, not only its spelling, so a shadowing local with the same name
// is a different value. An unresolved binding keeps the textual match, the conservative choice.
type identifierWrite struct {
	name   string
	symbol *ast.Symbol
}

// A member write keeps its root identifier so a read of the same path matches on the binding, not
// only on the spelled path: a shadowing local can spell the same member without sharing the value.
type memberWrite struct {
	path string
	root *ast.Node
}

func identifierBindingSymbol(node *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if typeChecker == nil || !ast.IsIdentifier(node) {
		return nil
	}
	if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(node)
}

func collectAssignmentTargets(target *ast.Node, identifiers *[]identifierWrite, members *[]memberWrite, typeChecker *checker.Checker) {
	node := ast.SkipOuterExpressions(target, ast.OEKAll)
	switch node.Kind {
	case ast.KindIdentifier:
		*identifiers = append(*identifiers, identifierWrite{node.Text(), identifierBindingSymbol(node, typeChecker)})
		return
	case ast.KindObjectLiteralExpression:
		for _, property := range node.Properties() {
			switch property.Kind {
			case ast.KindShorthandPropertyAssignment:
				*identifiers = append(*identifiers, identifierWrite{property.Name().Text(), identifierBindingSymbol(property.Name(), typeChecker)})
			case ast.KindPropertyAssignment:
				collectAssignmentTargets(property.Initializer(), identifiers, members, typeChecker)
			case ast.KindSpreadAssignment:
				collectAssignmentTargets(property.Expression(), identifiers, members, typeChecker)
			}
		}
		return
	case ast.KindArrayLiteralExpression:
		for _, element := range node.Elements() {
			element = tsx.Unreparse(element)
			if ast.IsOmittedExpression(element) {
				continue
			}
			if ast.IsSpreadElement(element) {
				element = element.Expression()
			}
			collectAssignmentTargets(element, identifiers, members, typeChecker)
		}
		return
	case ast.KindBinaryExpression:
		if node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			collectAssignmentTargets(node.AsBinaryExpression().Left, identifiers, members, typeChecker)
			return
		}
	}
	path, ok := coresyntaxast.MemberPath(node)
	root := rootIdentifier(node)
	if ok && root != nil {
		*members = append(*members, memberWrite{path, root})
	}
}

func isFreshAllocation(value *ast.Node) bool {
	if value == nil {
		return false
	}
	expression := ast.SkipOuterExpressions(value, ast.OEKAll)
	return ast.IsObjectLiteralExpression(expression) || ast.IsArrayLiteralExpression(expression) || ast.IsNewExpression(expression)
}

func objectMemberInitializer(object *ast.Node, name string) *ast.Node {
	property, unknown := coresyntaxast.EffectiveProperty(object, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	return nil
}

// `const options = {}` declared inside the loop is allocated per iteration, so a write to one of its
// own members cannot carry into the next iteration. A nested member write mutates its receiver
// instead: `const options = { session: state }` is a fresh root, but `options.session` is shared, so
// `options.session.token = ...` still carries. A rebound variable or receiver can hold a shared
// object on some iteration, so it stays unverified.
func freshPerIterationReceiver(target memberWrite, loop coresyntaxast.LoopStatement, typeChecker *checker.Checker) bool {
	segments := strings.Split(target.path, ".")
	if len(segments) < 2 {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(target.root)
	if symbol == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	file := ast.GetSourceFileOfNode(loop)
	body := loop.Statement()
	if ast.GetSourceFileOfNode(declaration) != file || tsx.Start(file, declaration) < tsx.Start(file, body) || declaration.End() > body.End() {
		return false
	}
	value := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if !isFreshAllocation(value) {
		return false
	}
	// The last segment is the written member; every segment before it names a receiver that has to be
	// proven fresh in this iteration as well.
	for index := 1; index < len(segments)-1; index++ {
		object := ast.SkipOuterExpressions(value, ast.OEKAll)
		if !ast.IsObjectLiteralExpression(object) {
			return false
		}
		nested := objectMemberInitializer(object, segments[index])
		if !isFreshAllocation(nested) {
			return false
		}
		value = nested
	}
	receiver := strings.Join(segments[:len(segments)-1], ".")
	rebound := false
	var scan func(*ast.Node)
	scan = func(node *ast.Node) {
		if rebound {
			return
		}
		if isAssignmentExpression(node) {
			assigned := ast.SkipOuterExpressions(node.AsBinaryExpression().Left, ast.OEKAll)
			if ast.IsIdentifier(assigned) {
				if typeChecker.GetSymbolAtLocation(assigned) == symbol {
					rebound = true
				}
			} else {
				// Only a write that replaces the receiver itself breaks the proven-fresh chain; a write below
				// it is the member write under consideration.
				if path, ok := coresyntaxast.MemberPath(assigned); ok && path == receiver {
					rebound = true
				}
			}
		}
		tsx.ForEachChild(node, scan)
	}
	scan(body)
	return !rebound
}

type loopWrites struct {
	identifiers []identifierWrite
	members     []memberWrite
}

// `next = ...`, `({ next } = ...)` and `({ next: state.next } = ...)` all carry a value into the next
// iteration: a binding is reassigned by name, a member by the path a request reads. Writes inside a
// nested function count too, because it can run during the iteration (an invoked closure replacing
// the cursor) and then the value is no longer provably per-item.
func collectLoopWrites(node *ast.Node, writes *loopWrites, loop coresyntaxast.LoopStatement, typeChecker *checker.Checker) {
	if isAssignmentExpression(node) {
		var targets []memberWrite
		collectAssignmentTargets(node.AsBinaryExpression().Left, &writes.identifiers, &targets, typeChecker)
		for _, target := range targets {
			if loop != nil && typeChecker != nil && freshPerIterationReceiver(target, loop, typeChecker) {
				continue
			}
			writes.members = append(writes.members, target)
		}
	}
	tsx.ForEachChild(node, func(child *ast.Node) { collectLoopWrites(child, writes, loop, typeChecker) })
}

func collectLoopNames(node *ast.Node, names *jskit.Set[string]) {
	if isAssignmentExpression(node) {
		coresyntaxast.AssignmentTargetNames(tsx.Unreparse(node.AsBinaryExpression().Left), names, nil)
	}
	tsx.ForEachChild(node, func(child *ast.Node) { collectLoopNames(child, names) })
}

func mentionsWrittenIdentifier(node *ast.Node, written identifierWrite, typeChecker *checker.Checker) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(current) && current.Text() == written.name {
			symbol := identifierBindingSymbol(current, typeChecker)
			if written.symbol == nil || symbol == nil || symbol == written.symbol {
				found = true
				return
			}
		}
		tsx.ForEachChild(current, visit)
	}
	visit(node)
	return found
}

func mentionsBoundMember(node *ast.Node, written memberWrite, typeChecker *checker.Checker) bool {
	if read, ok := coresyntaxast.MemberPath(node); ok && coresyntaxast.WriteFeedsRead(written.path, read) {
		var readSymbol *ast.Symbol
		if root := rootIdentifier(node); root != nil {
			readSymbol = typeChecker.GetSymbolAtLocation(root)
		}
		writtenSymbol := typeChecker.GetSymbolAtLocation(written.root)
		// An unresolved binding keeps the textual match, which is the conservative choice.
		if readSymbol == nil || writtenSymbol == nil || readSymbol == writtenSymbol {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return mentionsBoundMember(child, written, typeChecker) })
}

// A variable or member the loop reassigns and the request reads (a cursor, a token) carries one
// iteration into the next. The read can sit on a builder call chained after the request.
func readsLoopCarriedValue(call *ast.Node, loop coresyntaxast.LoopStatement, typeChecker *checker.Checker) bool {
	var writes loopWrites
	collectLoopWrites(loop.Statement(), &writes, loop, typeChecker)
	argumentsList := requestChainArguments(call)
	for _, written := range writes.identifiers {
		for _, argument := range argumentsList {
			if mentionsWrittenIdentifier(argument, written, typeChecker) {
				return true
			}
		}
	}
	for _, member := range writes.members {
		for _, argument := range argumentsList {
			if mentionsBoundMember(argument, member, typeChecker) {
				return true
			}
		}
	}
	return false
}

func isIndependentRequestLoop(call *ast.Node, loop model.RepeatOwner, typeChecker *checker.Checker) bool {
	if loop == nil || !coresyntaxast.IsLoopStatement(loop) {
		return false
	}
	if ast.IsForOfStatement(loop) && loop.AsForInOrOfStatement().AwaitModifier != nil {
		return false
	}
	if ormorm.IsSequentialByDesign(call, loop) || ormorm.IteratesArrayLiteral(loop) {
		return false
	}
	return !leavesLoopEarly(loop.Statement()) && !readsLoopCarriedValue(call, loop, typeChecker)
}

func unReassignedLoopInitializer(expression *ast.Node, loop model.RepeatOwner, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(expression) {
		return nil
	}
	if constInit := perfanalysis.InitializerOf(expression, typeChecker); constInit != nil {
		return constInit
	}
	if loop == nil || !coresyntaxast.IsLoopStatement(loop) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	if collections.FindRepeatOwner(declaration, typeChecker) != loop {
		return nil
	}
	assigned := jskit.NewSet[string]()
	// A `let` rebound anywhere in the loop body is not provably fresh for every iteration, so the
	// receiver stays unverified and the session check runs.
	collectLoopNames(loop.Statement(), assigned)
	if assigned.Has(expression.Text()) {
		return nil
	}
	return ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
}

func isSuperAgentFactoryCall(creation *ast.Node, typeChecker *checker.Checker) bool {
	if factory := propertyAccessCallee(creation); factory != nil {
		if factory.Name().Text() != "agent" {
			return false
		}
		binding := securitybindings.ImportedFrom(tsx.Unreparse(factory.Expression()), typeChecker)
		return binding != nil && binding.Module == "superagent"
	}
	callee := ast.SkipOuterExpressions(creation.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(callee) {
		return false
	}
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	return binding != nil && binding.Module == "superagent" && binding.Exported != nil && *binding.Exported == "agent"
}

// A destructuring assignment writes its bound names, not a member path; a write back to the
// receiver through a pattern still ends the fresh-per-iteration guarantee.
func patternWritesSymbol(target *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	node := ast.SkipOuterExpressions(target, ast.OEKAll)
	switch node.Kind {
	case ast.KindIdentifier:
		return typeChecker.GetSymbolAtLocation(node) == symbol
	case ast.KindObjectLiteralExpression:
		for _, property := range node.Properties() {
			switch property.Kind {
			case ast.KindShorthandPropertyAssignment:
				if typeChecker.GetShorthandAssignmentValueSymbol(property) == symbol {
					return true
				}
			case ast.KindPropertyAssignment:
				if patternWritesSymbol(property.Initializer(), symbol, typeChecker) {
					return true
				}
			case ast.KindSpreadAssignment:
				if patternWritesSymbol(property.Expression(), symbol, typeChecker) {
					return true
				}
			}
		}
	case ast.KindArrayLiteralExpression:
		for _, element := range node.Elements() {
			element = tsx.Unreparse(element)
			if ast.IsOmittedExpression(element) {
				continue
			}
			if ast.IsSpreadElement(element) {
				element = element.Expression()
			}
			if patternWritesSymbol(element, symbol, typeChecker) {
				return true
			}
		}
	case ast.KindBinaryExpression:
		if node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			return patternWritesSymbol(node.AsBinaryExpression().Left, symbol, typeChecker)
		}
	}
	return false
}

// `let client = superagent.agent()` declared outside a loop whose body assigns `client =
// superagent.agent()` before the request: every iteration starts from a fresh agent, so the requests
// do not share a session. Any other write leaves the receiver unverified.
func loopEstablishesFreshAgent(receiver, call *ast.Node, loop model.RepeatOwner, typeChecker *checker.Checker) bool {
	if loop == nil || !coresyntaxast.IsLoopStatement(loop) || !ast.IsBlock(loop.Statement()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil {
		return false
	}
	topLevelAssignments := jskit.NewSet[*ast.Node]()
	for _, statement := range tsx.Statements(loop.Statement()) {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		assignment := ast.SkipOuterExpressions(statement.Expression(), ast.OEKAll)
		if !isAssignmentExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			continue
		}
		target := ast.SkipOuterExpressions(assignment.AsBinaryExpression().Left, ast.OEKAll)
		if ast.IsIdentifier(target) && typeChecker.GetSymbolAtLocation(target) == symbol {
			topLevelAssignments.Add(assignment)
		}
	}
	if topLevelAssignments.Len() == 0 {
		return false
	}
	otherWrite := false
	var scan func(*ast.Node)
	scan = func(node *ast.Node) {
		if otherWrite {
			return
		}
		if isAssignmentExpression(node) && patternWritesSymbol(node.AsBinaryExpression().Left, symbol, typeChecker) {
			fresh := ast.SkipOuterExpressions(node.AsBinaryExpression().Right, ast.OEKAll)
			if !topLevelAssignments.Has(node) || !ast.IsCallExpression(fresh) || !isSuperAgentFactoryCall(fresh, typeChecker) {
				otherWrite = true
				return
			}
		}
		tsx.ForEachChild(node, scan)
	}
	scan(loop.Statement())
	if otherWrite {
		return false
	}
	// The fresh agent has to exist before the request starts; an assignment whose initializer contains
	// the request runs it first and keeps the previous iteration's agent.
	start := tsx.Start(ast.GetSourceFileOfNode(call), call)
	for _, assignment := range topLevelAssignments.Values() {
		if assignment.End() < start {
			return true
		}
	}
	return false
}

func sharesSuperAgentSession(call *ast.Node, loop model.RepeatOwner, context *rule.Context) bool {
	callee := propertyAccessCallee(call)
	if callee == nil {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	if !isPackageType(context, receiver, superagentPackages, superagentAgentTypes) {
		return false
	}
	expression := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	if binding := securitybindings.ImportedFrom(expression, context.Checker); binding != nil && binding.Module == "superagent" {
		return false
	}
	creation := expression
	if ast.IsIdentifier(expression) {
		creation = unReassignedLoopInitializer(expression, loop, context.Checker)
	}
	if creation != nil {
		if binding := securitybindings.ImportedFrom(creation, context.Checker); binding != nil && binding.Module == "superagent" {
			return false
		}
	}
	if creation == nil {
		return !(ast.IsIdentifier(expression) && loopEstablishesFreshAgent(expression, call, loop, context.Checker))
	}
	if !ast.IsCallExpression(creation) {
		return true
	}
	isFreshAgent := isSuperAgentFactoryCall(creation, context.Checker) && loop != nil && collections.FindRepeatOwner(creation, context.Checker) == loop
	return !isFreshAgent
}

func isAwaitedServerCall(call *ast.Node, context *rule.Context) bool {
	if !isAwaitedRequest(call) {
		return false
	}
	// The extension is constant for the file, but server-side execution depends on the enclosing function.
	jsx := sequentialHttpJSX.InFile(context, func() bool { return jsxFileRE.Test(context.File.FileName()) })
	return !jsx || requestsql.RunsOnServerInJsxFile(call)
}

func checkSequentialHttp(call *ast.Node, context *rule.Context) {
	const ruleID = "sequential-http-in-loop"
	if !isAwaitedServerCall(call, context) || !isHttpRequest(call, context) {
		return
	}
	loop := collections.FindRepeatOwner(call, context.Checker)
	if !isIndependentRequestLoop(call, loop, context.Checker) || sharesSuperAgentSession(call, loop, context) {
		return
	}
	reviewReason := ""
	sourceFile := ast.GetSourceFileOfNode(call)
	if requestnode.IsTestSource(context.FS(), sourceFile.FileName()) || sharedmisc.ClassifyExecutionContextOf(context, sourceFile, nil).Runtime == "test-fixture" {
		reviewReason = "Runs in a test or evaluation source rather than a request path."
	}
	domain := ormprisma.LoopDomainLoopDomain(call, context)
	if reviewReason == "" {
		if bounded, ok := ormprisma.BoundedDomainReason(domain); ok {
			reviewReason = bounded
		} else if reason := ormorm.LoopReviewReason(call, loop, context.Checker, ruleID); reason != nil {
			reviewReason = *reason
		}
	}
	// Evidence alone decides confirmation; settings withdraw it when a contextual reason survives.
	var details *rule.Object
	if reviewReason == "" && readsExternalList(call, loop, context) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.ExternalListReads)
	} else if confirmed := ormprisma.ConfirmedSourceDetails(domain); confirmed != nil {
		details = confirmed.Extra
	}
	context.Report(call, ruleID,
		"Awaiting an HTTP request inside a loop runs the requests one after another, so total latency grows with the number of items. Start independent requests together with `Promise.all`, or with a bounded pool such as `p-limit` when the list can be large or the API rate-limits.",
		reviewReason, details)
}

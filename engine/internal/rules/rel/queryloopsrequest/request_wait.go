package queryloopsrequest

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// A server that stands in for a real one while developing or testing.
	standInServer = jsre.MustCompile(`(?:^|[/._-])[a-z]*(?:mock|stub|fake)s?(?:[/._-]|$)`, "i")
	// Next.js, SvelteKit and Astro answer such a route from a copy made at build time.
	prebuiltRoute = jsre.MustCompile(`\bexport\s+const\s+(?:dynamic\s*=\s*["']force-static["']|prerender\s*=\s*true\b)`, "")
	// Members of an Express, Fastify or Node response that answer the request.
	answersRequest = jsre.MustCompile(`^(?:end|json|jsonp|send|sendStatus|redirect|render)$`, "")
	reactionMethod = jsre.MustCompile(`^(?:then|catch|finally)$`, "")
	waitsForEvery  = jsre.MustCompile(`^(?:all|allSettled)$`, "")
	projectLimits  = rule.NewKey[map[model.HttpLibrary]bool]("queryloopsrequest.projectLimits")
	remoteOrigin   = jsre.MustCompile(`^https?://(?:[a-z0-9-]+\.)+[a-z]{2,}(?::[0-9]+)?(?:[/?#]|$)`, "i")
)

// Reject files that cannot set a client default before visiting their nodes.
// Only syntax can distinguish actual setup from comments or code samples.
func possibleLimitSetter(text string, library model.HttpLibrary) bool {
	switch library {
	case model.HttpLibraryFetch:
		return strings.Contains(text, globalDispatcherSetter) ||
			strings.Contains(text, "global") && strings.Contains(text, "fetch") && strings.Contains(text, "=")
	case model.HttpLibraryAxios:
		return strings.Contains(text, "axios") && strings.Contains(text, "defaults") ||
			strings.Contains(text, "interceptors") && strings.Contains(text, "request")
	}
	return false
}

func replacesGlobalFetch(node *ast.Node, context *rule.Context) bool {
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	left := sharedmisc.UnwrapExpression(node.AsBinaryExpression().Left)
	member, ok := coresyntaxast.MemberAccess(left)
	if !ok || member.Name != "fetch" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(member.Receiver)
	if !ast.IsIdentifier(receiver) || receiver.Text() != "global" && receiver.Text() != "globalThis" {
		return false
	}
	return context.Checker == nil || coresyntaxast.IsUnshadowedGlobal(receiver, receiver.Text(), context.Checker)
}

func usesClientDefaults(node *ast.Node) bool {
	member, ok := coresyntaxast.MemberAccess(node)
	if !ok {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(member.Receiver)
	name, _ := coresyntaxast.StaticMemberName(receiver)
	if ast.IsIdentifier(receiver) {
		name = receiver.Text()
	}
	return name == "axios" && member.Name == "defaults" ||
		name == "interceptors" && member.Name == "request"
}

func setsClientLimit(file *ast.SourceFile, library model.HttpLibrary, context *rule.Context) bool {
	if file == nil {
		return possibleLimitSetter(context.Text, library)
	}
	if !possibleLimitSetter(file.Text(), library) {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if library == model.HttpLibraryFetch {
			if replacesGlobalFetch(node, context) || isDispatcherCall(node) {
				return true
			}
		} else if usesClientDefaults(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(file.AsNode())
}

// projectSetsLimit reports a project that may limit all its fetch or axios calls in one place.
func projectSetsLimit(library model.HttpLibrary, context *rule.Context) bool {
	if context.Program == nil || context.Program.TS == nil {
		return setsClientLimit(context.File, library, context)
	}
	return projectLimits.InProgram(context.Program, func() map[model.HttpLibrary]bool {
		found := map[model.HttpLibrary]bool{}
		for _, file := range context.Program.TS.GetSourceFiles() {
			if file.IsDeclarationFile {
				continue
			}
			for _, client := range []model.HttpLibrary{model.HttpLibraryFetch, model.HttpLibraryAxios} {
				if !found[client] && setsClientLimit(file, client, context) {
					// A test replaces fetch for itself only.
					found[client] = !isTestFile(file, context)
				}
			}
			if found[model.HttpLibraryFetch] && found[model.HttpLibraryAxios] {
				break
			}
		}
		return found
	})[library]
}

func isPromiseCombinator(call *ast.Node) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && ast.IsIdentifier(callee.Expression()) &&
		callee.Expression().Text() == "Promise" && waitsForEvery.Test(callee.Name().Text())
}

// methodCallOn returns the call `value.method(...)` whose receiver is value, and the name of its method.
func methodCallOn(value *ast.Node) (call *ast.Node, method string) {
	access := tsx.Parent(value)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != value {
		return nil, ""
	}
	call = tsx.Parent(access)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
		return nil, ""
	}
	return call, access.Name().Text()
}

// waitPoint follows a promise to the place where the code waits for it: the await, or the return that hands it to
// the framework. It is nil when nothing shows that the code waits, for instance for a promise passed to another function.
func waitPoint(promise, handler *ast.Node, context *rule.Context) *ast.Node {
	for {
		promise = sharedmisc.OutermostExpression(promise)
		parent := tsx.Parent(promise)
		if chained, method := methodCallOn(promise); chained != nil && reactionMethod.Test(method) {
			promise = chained
			continue
		}
		switch parent.Kind {
		case ast.KindAwaitExpression:
			return waitOfFunction(parent, handler, context)
		case ast.KindReturnStatement:
			return waitOfFunction(parent, handler, context)
		case ast.KindArrowFunction:
			return waitOfFunction(promise, handler, context)
		case ast.KindArrayLiteralExpression:
			if !isPromiseCombinator(tsx.Parent(parent)) {
				return nil
			}
			promise = tsx.Parent(parent)
		case ast.KindVariableDeclaration:
			uses := constUses(parent, context.Checker)
			if len(uses) != 1 {
				return nil
			}
			promise = uses[0]
		case ast.KindExpressionStatement:
			// `fetch(url).then((answer) => res.send(answer))`: the visitor waits for the reaction.
			if !containsAnswer(promise, responseName(handler)) {
				return nil
			}
			return waitOfFunction(promise, handler, context)
		default:
			return nil
		}
	}
}

// waitOfFunction returns point when the handler itself waits there. A callback counts when the handler waits for
// `Promise.all(items.map(callback))`, or when the callback is the code that answers the request afterwards.
func waitOfFunction(point, handler *ast.Node, context *rule.Context) *ast.Node {
	function := coresyntaxast.EnclosingFunction(point)
	if function == handler {
		return point
	}
	callback := sharedmisc.OutermostExpression(function)
	mapping := tsx.Parent(callback)
	if !ast.IsCallExpression(mapping) || !slices.Contains(tsx.Arguments(mapping), callback) {
		return nil
	}
	callee := tsx.Unreparse(mapping.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "map" && isPromiseCombinator(tsx.Parent(sharedmisc.OutermostExpression(mapping))) {
		return waitPoint(tsx.Parent(sharedmisc.OutermostExpression(mapping)), handler, context)
	}
	if answersAfter(point, function, handler) {
		return point
	}
	return nil
}

func responseName(handler *ast.Node) string {
	parameters := tsx.Parameters(handler)
	if len(parameters) < 2 {
		return ""
	}
	name, _ := requestsources.ParameterName(parameters[1])
	return name
}

// answers reports `res.json(...)` and `res.status(404).end()`.
func answers(call *ast.Node, response string) bool {
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) ||
		!answersRequest.Test(tsx.Unreparse(call.Expression()).Name().Text()) {
		return false
	}
	receiver := call
	for ast.IsCallExpression(receiver) || ast.IsPropertyAccessExpression(receiver) {
		receiver = tsx.Unreparse(receiver.Expression())
	}
	return ast.IsIdentifier(receiver) && receiver.Text() == response
}

func containsAnswer(node *ast.Node, response string) bool {
	return response != "" && (answers(node, response) ||
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return containsAnswer(child, response) }))
}

func answersAfter(point, function, handler *ast.Node) bool {
	response := responseName(handler)
	return response != "" && tsx.ForEachChildUntil(function.Body(), func(node *ast.Node) bool { return containsAnswerAfter(node, point, response) })
}

func containsAnswerAfter(node, point *ast.Node, response string) bool {
	if node.End() <= point.Pos() {
		return false
	}
	return node.Pos() >= point.Pos() && answers(node, response) ||
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return containsAnswerAfter(child, point, response) })
}

// alreadyAnswered reports `res.status(202).end(); await fetch(url)`: the visitor has the answer before the call starts.
func alreadyAnswered(point, handler *ast.Node) bool {
	response := responseName(handler)
	for child, parent := point, tsx.Parent(point); response != "" && child != handler && parent != nil; child, parent = parent, tsx.Parent(parent) {
		if !ast.IsBlock(parent) {
			continue
		}
		for _, statement := range tsx.Statements(parent) {
			if statement == child {
				break
			}
			if ast.IsExpressionStatement(statement) && answers(sharedmisc.UnwrapExpression(statement.Expression()), response) {
				return true
			}
		}
	}
	return false
}

var servesNoUserKey = rule.NewKey[bool]("queryloopsrequest.serves-no-user")

// servesNoUser: a stand-in server or a route built ahead of time answers no waiting user.
func servesNoUser(context *rule.Context) bool {
	return servesNoUserKey.InFile(context, func() bool {
		return standInServer.Test(requestnode.RootRelativePath(context.FS(), context.File.FileName())) || prebuiltRoute.Test(context.Text)
	})
}

// holdsUserRequest reports a call that a visitor waits for: a request handler of a real server waits for the answer
// before it gives its own, and nothing in the project limits the call.
func holdsUserRequest(call *ast.Node, library model.HttpLibrary, context *rule.Context) bool {
	handler := requestsources.EnclosingRequestHandler(call)
	if handler == nil {
		return false
	}
	if servesNoUser(context) {
		return false
	}
	point := waitPoint(call, handler, context)
	return point != nil && !alreadyAnswered(point, handler) && !passesBodyOn(call, nil, context) && !projectSetsLimit(library, context)
}

// A template can substitute a different host unless its fixed part already ends the authority.
func explicitRemoteURL(argument *ast.Node, context *rule.Context) bool {
	url := sharedmisc.UnwrapExpression(argument)
	if ast.IsIdentifier(url) {
		url = sharedmisc.ConstInitializer(url, context.Checker)
	}
	if url == nil {
		return false
	}
	var prefix string
	switch {
	case ast.IsTemplateExpression(url):
		template := url.AsTemplateExpression()
		prefix = template.Head.Text()
		// A literal base bound to a const can establish the host, provided
		// the following text closes the authority before any dynamic input.
		if prefix == "" && len(template.TemplateSpans.Nodes) > 0 {
			first := template.TemplateSpans.Nodes[0].AsTemplateSpan()
			base := sharedmisc.UnwrapExpression(first.Expression)
			if ast.IsIdentifier(base) {
				base = sharedmisc.ConstInitializer(base, context.Checker)
			}
			if base == nil || !ast.IsStringLiteralLike(base) {
				return false
			}
			prefix = base.Text() + first.Literal.Text()
		}
		_, authority, found := strings.Cut(prefix, "://")
		if !found || !strings.ContainsAny(authority, "/?#") {
			return false
		}
	case ast.IsStringLiteralLike(url):
		prefix = url.Text()
	default:
		return false
	}
	lower := strings.ToLower(prefix)
	return remoteOrigin.Test(lower) && !strings.Contains(lower, ".local")
}

// Options under which a missing limit is no proof: an agent or dispatcher may carry its own timeouts, a token can
// cancel the request, and `duplex` streams an upload that a limit on the whole call would cut.
var ownLimitKeys = []string{"dispatcher", "httpAgent", "httpsAgent", "cancelToken", "duplex"}

// Only plain Axios configs with a single literal URL can stand in for a positional address.
// A spread, adapter, agent or other transport setting can change the destination or deadline.
func axiosLiteralURL(options *ast.Node) *ast.Node {
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	var url *ast.Node
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return nil
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known {
			return nil
		}
		switch name {
		case "url":
			if url != nil {
				return nil
			}
			url = sharedmisc.UnwrapExpression(property.Initializer())
			if !ast.IsStringLiteralLike(url) {
				return nil
			}
		case "method", "headers", "params":
		default:
			return nil
		}
	}
	return url
}

func directRequest(call *ast.Node, target *model.HttpCallDescription, context *rule.Context) bool {
	arguments := tsx.Arguments(call)
	if target.OptionsIndex == 0 {
		url := axiosLiteralURL(sharedmisc.UnwrapExpression(arguments[0]))
		return target.Library == model.HttpLibraryAxios && len(arguments) == 1 && url != nil && explicitRemoteURL(url, context)
	}
	if !(explicitRemoteURL(arguments[0], context) || configuredAddress(arguments[0], context, 0)) {
		return false
	}
	if len(arguments) <= target.OptionsIndex {
		return true
	}
	options := sharedmisc.UnwrapExpression(arguments[target.OptionsIndex])
	if !ast.IsObjectLiteralExpression(options) || !literalLacksLimit(options, target.LimitKeys) ||
		!literalLacksLimit(options, ownLimitKeys) {
		return false
	}
	return !slices.ContainsFunc(options.Properties(), ast.IsSpreadAssignment)
}

func awaitedRequest(call *ast.Node, context *rule.Context) *ast.Node {
	for {
		promise := sharedmisc.OutermostExpression(call)
		parent := tsx.Parent(promise)
		if parent != nil && ast.IsAwaitExpression(parent) {
			return parent
		}
		// The caller of an async function waits for the request it returns.
		if parent != nil && ast.IsReturnStatement(parent) && coresyntaxast.IsAsyncFunction(coresyntaxast.EnclosingFunction(parent)) {
			return promise
		}
		if chained, method := methodCallOn(promise); chained != nil && reactionMethod.Test(method) {
			call = chained
			continue
		}
		if !ast.IsArrayLiteralExpression(parent) {
			return nil
		}
		combinator := tsx.Parent(parent)
		if !isPromiseCombinator(combinator) || len(tsx.Arguments(combinator)) != 1 ||
			!coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(combinator.Expression()).Expression(), "Promise", context.Checker) {
			return nil
		}
		call = combinator
	}
}

func importsServerOnly(source *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ImportClause == nil && ast.IsStringLiteral(declaration.ModuleSpecifier) && declaration.ModuleSpecifier.Text() == "server-only" {
			return true
		}
	}
	return false
}

// rawResponseReturner is the function around a request whose caller may stream the response it returns. Clients other
// than these read the whole body before they answer.
func rawResponseReturner(call *ast.Node, library model.HttpLibrary) *ast.Node {
	switch library {
	case model.HttpLibraryFetch, model.HttpLibraryUndici, model.HttpLibraryNodeFetch:
		return coresyntaxast.EnclosingFunction(call)
	}
	return nil
}

func deadlineEvidence(call *ast.Node, target *model.HttpCallDescription, runtime sharedmisc.ExecutionRuntime, context *rule.Context) string {
	handlerWaits := holdsUserRequest(call, target.Library, context)
	server := runtime == sharedmisc.RuntimeNodeServer ||
		(runtime == sharedmisc.RuntimeUnknown && (importsServerOnly(context.File) || showsServerCode(call, context)))
	if !server && runtime == sharedmisc.RuntimeUnknown && target.Library == model.HttpLibraryFetch {
		server = awaitedByServerCaller(call, context)
	}
	if !handlerWaits && (!server || requestsources.EnclosingRequestHandler(call) != nil ||
		servesNoUser(context)) {
		return ""
	}
	if awaitedRequest(call, context) != nil && directRequest(call, target, context) &&
		((handlerWaits && !passesBodyOn(call, requestsources.EnclosingRequestHandler(call), context)) ||
			(!handlerWaits && !passesBodyOn(call, rawResponseReturner(call, target.Library), context) && !projectSetsLimit(target.Library, context))) {
		return evidence.NoDeadline
	}
	if handlerWaits {
		return handlerCallEvidence
	}
	return ""
}

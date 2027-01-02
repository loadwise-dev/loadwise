package coreboundary

import (
	"math"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	guards "github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type boundarySource string

const (
	requestInput boundarySource = "request input"
	parsedJSON   boundarySource = "parsed JSON"
	responseData boundarySource = "response data"

	// How far below the untyped value the first read that can throw sits: req.body.user is fine,
	// req.body.user.email is the second level.
	firstRiskyDepth = 2
	// Source text quoted in a message is cut at this many characters.
	maxDisplayLength = 60
)

var (
	// Tool configuration reads its own project's files.
	configFile        = jsre.MustCompile(`\.config\.[cm]?[jt]sx?$`, "")
	requestPattern    = jsre.MustCompile(`^req(?:uest)?$`, "")
	koaContextPattern = jsre.MustCompile(`^(?:ctx|context)$`, "")
)

func isRequestInput(node *ast.Node) bool {
	switch node.Name().Text() {
	case "body", "query", "params":
	default:
		return false
	}
	receiver := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	if guards.IdentifierNamed(receiver, "", requestPattern) {
		return true
	}
	// Koa keeps the request one level down: ctx.request.body.
	return ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "request" &&
		guards.IdentifierNamed(tsx.Unreparse(receiver.Expression()), "", koaContextPattern)
}

func isKoaContextInput(node *ast.Node) bool {
	name := node.Name().Text()
	return (name == "query" || name == "params") &&
		guards.IdentifierNamed(ast.SkipOuterExpressions(node.Expression(), ast.OEKAll), "", koaContextPattern)
}

func isJsonParse(call *ast.Node) bool {
	callee := tsx.Unreparse(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && guards.IdentifierNamed(tsx.Unreparse(callee.Expression()), "JSON", nil) && callee.Name().Text() == "parse"
}

// JSON.parse(JSON.stringify(value)) copies a value the program already holds, so the copy is as trusted as value.
func clonedValue(node *ast.Node) *ast.Node {
	if !ast.IsCallExpression(node) || !isJsonParse(node) || len(tsx.Arguments(node)) != 1 {
		return nil
	}
	serialized := ast.SkipOuterExpressions(tsx.Unreparse(tsx.Arguments(node)[0]), ast.OEKAll)
	if !ast.IsCallExpression(serialized) || len(tsx.Arguments(serialized)) == 0 {
		return nil
	}
	callee := tsx.Unreparse(serialized.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "stringify" ||
		!guards.IdentifierNamed(tsx.Unreparse(callee.Expression()), "JSON", nil) {
		return nil
	}
	return tsx.Unreparse(tsx.Arguments(serialized)[0])
}

// await response.json(): the body of a fetch or Request is untyped until validated.
func isAwaitedJson(node *ast.Node) bool {
	if !ast.IsAwaitExpression(node) {
		return false
	}
	call := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 0 {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "json"
}

// ky.get(url).json<Shape>() names the shape the author expects, like a declared type. json<any>() does not.
func declaresBodyType(node *ast.Node) bool {
	call := node
	if ast.IsAwaitExpression(node) {
		call = ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	}
	if !ast.IsCallExpression(call) || len(call.TypeArguments()) == 0 {
		return false
	}
	declared := call.TypeArguments()[0]
	return declared.Kind != ast.KindAnyKeyword && declared.Kind != ast.KindUnknownKeyword
}

type axiosBindings struct {
	imported bool
	ambient  bool
	// Only `import type`: the file cannot call axios itself, but can hold a client declared with its types.
	typeOnly bool
}

var axiosImportByFile = rule.NewKey[axiosBindings]("R-rel-core-boundary.axiosImportByFile")

// Cached because every .data read in the file asks.
func axiosClients(context *rule.Context) axiosBindings {
	return axiosImportByFile.InFile(context, func() axiosBindings {
		var clients axiosBindings
		if !strings.Contains(context.Text, "axios") {
			return clients
		}
		relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
			if ast.IsVariableDeclaration(node) && node.LoadFlags()&ast.NodeFlagsAmbient != 0 &&
				ast.IsIdentifier(node.Name()) && node.Name().Text() == "axios" {
				clients.ambient = true
			}
			if !ast.IsImportOrImportEqualsDeclaration(node) && !ast.IsRequireCall(node, true) && !ast.IsImportCall(node) {
				return false
			}
			module := ast.GetExternalModuleName(node)
			if module == nil || !ast.IsStringLiteralLike(module) || module.Text() != "axios" {
				return false
			}
			if ast.IsImportDeclaration(node) && node.ImportClause() != nil && node.ImportClause().IsTypeOnly() {
				clients.typeOnly = true
				return false
			}
			clients.imported = !ast.IsTypeOnlyImportDeclaration(node)
			return clients.imported
		}, nil)
		return clients
	})
}

// axios resolves await axios.get(url) to a response whose data is any.
func isAxiosData(node *ast.Node, context *rule.Context) bool {
	if node.Name().Text() != "data" {
		return false
	}
	clients := axiosClients(context)
	if !clients.imported && !clients.ambient && !clients.typeOnly {
		return false
	}
	receiver := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
	awaited := receiver
	if ast.IsIdentifier(receiver) {
		awaited = coreresource.ConstInitializer(receiver, context.Checker)
	}
	if awaited == nil {
		return false
	}
	awaited = ast.SkipOuterExpressions(awaited, ast.OEKAll)
	if !ast.IsAwaitExpression(awaited) {
		return false
	}
	if clients.imported {
		return true
	}
	// An ambient Axios client, or one declared with an imported axios type, supplies
	// its own response type. Only follow that client, never other awaits in the file.
	call := ast.SkipOuterExpressions(awaited.Expression(), ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	client := ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	if clients.typeOnly && isDeclaredByAxios(client, context.Checker) {
		return true
	}
	if !clients.ambient || !ast.IsIdentifier(client) || client.Text() != "axios" {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(client)
	return symbol != nil && len(symbol.Declarations) == 1 && ast.IsVariableDeclaration(symbol.Declarations[0]) &&
		symbol.Declarations[0].LoadFlags()&ast.NodeFlagsAmbient != 0
}

// isDeclaredByAxios reports `this.http` or `http` whose written type is imported from axios.
func isDeclaredByAxios(client *ast.Node, typeChecker *checker.Checker) bool {
	name := client
	if ast.IsPropertyAccessExpression(client) {
		name = client.Name()
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	typeNode := tsx.DeclaredType(symbol.ValueDeclaration)
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
		return false
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	for ast.IsQualifiedName(typeName) {
		typeName = typeName.AsQualifiedName().Left
	}
	imported := typeChecker.GetSymbolAtLocation(typeName)
	return imported != nil && slices.ContainsFunc(imported.Declarations, func(declaration *ast.Node) bool {
		if !isImportDeclaration(declaration) {
			return false
		}
		statement := tsx.FindAncestor(declaration, ast.IsImportDeclaration)
		if statement == nil {
			return false
		}
		module := ast.GetExternalModuleName(statement)
		return module != nil && ast.IsStringLiteralLike(module) && module.Text() == "axios"
	})
}

func isImportDeclaration(declaration *ast.Node) bool {
	return ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) ||
		ast.IsNamespaceImport(declaration) || ast.IsImportEqualsDeclaration(declaration)
}

// private client: AxiosInstance: a declared type that is itself imported.
func isDeclaredWithImportedType(declaration *ast.Node, typeChecker *checker.Checker) bool {
	if declaration == nil || !(ast.IsPropertyDeclaration(declaration) || ast.IsParameterDeclaration(declaration)) {
		return false
	}
	typeNode := tsx.DeclaredType(declaration)
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
		return false
	}
	name := typeNode.AsTypeReferenceNode().TypeName
	if !ast.IsIdentifier(name) {
		name = name.AsQualifiedName().Right
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	return symbol != nil && slices.ContainsFunc(symbol.Declarations, isImportDeclaration)
}

// Whether the value is read from an import, directly or through const locals (const response = await client.get()).
func derivesFromImport(expression *ast.Node, typeChecker *checker.Checker, aliasDepth int) bool {
	current := expression
	if ast.IsExpression(expression) {
		current = ast.SkipOuterExpressions(expression, ast.OEKAll)
	}
	if ast.IsIdentifier(current) {
		symbol := typeChecker.GetSymbolAtLocation(current)
		if symbol == nil {
			return false
		}
		if slices.ContainsFunc(symbol.Declarations, isImportDeclaration) || isDeclaredWithImportedType(symbol.ValueDeclaration, typeChecker) {
			return true
		}
		initializer := coreresource.ConstInitializerOf(symbol.ValueDeclaration)
		return aliasDepth < coreresource.MAX_ALIAS_DEPTH && initializer != nil &&
			derivesFromImport(tsx.Unreparse(initializer), typeChecker, aliasDepth+1)
	}
	if ast.IsPropertyAccessExpression(current) {
		symbol := typeChecker.GetSymbolAtLocation(current.Name())
		if symbol != nil && isDeclaredWithImportedType(symbol.ValueDeclaration, typeChecker) {
			return true
		}
	}
	if ast.IsAwaitExpression(current) || ast.IsCallExpression(current) || coreresource.IsAccess(current) {
		return derivesFromImport(tsx.Unreparse(current.Expression()), typeChecker, aliasDepth)
	}
	return false
}

// A receiver typed any that comes from an import is most likely a module that did not resolve, so what it holds is
// unknown rather than known to be untyped outside input.
func hasUnknownReceiver(node *ast.Node, typeChecker *checker.Checker) bool {
	receiver := tsx.Unreparse(node.Expression())
	return typeChecker.GetTypeAtLocation(receiver).Flags()&checker.TypeFlagsAny != 0 && derivesFromImport(receiver, typeChecker, 0)
}

func rootSource(node *ast.Node, context *rule.Context) *boundaryValue {
	if ast.IsCallExpression(node) && isJsonParse(node) {
		return &boundaryValue{source: parsedJSON}
	}
	if ast.IsAwaitExpression(node) && isAwaitedJson(node) {
		return &boundaryValue{source: parsedJSON, declaredType: declaresBodyType(node)}
	}
	if !ast.IsPropertyAccessExpression(node) {
		return nil
	}
	var source *boundaryValue
	switch {
	case isRequestInput(node) || isKoaContextInput(node):
		source = &boundaryValue{source: requestInput}
	case isAxiosData(node, context):
		source = &boundaryValue{source: responseData}
	}
	// Asked last: it resolves the whole receiver chain, which for every access of a long chain takes minutes.
	if source == nil || hasUnknownReceiver(node, context.Checker) {
		return nil
	}
	return source
}

func hasRequestDecorator(declaration *ast.Node) bool {
	if !ast.IsParameterDeclaration(declaration) {
		return false
	}
	for _, decorator := range declaration.Decorators() {
		expression := tsx.Unreparse(decorator.Expression())
		if ast.IsCallExpression(expression) {
			expression = tsx.Unreparse(expression.Expression())
		}
		if ast.IsIdentifier(expression) {
			switch expression.Text() {
			case "Body", "Query", "Param":
				return true
			}
		}
	}
	return false
}

type boundaryValue struct {
	depth  int
	source boundarySource
	// The author named the expected shape (json<Shape>()), which the compiler trusts but nothing checks at runtime.
	declaredType bool
}

// How many reads below an untyped outside value expression sits, following const aliases such as
// const body = req.body. Optional chaining anywhere on the way means the author already guards.
func boundaryOf(expression *ast.Node, context *rule.Context, aliasDepth int) *boundaryValue {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if original := clonedValue(current); original != nil {
		return boundaryOf(original, context, aliasDepth)
	}
	if root := rootSource(current, context); root != nil {
		return root
	}
	if ast.IsIdentifier(current) {
		return aliasBoundary(current, context, aliasDepth)
	}
	if !coreresource.IsAccess(current) || current.QuestionDotToken() != nil {
		return nil
	}
	inner := boundaryOf(tsx.Unreparse(current.Expression()), context, aliasDepth)
	if inner != nil {
		inner.depth++
	}
	return inner
}

func aliasBoundary(identifier *ast.Node, context *rule.Context, aliasDepth int) *boundaryValue {
	if aliasDepth >= coreresource.MAX_ALIAS_DEPTH {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration != nil && hasRequestDecorator(declaration) {
		return &boundaryValue{source: requestInput}
	}
	initializer := coreresource.ConstInitializerOf(declaration)
	if initializer == nil {
		return nil
	}
	return boundaryOf(tsx.Unreparse(initializer), context, aliasDepth+1)
}

func isNullish(valueType *checker.Type) bool {
	return valueType.Flags()&(checker.TypeFlagsUndefined|checker.TypeFlagsNull) != 0
}

// Without strictNullChecks the compiler drops undefined from lookup results, so a result type with
// no undefined in it is one the compiler cannot warn about.
func isUnwarnedResult(valueType *checker.Type) bool {
	if valueType.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsNever) != 0 || isNullish(valueType) {
		return false
	}
	return !(valueType.IsUnion() && slices.ContainsFunc(valueType.Types(), isNullish))
}

// DOM lookups are left out: a missing element is a page-structure matter, not outside input.
func lookupMember(call *ast.Node) (coresyntaxast.MemberAccessResult, bool) {
	member, known := coresyntaxast.MemberAccess(coresyntaxast.WithoutParentheses(tsx.Unreparse(call.Expression())))
	return member, known && (member.Name == "find" || member.Name == "findLast" || member.Name == "get")
}

func isNullableLookup(call *ast.Node, typeChecker *checker.Checker) bool {
	member, lookup := lookupMember(call)
	if !lookup {
		return false
	}
	if !isUnwarnedResult(typeChecker.GetTypeAtLocation(call)) {
		return false
	}
	receiverType := typeChecker.GetTypeAtLocation(member.Receiver)
	if member.Name == "get" {
		symbol := receiverType.Symbol()
		return symbol != nil && (symbol.Name == "Map" || symbol.Name == "ReadonlyMap" || symbol.Name == "WeakMap") &&
			len(tsx.Arguments(call)) == 1
	}
	return len(tsx.Arguments(call)) > 0 && typeChecker.IsArrayType(receiverType)
}

func lookupCall(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	call := coresyntaxast.WithoutParentheses(tsx.Unreparse(expression))
	if ast.IsCallExpression(call) && isNullableLookup(call, typeChecker) {
		return call
	}
	return nil
}

// arr.find(...).name, or const user = arr.find(...); user.name.
func lookupSubject(access *ast.Node, typeChecker *checker.Checker) *ast.Node {
	receiver := coresyntaxast.WithoutParentheses(tsx.Unreparse(access.Expression()))
	if ast.IsCallExpression(receiver) {
		return lookupCall(receiver, typeChecker)
	}
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	initializer := coreresource.ConstInitializer(receiver, typeChecker)
	if initializer != nil && lookupCall(initializer, typeChecker) != nil {
		return receiver
	}
	return nil
}

func isUntypedReceiver(access *ast.Node, typeChecker *checker.Checker) bool {
	return typeChecker.GetTypeAtLocation(tsx.Unreparse(access.Expression())).Flags()&checker.TypeFlagsAny != 0
}

type riskyRead struct {
	subject          *ast.Node
	root             *ast.Node
	message          string
	contextualReason string
	// An untyped two-level read of a remote server's JSON answer, which nothing inspects first.
	unchecked bool
}

const declaredBodyTypeReason = "The response is read with a declared type; confirm it is validated at runtime."
const boundaryAdvice = " Absent data throws a TypeError here; read it with optional chaining and handle the missing case, or validate the value first."

func isSyntacticRoot(node *ast.Node) bool {
	if ast.IsCallExpression(node) {
		return isJsonParse(node)
	}
	if ast.IsAwaitExpression(node) {
		return isAwaitedJson(node)
	}
	if ast.IsPropertyAccessExpression(node) {
		switch node.Name().Text() {
		case "body", "query", "params", "data":
			return true
		}
	}
	return false
}

// Syntax-only superset of boundaryOf reaching depth 2: the chain below the expression ends at an untyped root,
// or at an identifier no more than maxReads reads away that may be a const alias (only the checker can tell).
func mayReadUntypedInput(expression *ast.Node, maxReads int, mayBeAlias func(string) bool) bool {
	current := expression
	for reads := 0; ; reads++ {
		current = ast.SkipOuterExpressions(current, ast.OEKAll)
		for original := clonedValue(current); original != nil; original = clonedValue(current) {
			current = ast.SkipOuterExpressions(original, ast.OEKAll)
		}
		if isSyntacticRoot(current) {
			return true
		}
		if ast.IsIdentifier(current) {
			return reads <= maxReads && mayBeAlias(current.Text())
		}
		if !coreresource.IsAccess(current) || current.QuestionDotToken() != nil {
			return false
		}
		current = tsx.Unreparse(current.Expression())
	}
}

func isLookupCallSyntax(expression *ast.Node) bool {
	call := coresyntaxast.WithoutParentheses(tsx.Unreparse(expression))
	if !ast.IsCallExpression(call) {
		return false
	}
	_, lookup := lookupMember(call)
	return lookup
}

var aliasNamesByFile = rule.NewKey[map[string]bool]("R-rel-core-boundary.aliasNamesByFile")

// Names in the file that may hold an untyped outside value or a lookup result: request-decorated parameters
// and const names initialised from a root, a lookup call or another such name (repeated until no more join).
// Only the checker can say which are real, but a read rooted at any other name never needs it.
func aliasCandidateNames(context *rule.Context) map[string]bool {
	return aliasNamesByFile.InFile(context, func() map[string]bool {
		names := make(map[string]bool)
		var queue []string
		dependents := make(map[string][]string)
		seed := func(name string) {
			if names[name] {
				return
			}
			names[name] = true
			queue = append(queue, name)
		}
		relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
			if ast.IsParameterDeclaration(node) && ast.IsIdentifier(node.Name()) && hasRequestDecorator(node) {
				seed(node.Name().Text())
			}
			initializer := coreresource.ConstInitializerOf(node)
			if initializer == nil || !ast.IsVariableDeclaration(node) || !ast.IsIdentifier(node.Name()) {
				return false
			}
			name := node.Name().Text()
			var rootIdentifier *string
			capturesRoot := mayReadUntypedInput(tsx.Unreparse(initializer), math.MaxInt, func(root string) bool {
				rootIdentifier = &root
				return false
			})
			if isLookupCallSyntax(initializer) || capturesRoot {
				seed(name)
				return false
			}
			if rootIdentifier != nil {
				dependents[*rootIdentifier] = append(dependents[*rootIdentifier], name)
			}
			return false
		}, nil)
		for index := 0; index < len(queue); index++ {
			for _, dependent := range dependents[queue[index]] {
				seed(dependent)
			}
		}
		return names
	})
}

// Syntax-only superset of lookupSubject: a call to a lookup method, or an identifier that may alias one.
func mayReadLookupResult(access *ast.Node, context *rule.Context) bool {
	receiver := coresyntaxast.WithoutParentheses(tsx.Unreparse(access.Expression()))
	if ast.IsIdentifier(receiver) {
		return aliasCandidateNames(context)[receiver.Text()]
	}
	return isLookupCallSyntax(receiver)
}

// Checker calls are the expensive part and most reads are neither, so rule them out by syntax first.
func mayBeRisky(access *ast.Node, context *rule.Context) bool {
	mayBeAlias := func(name string) bool { return aliasCandidateNames(context)[name] }
	return mayReadUntypedInput(access, firstRiskyDepth, mayBeAlias) || mayReadLookupResult(access, context)
}

// remoteAddress reports a fixed http(s) address, written directly, through a const, or as the fallback of a setting.
func remoteAddress(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if expression == nil || depth > coreresource.MAX_ALIAS_DEPTH {
		return false
	}
	value := sharedmisc.UnwrapExpression(expression)
	switch {
	case ast.IsStringLiteralLike(value):
		return isRemoteText(value.Text())
	case ast.IsTemplateExpression(value):
		template := value.AsTemplateExpression()
		if head := template.Head.Text(); head != "" {
			return fixedTemplateHost(head) && isRemoteText(head)
		}
		first := template.TemplateSpans.Nodes[0].AsTemplateSpan()
		base := tsx.Unreparse(first.Expression)
		// An adjacent suffix can still change the host unless the base literal
		// already starts the path, query or fragment.
		tail := first.Literal.Text()
		if (tail != "" || len(template.TemplateSpans.Nodes) > 1) && strings.IndexAny(tail, "/?#") != 0 {
			literal := valueOf(base, typeChecker)
			return ast.IsStringLiteralLike(literal) && fixedTemplateHost(literal.Text()) && isRemoteText(literal.Text())
		}
		return remoteAddress(base, typeChecker, depth+1)
	case ast.IsIdentifier(value):
		initializer := coreresource.ConstInitializer(value, typeChecker)
		return initializer != nil && remoteAddress(tsx.Unreparse(initializer), typeChecker, depth+1)
	case ast.IsBinaryExpression(value):
		binary := value.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		return (operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken) &&
			remoteAddress(binary.Right, typeChecker, depth+1)
	}
	return false
}

// A browser may interpret shortened, octal, hex or single-number hosts as
// loopback addresses. Only accept numeric hosts in canonical IPv4 notation.
var numericHost = jsre.MustCompile(`^(?:0x[0-9a-f]+|[0-9]+)(?:\.(?:0x[0-9a-f]+|[0-9]+))*$`, "")

func isRemoteText(text string) bool {
	if !strings.HasPrefix(text, "https://") && !strings.HasPrefix(text, "http://") {
		return false
	}
	address, err := url.Parse(text)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(address.Hostname()), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.Contains(host, ":") {
		return false
	}
	if numericHost.Test(host) {
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Is4() && !ip.IsLoopback() && !ip.IsUnspecified()
	}
	return true
}

// An interpolation can change the host until the path, query or fragment begins.
func fixedTemplateHost(head string) bool {
	_, rest, ok := strings.Cut(head, "://")
	return ok && strings.ContainsAny(rest, "/?#")
}

// A local URL builder must supply at least two literal host labels.
var literalHostPrefix = jsre.MustCompile(`^https?://[a-z0-9-]+\.[a-z0-9-]+(?:[./:]|$)`, "i")

func localRemoteAddress(call *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || ast.IsOptionalChain(call) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(call.Expression())
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	helper := symbol.Declarations[0]
	if !ast.IsFunctionDeclaration(helper) || helper.Body() == nil || helper.BodyData().AsteriskToken != nil ||
		coresyntaxast.IsAsyncFunction(helper) || ast.GetSourceFileOfNode(helper) != ast.GetSourceFileOfNode(call) {
		return false
	}
	statements := tsx.Statements(helper.Body())
	if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
		return false
	}
	value := sharedmisc.UnwrapExpression(statements[0].Expression())
	var prefix string
	switch {
	case ast.IsTemplateExpression(value):
		prefix = value.AsTemplateExpression().Head.Text()
		if !fixedTemplateHost(prefix) {
			return false
		}
	case ast.IsStringLiteralLike(value):
		prefix = value.Text()
	}
	return isRemoteText(prefix) && literalHostPrefix.Test(prefix) && !taintpath.IsReassigned(helper.Parent, symbol, typeChecker, false, nil)
}

// valueOf follows an identifier to what its const holds, without the parentheses and type assertions around it.
func valueOf(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for depth := 0; depth < coreresource.MAX_ALIAS_DEPTH && ast.IsIdentifier(value); depth++ {
		initializer := coreresource.ConstInitializer(value, typeChecker)
		if initializer == nil {
			break
		}
		value = ast.SkipOuterExpressions(tsx.Unreparse(initializer), ast.OEKAll)
	}
	return value
}

// readsRemoteAnswer reports `body.user.email` where body is `await response.json()` of a fetch to another server, and
// no earlier condition or call receives body.
func readsRemoteAnswer(access *ast.Node, typeChecker *checker.Checker) bool {
	body := access
	for coreresource.IsAccess(body) {
		body = ast.SkipOuterExpressions(body.Expression(), ast.OEKAll)
	}
	if !ast.IsIdentifier(body) {
		return false
	}
	answer := valueOf(body, typeChecker)
	if !ast.IsAwaitExpression(answer) || !isAwaitedJson(answer) {
		return false
	}
	response := valueOf(tsx.Unreparse(ast.SkipOuterExpressions(answer.Expression(), ast.OEKAll).Expression()).Expression(), typeChecker)
	if !ast.IsAwaitExpression(response) {
		return false
	}
	request := ast.SkipOuterExpressions(response.Expression(), ast.OEKAll)
	if !ast.IsCallExpression(request) || len(tsx.Arguments(request)) == 0 {
		return false
	}
	callee := ast.SkipOuterExpressions(request.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(callee) || callee.Text() != "fetch" {
		return false
	}
	address := tsx.Unreparse(tsx.Arguments(request)[0])
	remote := remoteAddress(address, typeChecker, 0) ||
		(localRemoteAddress(address, typeChecker) && coresyntaxast.IsUnshadowedGlobal(callee, "fetch", typeChecker))
	return remote && !inspectedBefore(body, access, typeChecker)
}

func inspectedBefore(body, access *ast.Node, typeChecker *checker.Checker) bool {
	scope := tsx.FindAncestor(access, ast.IsFunctionLike)
	if scope == nil {
		scope = ast.GetSourceFileOfNode(access).AsNode()
	}
	symbol := typeChecker.GetSymbolAtLocation(body)
	found := false
	relmisc.WalkNodes(scope, func(node *ast.Node) bool {
		isBody := func(read *ast.Node) bool {
			return ast.IsIdentifier(read) && read.Text() == body.Text() && typeChecker.GetSymbolAtLocation(read) == symbol
		}
		switch {
		case ast.IsCallExpression(node) && node.End() <= access.Pos():
			// A validator or error check that takes the whole answer.
			found = found || slices.ContainsFunc(tsx.Arguments(node), func(argument *ast.Node) bool {
				return isBody(ast.SkipOuterExpressions(tsx.Unreparse(argument), ast.OEKAll))
			})
		case ast.IsIfStatement(node) && node.Pos() < access.Pos():
			relmisc.WalkNodes(node.AsIfStatement().Expression, func(read *ast.Node) bool {
				found = found || isBody(read)
				return false
			}, nil)
		}
		return false
	}, nil)
	return found
}

func riskyAccess(access *ast.Node, context *rule.Context) *riskyRead {
	if access.QuestionDotToken() != nil || !mayBeRisky(access, context) {
		return nil
	}
	origin := boundaryOf(access, context, 0)
	if origin != nil && origin.depth == firstRiskyDepth {
		receiver := tsx.Unreparse(access.Expression())
		if origin.declaredType {
			return &riskyRead{
				subject:          receiver,
				root:             chainRoot(access),
				message:          "`" + displayText(access) + "` reads two levels into " + string(origin.source) + " that is only declared to have a shape, so a response that differs from it throws a TypeError when `" + displayText(receiver) + "` is missing." + boundaryAdvice,
				contextualReason: declaredBodyTypeReason,
			}
		}
		if isUntypedReceiver(access, context.Checker) {
			root := chainRoot(access)
			return &riskyRead{
				subject:   receiver,
				root:      root,
				unchecked: origin.source == parsedJSON && readsRemoteAnswer(access, context.Checker),
				message:   "`" + displayText(access) + "` reads two levels into " + string(origin.source) + " that has no declared type, so the compiler cannot warn when `" + displayText(receiver) + "` is missing." + boundaryAdvice,
			}
		}
	}
	subject := lookupSubject(access, context.Checker)
	if subject == nil {
		return nil
	}
	return &riskyRead{
		subject: subject,
		message: "`" + displayText(subject) + "` can be missing (find, findLast and Map#get return undefined when there is no match), and this file is not checked with strictNullChecks, so the compiler does not warn." + boundaryAdvice,
	}
}

var (
	displayWhitespace = jsre.MustCompile(`\s+`, "g")
	spaceBeforeAccess = jsre.MustCompile(` (?=\??\.)`, "g")
)

// Source text for a one-line message: whitespace runs joined (and dropped before a .), long text cut short.
func displayText(node *ast.Node) string {
	text := tsx.Text(ast.GetSourceFileOfNode(node), node)
	text = displayWhitespace.Replace(text, func(*jsre.Match) string { return " " })
	text = spaceBeforeAccess.Replace(text, func(*jsre.Match) string { return "" })
	if jskit.Length(text) > maxDisplayLength {
		return jskit.Slice(text, 0, maxDisplayLength) + "…"
	}
	return text
}

// The untyped value a read chain starts from: req.body in req.body.user.email, or an alias such as body.
func chainRoot(access *ast.Node) *ast.Node {
	var innermostRoot *ast.Node
	current := access
	for coreresource.IsAccess(current) {
		if isSyntacticRoot(current) {
			innermostRoot = current
		}
		current = ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
	}
	if innermostRoot != nil {
		return innermostRoot
	}
	return current
}

func reportPosition(access *ast.Node) int {
	if ast.IsPropertyAccessExpression(access) {
		return tsx.Start(ast.GetSourceFileOfNode(access), access.Name())
	}
	return tsx.Start(ast.GetSourceFileOfNode(access), tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression))
}

const toolingReasonText = "This read runs in a script, tooling or fixture file rather than a request path, where the input shape is usually fixed and a throw only fails the run."

func toolingReason(context *rule.Context) string {
	execution := sharedmisc.ClassifyExecutionContextOf(context, context.File, nil)
	isToolingPath := execution.Runtime == sharedmisc.RuntimeCLITooling && slices.Contains(execution.Reasons, "cli/tooling path")
	if isToolingPath || execution.Runtime == sharedmisc.RuntimeTestFixture {
		return toolingReasonText
	}
	return ""
}

func CheckBoundaryAccess(context *rule.Context, file string) []*rule.Finding {
	if coreresource.IsIgnoredSource(context.FS(), context.File, file) || configFile.Test(file) {
		return nil
	}
	// The proof requires both identifiers, even when comments separate them from the call parentheses.
	if context.Scan.ProofOnly("unguarded-boundary-access") && (context.File.Identifiers["fetch"] == "" || context.File.Identifiers["json"] == "") {
		return nil
	}
	var findings []*rule.Finding
	var verifiedManifest func(*ast.Node) bool
	if strings.Contains(context.Text, "package.json") {
		verifiedManifest = guards.CreateVerifiedManifestAccess(context.FS(), context.File, context.Checker)
	}
	// One finding per missing value is enough: the same value read again two lines later is the same mistake.
	type readKey struct {
		start, end int
		subject    string
	}
	reported := make(map[readKey]bool)
	validation := guards.CreateValidatedRootLookup(context.Checker, guards.ExitsEarly)
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		validation.RecordWrite(node)
		if !coreresource.IsAccess(node) {
			return false
		}
		risky := riskyAccess(node, context)
		if risky == nil || guards.IsGuarded(node, risky.subject, context.File, context.Checker, 0) ||
			(verifiedManifest != nil && verifiedManifest(node)) {
			return false
		}
		scope := tsx.FindAncestor(node, ast.IsFunctionLike)
		if scope == nil {
			scope = context.File.AsNode()
		}
		key := readKey{scope.Pos(), scope.End(), guards.Normalized(context.NodeText(risky.subject))}
		if reported[key] {
			return false
		}
		if risky.root != nil && validation.IsValidatedInScope(risky.root, node, scope) {
			return false
		}
		if risky.root != nil && ast.IsFunctionLike(scope) && requiredRouteArray(scope, risky.subject, context.Checker) {
			parameters := tsx.Parameters(scope)
			if len(parameters) > 0 && validation.UnchangedSince(parameters[0].Name(), node, scope) {
				return false
			}
		}
		reported[key] = true
		line, character := tsx.ECMALineAndCharacter(context.File, reportPosition(node))
		reason := risky.contextualReason
		if reason == "" {
			if coreresource2.IsBehindValidatorMiddleware(node) {
				reason = coreresource2.ROUTE_VALIDATOR_REASON
			} else {
				reason = toolingReason(context)
			}
		}
		finding := rule.NewFinding(file, line+1, character+1, "unguarded-boundary-access", risky.message).
			SetIf(reason != "", "contextualReason", reason)
		if risky.unchecked && reason == "" {
			finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.UncheckedAnswer)
		}
		findings = append(findings, finding)
		return false
	}, nil)
	return findings
}

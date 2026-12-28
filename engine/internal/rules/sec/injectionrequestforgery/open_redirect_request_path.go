// A redirect target that starts with the request's own path stays on this site when something fixed comes
// before it or the matched route begins with a literal segment. These checks recognise that shape.
package injectionrequestforgery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// RequestPathLabel matches trace labels that name the request path.
var RequestPathLabel = jsre.MustCompile(`\.(?:path|pathname|originalUrl)$`, "")

// UsesRequestPathBinding reports whether both parts of a split URL have the same source and the trace carries the path.
// Both parts of a split URL have the same source. Only the first binding carries the path.
// Go-only: the TypeScript's `step` reads process.cwd(), so the scan's current directory is the leading argument
// (`context.Scan.CurrentDirectory`).
func UsesRequestPathBinding(currentDirectory string, trace *model.Trace) bool {
	source := trace.SourceNode
	if source == nil || !ast.IsPropertyAccessExpression(source) || source.Name().Text() != "url" || !ast.IsIdentifier(tsx.Unreparse(source.Expression())) {
		return false
	}
	member := tsx.Parent(source)
	if !ast.IsPropertyAccessExpression(member) || member.Name().Text() != "split" {
		return false
	}
	split := tsx.Parent(member)
	if !ast.IsCallExpression(split) || tsx.Unreparse(split.Expression()) != member {
		return false
	}
	separator := astkit.RawArgument(split, 0)
	if separator == nil || !ast.IsStringLiteralLike(separator) || separator.Text() != "?" {
		return false
	}
	declaration := tsx.Parent(split)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsArrayBindingPattern(declaration.Name()) {
		return false
	}
	elements := declaration.Name().Elements()
	if len(elements) == 0 {
		return false
	}
	first := elements[0]
	// An array hole is a nameless binding element here; the TypeScript's OmittedExpression is no BindingElement.
	if !ast.IsBindingElement(first) || first.Name() == nil || !ast.IsIdentifier(first.Name()) ||
		first.AsBindingElement().DotDotDotToken != nil || first.AsBindingElement().Initializer != nil {
		return false
	}
	origin := taintpath.Step(currentDirectory, source)
	binding := taintpath.Step(currentDirectory, first)
	index := -1
	for position, step := range trace.Steps {
		if step.Line == origin.Line && step.File == origin.File && step.Text == origin.Text {
			index = position
			break
		}
	}
	if index < 0 || index+1 >= len(trace.Steps) {
		return false
	}
	next := trace.Steps[index+1]
	return next.Line == binding.Line && next.File == binding.File && next.Text == binding.Text
}

var requestPathFields = stringSet([]string{"url", "originalUrl", "path"})
var requestUrlFields = stringSet([]string{"url", "nextUrl"})

// Request types whose `.url` is the incoming request's own URL, by the module that exports them.
var incomingRequestTypes = map[string]map[string]bool{
	"express":     {"Request": true},
	"next/server": {"NextRequest": true},
	"fastify":     {"FastifyRequest": true},
	"undici":      {"Request": true},
}

var typeLibraryFile = jsre.MustCompile(`(?:^|[/\\])(?:lib\.[\w.]+\.d\.ts|node_modules[/\\](?:typescript|@types[/\\]node|undici-types)[/\\].*)$`, "")

// The value a target begins with: the left end of a `+` chain, or the first value of a template
// with an empty head. That value alone decides the host.
func leadingOperand(target *ast.Node) *ast.Node {
	value := strip(target)
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		return leadingOperand(value.AsBinaryExpression().Left)
	}
	if ast.IsTemplateExpression(value) && value.AsTemplateExpression().Head.Text() == "" {
		return leadingOperand(value.AsTemplateExpression().TemplateSpans.Nodes[0].AsTemplateSpan().Expression)
	}
	return value
}

// `lead` is the request path itself: the source expression, a const holding it, or the first
// binding of `const [path] = req.url.split('?')`. A substring such as `split('next=')[1]` is not.
func isUnchangedRequestPath(lead *ast.Node, source *ast.Node, typeChecker *checker.Checker) bool {
	if lead == source {
		return true
	}
	if !ast.IsIdentifier(lead) {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(lead); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		return coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) && strip(declaration.Initializer()) == source
	}
	if declaration == nil || !ast.IsBindingElement(declaration) || !ast.IsArrayBindingPattern(tsx.Parent(declaration)) {
		return false
	}
	split := tsx.Parent(tsx.Parent(source))
	pattern := tsx.Parent(declaration)
	binding := tsx.Parent(pattern)
	return pattern.Elements()[0] == declaration &&
		ast.IsVariableDeclaration(binding) &&
		strip(binding.Initializer()) == split &&
		isPathSplit(split)
}

// `url.split('?')` or `url.split('#')`: the first part is the whole path. Splitting on `/` leaves an
// empty first part, so whatever follows it chooses the destination.
func isPathSplit(call *ast.Node) bool {
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return false
	}
	separator := strip(astkit.RawArgument(call, 0))
	return tsx.Unreparse(call.Expression()).Name().Text() == "split" &&
		separator != nil &&
		ast.IsStringLiteralLike(separator) &&
		(separator.Text() == "?" || separator.Text() == "#")
}

// IsOwnRoutePath reports whether the target is the request path of the handler's own route.
// The request's own path, read unchanged from the handler's request parameter, begins with the first
// segment of the route that matched it, so a fixed literal segment keeps the redirect on this site.
func IsOwnRoutePath(site *ast.Node, target *ast.Node, trace *model.Trace, context *model.SecurityRuleContext) bool {
	if !UsesRequestPathBinding(context.Scan.CurrentDirectory, trace) && !RequestPathLabel.Test(trace.Label) {
		return false
	}
	source := trace.SourceNode
	if !ast.IsPropertyAccessExpression(source) || !requestPathFields[source.Name().Text()] {
		return false
	}
	if !isUnchangedRequestPath(leadingOperand(target), source, context.Checker) {
		return false
	}
	return routeStartsWithFixedSegment(site, strip(source.Expression()), context.Checker)
}

// A parameter that holds the incoming request: typed as a `Request`/`NextRequest`, or the request
// parameter of a route handler. Any other parameter's `.url` can be caller data.
func isRequestParameter(parameter *ast.Node, typeChecker *checker.Checker) bool {
	return isIncomingRequestType(tsx.DeclaredType(parameter), typeChecker) || isHandlerRequestParameter(parameter, typeChecker)
}

// `Request` from express or undici, `NextRequest`, `FastifyRequest`, `express.Request`, or the
// global Fetch `Request` declared by the TypeScript or Node type libraries. A project's own type of
// the same name is not.
func isIncomingRequestType(typeNode *ast.Node, typeChecker *checker.Checker) bool {
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
		return false
	}
	name := typeNode.AsTypeReferenceNode().TypeName
	local := name
	exported := ""
	if !ast.IsIdentifier(name) {
		local = name.AsQualifiedName().Left
		exported = name.AsQualifiedName().Right.Text()
	}
	var binding *model.ModuleBinding
	if ast.IsIdentifier(local) {
		binding = securitybindings.ImportedFrom(local, typeChecker)
	}
	if binding != nil {
		typeName := exported
		hasTypeName := exported != ""
		if !hasTypeName && binding.Exported != nil {
			typeName = *binding.Exported
			hasTypeName = true
		}
		exportedIsNamespace := binding.Exported != nil && (*binding.Exported == "*" || *binding.Exported == "default")
		return (exported == "" || exportedIsNamespace) && hasTypeName && incomingRequestTypes[binding.Module][typeName]
	}
	if !ast.IsIdentifier(name) || name.Text() != "Request" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !isTypeLibraryFile(ast.GetSourceFileOfNode(declaration)) {
			return false
		}
	}
	return true
}

func isTypeLibraryFile(file *ast.SourceFile) bool {
	return file.IsDeclarationFile && typeLibraryFile.Test(file.FileName())
}

// IsPathOnRequestOrigin reports whether the target is a path resolved against the request's own origin.
// `new URL('/login?next=...', req.url)`: a path resolved against the handler's own request URL keeps
// the request's origin, so the visitor's browser (not the caller) chose that host. A whole request
// value as the first argument can still be an absolute URL, so only a path prefix qualifies.
func IsPathOnRequestOrigin(target *ast.Node, context *model.SecurityRuleContext) bool {
	value := strip(target)
	if !ast.IsNewExpression(value) || len(tsx.Arguments(value)) != 2 {
		return false
	}
	if !taintpath.IsUrlConstructor(strip(value.Expression()), context.Checker, "URL") {
		return false
	}
	input := astkit.RawArgument(value, 0)
	origin := strip(astkit.RawArgument(value, 1))
	if !ast.IsPropertyAccessExpression(origin) || !requestUrlFields[origin.Name().Text()] {
		return false
	}
	receiver := strip(origin.Expression())
	var declaration *ast.Node
	if ast.IsIdentifier(receiver) {
		if symbol := context.Checker.GetSymbolAtLocation(receiver); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
	}
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || !isRequestParameter(declaration, context.Checker) {
		return false
	}
	control := context.Taint.UrlControl(input)
	return startsAsLocalPath(input) && (control == nil || (control.Part == "path" && !control.RawPathname))
}

// A literal or template that begins with `/` and not `//` or `/\`, which a browser reads as a host.
// A lone `/` is the site root, or a separator before a value the caller checks separately.
func startsAsLocalPath(input *ast.Node) bool {
	value := strip(input)
	var text string
	if ast.IsStringLiteralLike(value) {
		text = value.Text()
	} else if ast.IsTemplateExpression(value) {
		text = value.AsTemplateExpression().Head.Text()
	} else {
		return false
	}
	return text == "/" || taintpath.BeginsLocalPath(text)
}

// RequestPathStartsOnSite reports whether the redirect target starts on the site.
// The request path names this site only when something fixed comes before it, or when the matched
// route begins with a literal segment. Otherwise `GET //evil.example/x` makes the path itself a
// protocol-relative URL, so `res.redirect(req.path + '/')` leaves the site.
func RequestPathStartsOnSite(node *ast.Node, target *ast.Node, trace *model.Trace, context *model.SecurityRuleContext) bool {
	lead := leadingOperand(target)
	// `https://www.${host}${path}` or `'/base' + path`: literal text is the first thing in the target.
	if ast.IsStringLiteralLike(lead) || ast.IsTemplateExpression(lead) {
		return true
	}
	if context.Taint.Trace(lead, model.SinkKindRedirect, nil) == nil {
		return true
	}
	if isOwnRemixRoutePath(node, lead, context.Checker) {
		return true
	}
	source := trace.SourceNode
	return ast.IsPropertyAccessExpression(source) &&
		routeStartsWithFixedSegment(node, strip(source.Expression()), context.Checker)
}

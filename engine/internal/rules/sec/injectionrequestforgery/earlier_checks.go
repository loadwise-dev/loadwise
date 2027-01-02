// Checks that run before a request handler: middleware in front of its route, a schema in the route's options, or code
// that covers every route.
package injectionrequestforgery

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var routeMethods = jskit.SetOf("get", "post", "put", "patch", "delete", "all", "use", "head", "options", "route")

// Options that check the request in Fastify and hapi routes.
var checkingOptions = jskit.SetOf("schema", "validate", "validation", "preHandler", "preValidation", "onRequest")
var nestedOptions = jskit.SetOf("options", "config")

var validationPackage = jsre.MustCompile(
	`['"](?:express-validator|express-joi-validation|express-openapi-validator|zod-express-middleware|celebrate|@hono/zod-validator)(?:/[^'"]*)?['"]`, "")

// `schema.parse(req.body)`, `validate({ query: req.query })` or `req.body = clean(req.body)` in a file with `next(`.
var checksWholeRequest = jsre.MustCompile(
	`(?<!JSON\.)\b\w*(?:[pP]arse|[vV]alidate|[sS]anitize|[cC]heck|[aA]ssert|[cC]lean|[eE]scape)\w*\(\s*(?:\{\s*(?:body|query|params)\s*:\s*)?(?:req|request|ctx\.request|ctx)(?:\.(?:body|query|params)\b(?!\s*[.?[])|\[)`+
		`|\b(?:req|request)\.(?:body|query|params)\s*(?:=(?!=)\s*(?!JSON\.)[\w.]+\(|\[[^\]\n]+\]\s*=(?!=))`, "")
var fastifyPackage = jsre.MustCompile(`['"]fastify['"]`, "")
var routeSchema = jsre.MustCompile(`\b(?:schema|querystring)\s*[:,}]`, "")

// A name that says the middleware checks the request.
var checkingMiddleware = jsre.MustCompile(`valid|sanit|schema|escape`, "i")

var requestCheckedByProgram = rule.NewKey[bool]("injectionrequestforgery.requestCheckedByProgram")

// ProjectText reports whether the text of a project file passes the test.
func ProjectText(program *rule.Program, accepts func(text string) bool) bool {
	return slices.ContainsFunc(program.TS.GetSourceFiles(), func(file *ast.SourceFile) bool {
		return queryloopsguard.IsProjectSource(file) && accepts(file.Text())
	})
}

// ProjectMentions reports whether the text of a project file matches the pattern.
func ProjectMentions(program *rule.Program, pattern *jsre.Regexp) bool {
	return ProjectText(program, pattern.Test)
}

// checksEveryRequest: which routes such code covers is not visible, so it withdraws the proof everywhere.
func checksEveryRequest(program *rule.Program) bool {
	return requestCheckedByProgram.InProgram(program, func() bool {
		return ProjectText(program, func(text string) bool {
			return validationPackage.Test(text) || (strings.Contains(text, "next(") && checksWholeRequest.Test(text))
		}) || (ProjectMentions(program, fastifyPackage) && ProjectMentions(program, routeSchema))
	})
}

func (uses *valueUses) isCheckedEarlier() bool {
	program := uses.context.Program
	if program == nil {
		return true
	}
	paths := slices.Clone(uses.paths)
	for _, read := range append(slices.Clone(uses.read), uses.container...) {
		if path, ok := requestPathOf(read, uses.context.Checker, 0); ok && len(path.inRequest()) > 1 {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return false
	}
	return checksEveryRequest(program) || slices.ContainsFunc(paths, func(path requestPath) bool {
		return isRouteChecked(path, uses.context)
	})
}

// routeField is the request part and the field a handler reads.
type routeField struct {
	part, name string
	context    *model.SecurityRuleContext
}

func isRouteChecked(path requestPath, context *model.SecurityRuleContext) bool {
	names := path.inRequest()
	if len(names) == 0 {
		return true
	}
	field := routeField{part: names[0], context: context}
	if len(names) > 1 {
		field.name = names[1]
	}
	// A handler may be returned by a function that the route calls, so every function around the read counts.
	for function := tsx.Parent(path.root); function != nil; function = tsx.Parent(function) {
		if !ast.IsFunctionLike(function) {
			continue
		}
		if field.isCheckedBefore(function) {
			return true
		}
		if name := handlerName(function); name != "" && field.isCheckedAtRoutesOf(name) {
			return true
		}
	}
	return false
}

// handlerName is the name a route registers the function by, or "".
func handlerName(function *ast.Node) string {
	if name := function.Name(); name != nil && ast.IsIdentifier(name) {
		return name.Text()
	}
	parent := tsx.Parent(function)
	switch {
	case ast.IsVariableDeclaration(parent), ast.IsPropertyAssignment(parent), ast.IsPropertyDeclaration(parent):
		if ast.IsIdentifier(parent.Name()) {
			return parent.Name().Text()
		}
	case ast.IsBinaryExpression(parent):
		return registeredName(parent.AsBinaryExpression().Left)
	case ast.IsCallExpression(parent):
		// `const list = asyncHandler(async (req, res) => ...)`
		if holder := tsx.Parent(parent); ast.IsVariableDeclaration(holder) && ast.IsIdentifier(holder.Name()) {
			return holder.Name().Text()
		}
	}
	return ""
}

// registeredName is the last name of `list`, `controller.list`, `login()` or `controller.list.bind(controller)`.
func registeredName(expression *ast.Node) string {
	node := securitybindings.StripExpression(expression)
	if node != nil && ast.IsCallExpression(node) {
		node = securitybindings.StripExpression(node.Expression())
		if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "bind" {
			node = securitybindings.StripExpression(node.Expression())
		}
	}
	switch {
	case node == nil:
		return ""
	case ast.IsIdentifier(node):
		return node.Text()
	case ast.IsPropertyAccessExpression(node):
		return node.Name().Text()
	}
	return ""
}

func (field routeField) isCheckedAtRoutesOf(name string) bool {
	registersHandler := func(argument *ast.Node) bool {
		if registeredName(argument) == name {
			return true
		}
		value := securitybindings.StripExpression(argument)
		// `asyncHandler(list)`
		return ast.IsCallExpression(value) && slices.ContainsFunc(tsx.Arguments(value), func(wrapped *ast.Node) bool {
			return registeredName(wrapped) == name
		})
	}
	return slices.ContainsFunc(routeCallsOf(field.context.Program), func(call *ast.Node) bool {
		arguments := tsx.Arguments(call)
		position := slices.IndexFunc(arguments, registersHandler)
		return position > 0 && slices.ContainsFunc(arguments[:position], field.isLimitedBy)
	})
}

var routeCallsByProgram = rule.NewKey[[]*ast.Node]("injectionrequestforgery.routeCallsByProgram")

// routeCallsOf lists the project's calls that can register a handler, such as `router.get('/', list)`.
func routeCallsOf(program *rule.Program) []*ast.Node {
	return routeCallsByProgram.InProgram(program, func() []*ast.Node {
		calls := []*ast.Node{}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && routeMethods[node.Expression().Name().Text()] {
				calls = append(calls, node)
			}
			tsx.ForEachChild(node, visit)
		}
		for _, file := range program.TS.GetSourceFiles() {
			if queryloopsguard.IsProjectSource(file) {
				visit(file.AsNode())
			}
		}
		return calls
	})
}

// isCheckedBefore: the function is written in the route registration, after the middleware or beside the options.
func (field routeField) isCheckedBefore(function *ast.Node) bool {
	node := function
	for parent := tsx.Parent(node); parent != nil; node, parent = parent, tsx.Parent(parent) {
		var earlier []*ast.Node
		switch parent.Kind {
		case ast.KindParenthesizedExpression, ast.KindPropertyAssignment:
			continue
		case ast.KindObjectLiteralExpression:
			earlier = []*ast.Node{parent}
		case ast.KindArrayLiteralExpression:
			earlier = parent.Elements()
		case ast.KindCallExpression:
			earlier = tsx.Arguments(parent)
		default:
			return false
		}
		if position := slices.Index(earlier, node); position >= 0 {
			earlier = earlier[:position]
		}
		if slices.ContainsFunc(earlier, field.isLimitedBy) {
			return true
		}
	}
	return false
}

// isLimitedBy judges what stands before the handler in its route: a path pattern, options, or middleware.
func (field routeField) isLimitedBy(argument *ast.Node) bool {
	node := securitybindings.StripExpression(argument)
	switch {
	case ast.IsStringLiteralLike(node):
		// `/:id(\\d+)`
		return field.part == "params" && strings.Contains(node.Text(), ":"+field.name+"(")
	case ast.IsArrayLiteralExpression(node):
		return slices.ContainsFunc(node.Elements(), field.isLimitedBy)
	case ast.IsObjectLiteralExpression(node):
		return slices.ContainsFunc(node.Properties(), func(property *ast.Node) bool {
			name, ok := astkit.PropertyKey(property)
			if !ok || !nestedOptions[name] {
				return ok && checkingOptions[name]
			}
			return ast.IsPropertyAssignment(property) && field.isLimitedBy(property.Initializer())
		})
	case ast.IsFunctionLike(node):
		return field.isMentionedIn(node)
	}
	return checkingMiddleware.Test(tsx.Text(ast.GetSourceFileOfNode(node), node)) || field.isMentionedIn(field.middlewareDeclaration(node))
}

// middlewareDeclaration is the project code that `onlyKnown` or `onlyKnown(options)` names, or nil.
func (field routeField) middlewareDeclaration(node *ast.Node) *ast.Node {
	if ast.IsCallExpression(node) {
		node = securitybindings.StripExpression(node.Expression())
	}
	if ast.IsPropertyAccessExpression(node) {
		node = node.Name()
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	symbol := field.context.Checker.GetSymbolAtLocation(node)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = field.context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return nil
	}
	if ast.IsVariableDeclaration(declaration) {
		return securitybindings.StripExpression(declaration.Initializer())
	}
	return declaration
}

// isMentionedIn: code that names the field may check it.
func (field routeField) isMentionedIn(declaration *ast.Node) bool {
	if declaration == nil || field.name == "" {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if (ast.IsIdentifier(node) || ast.IsStringLiteralLike(node)) && node.Text() == field.name {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(declaration)
}

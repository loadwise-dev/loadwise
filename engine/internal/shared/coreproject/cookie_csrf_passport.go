// Whether a passport route authenticates without the cookie a forged cross-site request would carry. CodeQL's
// MissingCsrfMiddleware treats `passport.authenticate(..., { session: false })` as immune; that holds only when
// the token comes from a header. passport-jwt often reads it from a cookie (`jwtFromRequest: (req) =>
// req.cookies.jwt`), and then the browser sends the credential with every cross-site POST.
package coreproject

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	passportJwtModule = "passport-jwt"
	httpBearerModule  = "passport-http-bearer"
)

// passport-http-bearer reads only the Authorization header, and registers as `bearer` by default.
var headerOnlyStrategies = []string{"bearer"}

// Strategies that never read an ambient cookie: they take credentials from the request body or an API-key header.
var cookieFreeStrategies = []string{"local", "basic", "headerapikey"}

// passport-jwt `ExtractJwt` extractors that read a request header.
var headerExtractors = []string{"fromAuthHeaderAsBearerToken", "fromAuthHeaderWithScheme"}

// jwtExtraction is 'none' when the project configures no passport-jwt extraction, 'header' when every
// `jwtFromRequest` reads only headers, 'other' when one may read a cookie or cannot be read.
type jwtExtraction string

const (
	jwtExtractionNone   jwtExtraction = "none"
	jwtExtractionHeader jwtExtraction = "header"
	jwtExtractionOther  jwtExtraction = "other"
)

var extractionByProgram = rule.NewKey[jwtExtraction](unitID + ".extractionByProgram")
var bearerByProgram = rule.NewKey[bool](unitID + ".bearerByProgram")

// propertyName is the name of a property access; ok is false for undefined.
func propertyName(node *ast.Node) (name string, ok bool) {
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text(), true
	}
	return "", false
}

// The receiver's leftmost identifier resolves to an import or require of `module`, as in `ExtractJwt` or
// `passportJwt.ExtractJwt`. A project-defined helper that shares an extractor's name does not qualify.
func isFromModule(expression *ast.Node, module string, typeChecker *checker.Checker) bool {
	root := sharedmisc.UnwrapExpression(expression)
	for ast.IsPropertyAccessExpression(root) {
		root = sharedmisc.UnwrapExpression(root.Expression())
	}
	binding := securitybindings.ImportedFrom(root, typeChecker)
	return binding != nil && binding.Module == module
}

// `fromHeader('authorization')` names a header the browser does not attach on its own; `fromHeader('cookie')`
// or a header name that is not a literal reads the ambient credential or cannot be proven.
func readsNonCookieHeader(call *ast.Node) bool {
	argument := astkit.RawArgument(call, 0)
	if argument == nil {
		return false
	}
	header := sharedmisc.UnwrapExpression(argument)
	return ast.IsStringLiteralLike(header) && jskit.ToLowerCase(header.Text()) != "cookie"
}

// `ExtractJwt.fromAuthHeaderAsBearerToken()` or `ExtractJwt.fromExtractors([...header extractors])`.
func readsOnlyHeaders(value *ast.Node, typeChecker *checker.Checker) bool {
	call := sharedmisc.UnwrapExpression(value)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !isFromModule(callee.Expression(), passportJwtModule, typeChecker) {
		return false
	}
	name := callee.Name().Text()
	if name == "fromHeader" {
		return readsNonCookieHeader(call)
	}
	if slices.Contains(headerExtractors, name) {
		return true
	}
	extractors := astkit.RawArgument(call, 0)
	if name != "fromExtractors" || extractors == nil {
		return false
	}
	list := sharedmisc.UnwrapExpression(extractors)
	return ast.IsArrayLiteralExpression(list) && !slices.ContainsFunc(list.Elements(), func(element *ast.Node) bool {
		return !readsOnlyHeaders(element, typeChecker)
	})
}

// bearerRegistration reports what one node registers: a strategy from passport-http-bearer, or a `bearer` strategy
// from somewhere else.
func bearerRegistration(node *ast.Node, typeChecker *checker.Checker) (fromHttpBearer bool, fromElsewhere bool) {
	if !ast.IsCallExpression(node) {
		return false, false
	}
	if name, ok := propertyName(sharedmisc.UnwrapExpression(node.Expression())); !ok || name != "use" {
		return false, false
	}
	callArguments := tsx.Arguments(node)
	var first *ast.Node
	if len(callArguments) > 0 {
		first = sharedmisc.UnwrapExpression(callArguments[0])
	}
	named := first != nil && ast.IsStringLiteralLike(first)
	strategyIndex := 0
	if named {
		strategyIndex = 1
	}
	var strategy *ast.Node
	if strategyIndex < len(callArguments) {
		strategy = sharedmisc.UnwrapExpression(callArguments[strategyIndex])
	}
	if strategy == nil || !ast.IsNewExpression(strategy) || (named && first.Text() != "bearer") {
		return false, false
	}
	if isFromModule(strategy.Expression(), httpBearerModule, typeChecker) {
		return true, false
	}
	return false, named && first.Text() == "bearer"
}

// Whether the project registers the `bearer` strategy from passport-http-bearer and from nothing else. A
// registration that is not visible leaves the name unproven.
func registersOnlyHttpBearer(context *model.SecurityRuleContext) bool {
	return bearerByProgram.InProgram(context.Program, func() bool {
		fromHttpBearer := false
		fromElsewhere := false
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			httpBearer, elsewhere := bearerRegistration(node, context.Checker)
			fromHttpBearer = fromHttpBearer || httpBearer
			fromElsewhere = fromElsewhere || elsewhere
			tsx.ForEachChild(node, visit)
		}
		for _, source := range requestnode.ProjectSources(context.Context) {
			if strings.Contains(source.Text(), ".use(") {
				visit(source.AsNode())
			}
		}
		return fromHttpBearer && !fromElsewhere
	})
}

func extractionValues(context *model.SecurityRuleContext) []*ast.Node {
	var values []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsPropertyAssignment(node) && ast.IsIdentifier(node.Name()) && node.Name().Text() == "jwtFromRequest" {
			values = append(values, tsx.Unreparse(node.Initializer()))
		}
		tsx.ForEachChild(node, visit)
	}
	for _, source := range requestnode.ProjectSources(context.Context) {
		if strings.Contains(source.Text(), "jwtFromRequest") {
			visit(source.AsNode())
		}
	}
	return values
}

func projectJwtExtraction(context *model.SecurityRuleContext) jwtExtraction {
	return extractionByProgram.InProgram(context.Program, func() jwtExtraction {
		values := extractionValues(context)
		if len(values) == 0 {
			return jwtExtractionNone
		}
		if !slices.ContainsFunc(values, func(value *ast.Node) bool { return !readsOnlyHeaders(value, context.Checker) }) {
			return jwtExtractionHeader
		}
		return jwtExtractionOther
	})
}

// StatelessPassport is statelessPassport: `passport.authenticate('bearer')`, or `passport.authenticate(strategy, {
// session: false })` when the project's passport-jwt extraction reads only headers. A `jwt` strategy whose extraction
// is not visible is not immune.
func StatelessPassport(argument *ast.Node, context *model.SecurityRuleContext) bool {
	call := sharedmisc.UnwrapExpression(argument)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	if call.Expression().Name().Text() != "authenticate" {
		return false
	}
	binding := securitybindings.ImportedFrom(sharedmisc.UnwrapExpression(call.Expression().Expression()), context.Checker)
	if binding == nil || binding.Module != "passport" {
		return false
	}
	var strategy, options *ast.Node
	callArguments := tsx.Arguments(call)
	if len(callArguments) > 0 {
		strategy = sharedmisc.UnwrapExpression(callArguments[0])
	}
	if len(callArguments) > 1 {
		options = sharedmisc.UnwrapExpression(callArguments[1])
	}
	strategyName := ""
	if strategy != nil && ast.IsStringLiteralLike(strategy) {
		strategyName = strategy.Text()
	}
	if strategyName != "" && slices.Contains(headerOnlyStrategies, strategyName) && registersOnlyHttpBearer(context) {
		return true
	}
	sessionless := false
	if options != nil && ast.IsObjectLiteralExpression(options) {
		property, _ := secexposure.EffectiveDataProperty(options, "session")
		sessionless = property != nil && secexposure.IsFalse(property.Value)
	}
	if !sessionless {
		return false
	}
	extraction := projectJwtExtraction(context)
	if strategyName == "" {
		return false
	}
	// Header-only extraction describes passport-jwt alone; a custom strategy may still read a cookie.
	if extraction == jwtExtractionHeader && strategyName == "jwt" {
		return true
	}
	return (extraction == jwtExtractionNone || extraction == jwtExtractionHeader) && slices.Contains(cookieFreeStrategies, strategyName)
}

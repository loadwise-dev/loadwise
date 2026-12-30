package evidencefrontendseo

// frontend-navigation-without-link: an onClick handler whose only work is navigating to an internal
// path. The element has no href, so crawlers never discover the target and users cannot open it in
// a new tab. Handlers that do anything besides navigating are actions and stay quiet.
import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const navigationWithoutLinkRuleID = "frontend-navigation-without-link"

// The fix sentence for the message, naming the link component of the router in use.
type linkAdvice func(target string) string

func reactLink(target string) string {
	return "Render a <Link href={" + target + "}> (next/link or react-router) or an <a href> styled as needed instead."
}

func solidLink(target string) string {
	return "Render an <A href={" + target + "}> from @solidjs/router (a plain <a href> on Router 2) styled as needed instead."
}

// preact-iso and preact-router both intercept clicks on plain anchors, so an <a href> stays a client-side navigation.
func preactLink(target string) string {
	return "Render an <a href={" + target + "}> styled as needed instead; the router handles its clicks without a page reload."
}

// A hook whose result navigates: called directly (navigate(path)) or through method (router.push(path)).
type routerHookSpec struct {
	hook    string
	modules []string
	method  string
	advice  linkAdvice
}

var jsxFile = jsre.MustCompile(`\.[jt]sx$`, "i")
var apiPath = jsre.MustCompile(`^\/api(?:[/?#]|$)`, "i")
var targetSuffix = jsre.MustCompile(`[?#]`, "")

const privateTargetReason = "The target is a signed-in or transactional page that crawlers never reach; a real link still lets users open it in a new tab."
const privateAppReason = "This package is a dashboard or admin app that crawlers never reach; a real link still lets users open the page in a new tab."

type navigationTargetInfo struct {
	source string // The target as written, for the message.
	path   string // The literal path, or the static start of a template.
	advice linkAdvice
}

// The static segments after an interpolation still name the area, and the placeholder never matches one.
func templatePath(template *ast.Node) string {
	var path strings.Builder
	expression := template.AsTemplateExpression()
	path.WriteString(expression.Head.Text())
	for _, span := range expression.TemplateSpans.Nodes {
		path.WriteByte(0)
		path.WriteString(span.AsTemplateSpan().Literal.Text())
	}
	return path.String()
}

// '/pricing' or `/products/${id}`: a same-site page a link could point at. /api/ targets are
// actions or downloads, not pages.
func internalPath(expression *ast.Node, advice linkAdvice) *navigationTargetInfo {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if value == nil {
		return nil
	}
	var text string
	if ast.IsStringLiteralLike(value) {
		text = value.Text()
	} else if ast.IsTemplateExpression(value) {
		text = value.AsTemplateExpression().Head.Text()
	}
	if !strings.HasPrefix(text, "/") || strings.HasPrefix(text, "//") || apiPath.Test(text) {
		return nil
	}
	if ast.IsTemplateExpression(value) {
		text = templatePath(value)
	}
	return &navigationTargetInfo{source: tsx.Text(ast.GetSourceFileOfNode(value), value), path: text, advice: advice}
}

// /account/settings or /dashboard?tab=1: a signed-in area crawlers never reach.
func isPrivateTarget(target *navigationTargetInfo) bool {
	path := targetSuffix.Split(target.path)[0]
	return frontendlifecycle.HasPrivateSegment(strings.FieldsFunc(path, func(character rune) bool { return character == '/' }))
}

func contextualReason(target *navigationTargetInfo, fileName string, context *rule.Context) string {
	if isPrivateTarget(target) {
		return privateTargetReason
	}
	if frontendlifecycle.InPrivatePackage(context.FS(), fileName) {
		return privateAppReason
	}
	// A public route named /examples is different from a standalone example package.
	directory := tspath.GetDirectoryPath(tspath.GetNormalizedAbsolutePath(fileName, context.Scan.CurrentDirectory))
	root, ok := frontendlifecycle.NearestPackageRoot(context.FS(), directory)
	if ok && root != "" && (tspath.GetBaseFileName(root) == "examples" || tspath.GetBaseFileName(tspath.GetDirectoryPath(root)) == "examples") {
		return "This navigation belongs to an example package. Check whether it is published as a crawlable site."
	}
	return ""
}

// useRouter() itself, or a const holding its result.
func routerHook(expression *ast.Node, typeChecker *checker.Checker) *routerHookSpec {
	call := expression
	if ast.IsIdentifier(expression) {
		call = sharedmisc.ConstInitializer(expression, typeChecker)
	}
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	for _, router := range []routerHookSpec{
		{"useRouter", []string{"next/navigation", "next/router"}, "push", reactLink},
		{"useNavigate", []string{"react-router", "react-router-dom"}, "", reactLink},
		{"useNavigate", []string{"@solidjs/router"}, "", solidLink},
		{"useLocation", []string{"preact-iso"}, "route", preactLink},
	} {
		if name, ok := collections.ImportedName(tsx.Unreparse(call.Expression()), typeChecker, router.modules); ok && name == router.hook {
			return &router
		}
	}
	return nil
}

// const { route } = useLocation(): the identifier is the hook's navigating method, destructured.
func destructuredHookMethod(identifier *ast.Node, typeChecker *checker.Checker) *routerHookSpec {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	element := symbol.Declarations[0]
	if !ast.IsBindingElement(element) || element.AsBindingElement().DotDotDotToken != nil {
		return nil
	}
	pattern := tsx.Parent(element)
	declaration := tsx.Parent(pattern)
	if !ast.IsObjectBindingPattern(pattern) || !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	if !coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) || declaration.Initializer() == nil {
		return nil
	}
	property := element.AsBindingElement().PropertyName
	if property == nil {
		property = element.Name()
	}
	router := routerHook(sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer())), typeChecker)
	if ast.IsIdentifier(property) && router != nil && router.method != "" && router.method == property.Text() {
		return router
	}
	return nil
}

// The router call a navigation goes through, as the advice for its link component.
func routerCallAdvice(callee *ast.Node, typeChecker *checker.Checker) linkAdvice {
	if ast.IsPropertyAccessExpression(callee) {
		owner := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
		if callee.Name().Text() == "assign" && isWindowLocation(owner, typeChecker) {
			return reactLink
		}
		router := routerHook(owner, typeChecker)
		if router != nil && router.method != "" && router.method == callee.Name().Text() {
			return router.advice
		}
		return nil
	}
	if !ast.IsIdentifier(callee) {
		return nil
	}
	if router := routerHook(callee, typeChecker); router != nil && router.method == "" {
		return router.advice
	}
	if destructured := destructuredHookMethod(callee, typeChecker); destructured != nil {
		return destructured.advice
	}
	// preact-router exports route(path) as a plain function, not a hook.
	if imported, ok := collections.ImportedName(callee, typeChecker, []string{"preact-router"}); ok && imported == "route" {
		return preactLink
	}
	return nil
}

func isWindowLocation(expression *ast.Node, typeChecker *checker.Checker) bool {
	target := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if coresyntaxast.IsUnshadowedGlobal(target, "location", typeChecker) {
		return true
	}
	return ast.IsPropertyAccessExpression(target) && target.Name().Text() == "location" &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(target.Expression())), "window", typeChecker)
}

// The path a single navigation statement goes to: router.push(path), navigate(path), route(path),
// location.assign(path) or location.href = path.
func navigationTarget(expression *ast.Node, typeChecker *checker.Checker) *navigationTargetInfo {
	node := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if ast.IsCallExpression(node) && len(tsx.Arguments(node)) == 1 {
		advice := routerCallAdvice(sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression())), typeChecker)
		if advice == nil {
			return nil
		}
		return internalPath(tsx.Arguments(node)[0], advice)
	}
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	assigned := sharedmisc.UnwrapExpression(tsx.Unreparse(node.AsBinaryExpression().Left))
	isHref := ast.IsPropertyAccessExpression(assigned) && assigned.Name().Text() == "href" && isWindowLocation(assigned.Expression(), typeChecker)
	if isHref || isWindowLocation(assigned, typeChecker) {
		return internalPath(node.AsBinaryExpression().Right, reactLink)
	}
	return nil
}

func handlerNavigation(value *ast.Node, typeChecker *checker.Checker) *navigationTargetInfo {
	if value == nil {
		return nil
	}
	handler := sharedmisc.UnwrapExpression(tsx.Unreparse(value))
	if handler == nil || !(ast.IsArrowFunction(handler) || ast.IsFunctionExpression(handler)) {
		return nil
	}
	body := tsx.Unreparse(handler.Body())
	if !ast.IsBlock(body) {
		return navigationTarget(body, typeChecker)
	}
	statements := tsx.Statements(body)
	if len(statements) == 1 && ast.IsExpressionStatement(statements[0]) {
		return navigationTarget(statements[0].Expression(), typeChecker)
	}
	return nil
}

func elementTag(element *ast.Node) string {
	tag := element.TagName()
	if ast.IsIdentifier(tag) {
		return tag.Text()
	}
	return tsx.Text(ast.GetSourceFileOfNode(tag), tag)
}

func navigationAttributeValue(attribute *ast.Node) *ast.Node {
	value := attribute.Initializer()
	if value != nil && ast.IsJsxExpression(value) {
		return value.Expression()
	}
	return value
}

// Later JSX properties override earlier ones, including named entries in inline spreads.
func lastNavigationProp(element *ast.Node, name string) (*ast.Node, *ast.Node) {
	for _, attribute := range slices.Backward(element.Attributes().Properties()) {
		if ast.IsJsxAttribute(attribute) {
			if ast.IsIdentifier(attribute.Name()) && attribute.Name().Text() == name {
				return attribute, navigationAttributeValue(attribute)
			}
			continue
		}
		spread := sharedmisc.UnwrapExpression(attribute.Expression())
		if spread == nil || !ast.IsObjectLiteralExpression(spread) {
			continue
		}
		property, _ := coresyntaxast.EffectiveProperty(spread, name, nil, 0)
		if property == nil {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			return property, property.Initializer()
		}
		return property, property.Name()
	}
	return nil, nil
}

// A component can forward href to an anchor. An href on a native button or span cannot.
func componentHasHref(element *ast.Node, tag string, target *navigationTargetInfo, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(element.TagName()) && (tag == "" || tag[0] < 'A' || tag[0] > 'Z') {
		return false
	}
	_, value := lastNavigationProp(element, "href")
	value = sharedmisc.UnwrapExpression(value)
	if frontendlifecycle.OptionAbsent(value, typeChecker) || value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindTrueKeyword {
		return false
	}
	return !ast.IsStringLiteralLike(value) || value.Text() == target.path
}

// Called for each JSX opening or self-closing element from the frontend node walk.
func CheckNavigationWithoutLink(element *ast.Node, context *rule.Context) {
	attribute, value := lastNavigationProp(element, "onClick")
	if attribute == nil {
		return
	}
	tag := elementTag(element)
	// A is the @solidjs/router link (Router 0.x and 1.x).
	switch tag {
	case "a", "A", "Link", "NavLink":
		return
	}
	fileName := ast.GetSourceFileOfNode(element).FileName()
	if !jsxFile.Test(fileName) {
		return
	}
	target := handlerNavigation(value, context.Checker)
	if target == nil {
		return
	}
	if componentHasHref(element, tag, target, context.Checker) {
		return
	}
	context.Report(attribute, navigationWithoutLinkRuleID,
		"This <"+tag+"> navigates to "+target.source+" only from onClick, so it has no href: crawlers never discover the target page and users cannot open it in a new tab. "+target.advice(target.source),
		contextualReason(target, fileName, context), nil)
}

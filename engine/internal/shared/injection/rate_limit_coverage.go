// Port of lib/security/auth-crypto/rate-limit-coverage.ts.
//
// Where rate limiters are applied in a program: which apps and routers carry one, how routers are mounted, and
// which files connect a route to a limiter.
package injection

import (
	"regexp"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var limiterPackages = []string{
	"express-rate-limit",
	"rate-limiter-flexible",
	"express-slow-down",
	"@fastify/rate-limit",
	"fastify-rate-limit",
	"hono-rate-limiter",
	"@nestjs/throttler",
	"@upstash/ratelimit",
	"@adonisjs/limiter",
	"sveltekit-rate-limiter",
}

var limiterModules = jskit.NewSet(limiterPackages...)

// jsWhitespace is the body of JavaScript's `\s` class, spelled out for Go's regexp.
const jsWhitespace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// Go's regexp for the two patterns that run over the text of every project file (linear time): the first has no
// `\s \d \w \b .` and no lookaround, the second spells `\s` out.
var (
	limiterImport  = regexp.MustCompile(`['"](?:` + quotedAlternatives(limiterPackages) + `)['"]`)
	middlewareCall = regexp.MustCompile(`\.(?:use|register)[` + jsWhitespace + `]*\(`)
	// No `\s \d \w \b .`, no lookaround. The `s` of `slow` is spelled `[sS]` outside the case-insensitive group:
	// Go's `(?i)s` also matches U+017F, which JavaScript's `/i` does not.
	limiterName = regexp.MustCompile(`(?i:rate-?limit|limiter|throttl)|[sS](?i:low-?down)`)
	// `\w` is spelled out; it runs on a parameter's type text.
	nestApplicationType = regexp.MustCompile(`Nest[A-Za-z0-9_]*Application`)
)

// Only a limiter mounted at the application root can cover every route in a file
// that imports a limiter.
var (
	globalUse = jsre.MustCompile("\\.(?:use|register)\\(\\s*(?:['\"`](?:\\/|\\*|\\/\\*)['\"`]\\s*,\\s*)?(?:await\\s+)?[\\w.]*(?:ratelimit|limiter|slowdown|throttl)", "i")
	// Both alternatives bound the text between the two words.
	nestGlobalGuard = jsre.MustCompile(`APP_GUARD[\s\S]{0,120}Throttler|Throttler[\s\S]{0,120}APP_GUARD`, "")
)

var middlewareMethods = map[string]bool{"use": true, "register": true}

const maxMountDepth = 4

// quotedAlternatives is `limiterPackages.map(name => name.replace('/', '\\/')).join('|')`: the names as regular
// expression text.
func quotedAlternatives(names []string) string {
	quoted := make([]string, len(names))
	for index, name := range names {
		quoted[index] = regexp.QuoteMeta(name)
	}
	return strings.Join(quoted, "|")
}

// Files that import each other, by file name.
type importGraph struct {
	Imports    *jskit.Map[string, *jskit.Set[string]]
	ImportedBy *jskit.Map[string, *jskit.Set[string]]
}

// An `app.use(...)` call. Express runs middleware in registration order, so the call is kept to compare it with
// the route or mount it should precede.
type useCall struct {
	Call *ast.Node // CallExpression
	// Registered under an `if`, a loop or a logical expression, so it may not run.
	Conditional bool
}

type limiterUse struct {
	useCall
	// The path prefix it covers; HasPrefix is false when it covers the whole app or router (also at a run-time path),
	// which is the TypeScript's undefined.
	Prefix    string
	HasPrefix bool
}

type mountUse struct {
	useCall
	Parent *ast.Node
	Path   string
}

// Where limiters are applied, keyed by the declaration of the app or router, and how routers are
// mounted on apps.
type middlewareUses struct {
	Limited *jskit.Map[*ast.Node, *jskit.Set[string]]
	// `app.use(limiter)` and `app.use('/auth', limiter)`, by the app or router they are applied to.
	LimiterUses *jskit.Map[*ast.Node, []limiterUse]
	// `app.use('/auth', authRouter)`: where a router is mounted, by router.
	RouterMounts *jskit.Map[*ast.Node, []mountUse]
}

// Coverage: how a limiter covers a route: on every path that reaches it, or only on some runs. The empty value is
// the TypeScript's undefined.
type Coverage string

const (
	CoverageCovered     Coverage = "covered"
	CoverageConditional Coverage = "conditional"
)

// ProgramSummary: which project files import a limiter, which apply one by a text scan, where limiters are
// applied, the router mounts, and how files import each other.
type ProgramSummary struct {
	middlewareUses
	NestAppLimited bool
	LimiterFiles   *jskit.Set[string]
	AppliedFiles   *jskit.Set[string]
	Graph          *importGraph // nil where the TypeScript has undefined
}

// CheckerHolder is what the checks need of a rule context when they run outside the analyzer's per-file walk.
type CheckerHolder struct {
	Checker *checker.Checker
}

// programSummaries is the `programSummaries` WeakMap of the TypeScript, kept with the program.
var programSummaries = rule.NewKey[*ProgramSummary]("injection.programSummaries")

func setFor[Key comparable, Item comparable](items *jskit.Map[Key, *jskit.Set[Item]], key Key) *jskit.Set[Item] {
	known, found := items.Get(key)
	if found {
		return known
	}
	created := jskit.NewSet[Item]()
	items.Set(key, created)
	return created
}

func listFor[Key comparable, Item any](items *jskit.Map[Key, []Item], key Key) []Item {
	known, _ := items.Get(key)
	return known
}

// Files each project file imports, as resolved by the program, plus the reverse edges. The TypeScript's
// program-resolved branch: the bundled compiler resolves modules itself.
func buildImportGraph(program *compiler.Program, sources []*ast.SourceFile) *importGraph {
	imports := jskit.NewMap[string, *jskit.Set[string]]()
	importedBy := jskit.NewMap[string, *jskit.Set[string]]()
	for _, source := range sources {
		for _, importNode := range source.Imports() {
			if !ast.IsStringLiteralLike(importNode) {
				continue
			}
			resolved := program.GetResolvedModule(source, importNode.Text(), program.GetModeForUsageLocation(source, importNode))
			if resolved == nil || resolved.ResolvedFileName == "" {
				continue
			}
			target := resolved.ResolvedFileName
			setFor(imports, source.FileName()).Add(target)
			setFor(importedBy, target).Add(source.FileName())
		}
	}
	return &importGraph{Imports: imports, ImportedBy: importedBy}
}

func reachableFrom(start string, edges *jskit.Map[string, *jskit.Set[string]]) *jskit.Set[string] {
	seen := jskit.NewSet(start)
	queue := []string{start}
	for len(queue) > 0 {
		current := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		next, found := edges.Get(current)
		if !found {
			continue
		}
		for _, candidate := range next.Values() {
			if seen.Has(candidate) {
				continue
			}
			seen.Add(candidate)
			queue = append(queue, candidate)
		}
	}
	return seen
}

// SummarizeProgram is cached per program (programSummaries WeakMap): which project files import a limiter, which of
// them apply one by a text scan, the apps and routers a limiter is applied to, the router mounts, and how files
// import each other.
func SummarizeProgram(program *compiler.Program) *ProgramSummary {
	engineProgram := rule.ProgramOf(program)
	return programSummaries.InProgram(engineProgram, func() *ProgramSummary {
		sources := projectSources(program)
		limiterSources := []*ast.SourceFile{}
		for _, source := range sources {
			if limiterImport.MatchString(source.Text()) {
				limiterSources = append(limiterSources, source)
			}
		}
		appliedSources := []*ast.SourceFile{}
		for _, source := range limiterSources {
			if globalUse.Test(source.Text()) || nestGlobalGuard.Test(source.Text()) {
				appliedSources = append(appliedSources, source)
			}
		}
		uses := middlewareUsesOf(engineProgram.Checker, sources)
		summary := &ProgramSummary{
			middlewareUses: uses,
			NestAppLimited: nestApplicationsLimited(uses, sources),
			LimiterFiles:   jskit.NewSet[string](),
			AppliedFiles:   jskit.NewSet[string](),
		}
		for _, source := range limiterSources {
			summary.LimiterFiles.Add(source.FileName())
		}
		for _, source := range appliedSources {
			summary.AppliedFiles.Add(source.FileName())
		}
		if len(limiterSources) > 0 {
			summary.Graph = buildImportGraph(program, sources)
		}
		return summary
	})
}

// `app.use(limiter)` and `fastify.register(rateLimit)` keyed by the declaration of the app or
// router they apply to, with the files they are in; `app.use('/auth', authRouter)` mounts as router
// declaration -> app declarations.
func middlewareUsesOf(typeChecker *checker.Checker, sources []*ast.SourceFile) middlewareUses {
	context := CheckerHolder{Checker: typeChecker}
	uses := middlewareUses{
		Limited:      jskit.NewMap[*ast.Node, *jskit.Set[string]](),
		LimiterUses:  jskit.NewMap[*ast.Node, []limiterUse](),
		RouterMounts: jskit.NewMap[*ast.Node, []mountUse](),
	}
	for _, source := range sources {
		if !middlewareCall.MatchString(source.Text()) {
			continue
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				method, hasMethod := secexposure.MethodName(node)
				callee := sharedmisc.UnwrapExpression(node.Expression())
				if hasMethod && middlewareMethods[method] && callee != nil && ast.IsPropertyAccessExpression(callee) {
					target := ReceiverDeclaration(callee.Expression(), context.Checker)
					if target != nil {
						recordUse(node, target, context, &uses)
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(source.AsNode())
	}
	return uses
}

func recordUse(call *ast.Node, target *ast.Node, context CheckerHolder, uses *middlewareUses) {
	path, hasPath := secexposure.UsePathOf(call, context.Checker)
	currentUse := useCall{Call: call, Conditional: runsConditionally(call)}
	for _, argument := range tsx.Arguments(call) {
		if IsLimiter(argument, context, 0) {
			// A limiter at a run-time path keeps its earlier reading as covering the app it is applied to.
			wholeReceiver := !hasPath || path == secexposure.DynamicPath
			if wholeReceiver {
				setFor(uses.Limited, target).Add(ast.GetSourceFileOfNode(call).FileName())
			}
			use := limiterUse{useCall: currentUse}
			if !wholeReceiver {
				use.Prefix = path
				use.HasPrefix = true
			}
			existing := listFor(uses.LimiterUses, target)
			uses.LimiterUses.Set(target, append(existing, use))
			continue
		}
		var mounted *ast.Node
		if isReference(argument) {
			mounted = ReceiverDeclaration(argument, context.Checker)
		}
		if mounted != nil {
			mountPath := ""
			if hasPath {
				mountPath = path
			}
			existing := listFor(uses.RouterMounts, mounted)
			uses.RouterMounts.Set(mounted, append(existing, mountUse{useCall: currentUse, Parent: target, Path: mountPath}))
		}
	}
}

// The function body or file whose statements run the call in order.
func executionScope(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(node), func(ancestor *ast.Node) bool {
		return ast.IsFunctionLike(ancestor) || ast.IsSourceFile(ancestor)
	})
}

// The call sits under an `if`, a `switch` case, a loop, a `catch`, a conditional or a logical expression
// within its function, so it may not run.
func runsConditionally(call *ast.Node) bool {
	scope := executionScope(call)
	for node := call; node.Parent != nil && node.Parent != scope; node = node.Parent {
		parent := node.Parent
		if ast.IsIfStatement(parent) && parent.Expression() != node {
			return true
		}
		if ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition != node {
			return true
		}
		if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == node && isLogicalOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
			return true
		}
		if ast.IsIterationStatement(parent, false) || ast.IsCaseClause(parent) || ast.IsDefaultClause(parent) || ast.IsCatchClause(parent) {
			return true
		}
	}
	return false
}

func isLogicalOperator(kind ast.Kind) bool {
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken || kind == ast.KindQuestionQuestionToken
}

// Middleware registered after a route or mount in the same function does not run for it. Calls in different
// files or functions have no order the analysis can see, so they keep counting.
func registeredBefore(use *ast.Node, registration *ast.Node) bool {
	useFile := ast.GetSourceFileOfNode(use)
	registrationFile := ast.GetSourceFileOfNode(registration)
	if useFile != registrationFile {
		return true
	}
	if executionScope(use) != executionScope(registration) {
		return true
	}
	return tsx.Start(useFile, use) < tsx.Start(registrationFile, registration)
}

func isReference(argument *ast.Node) bool {
	node := sharedmisc.UnwrapExpression(argument)
	return ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node)
}

// The declaration an app or router expression names, through imports, so `app` in a route file and
// the `app` exported by the setup file compare equal.
// ReceiverDeclaration returns nil where the TypeScript returns undefined. expression is an Expression.
func ReceiverDeclaration(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	node := sharedmisc.UnwrapExpression(expression)
	var name *ast.Node
	if ast.IsIdentifier(node) {
		name = node
	} else if ast.IsPropertyAccessExpression(node) {
		name = node.Name()
	}
	if name == nil {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// A Nest application: a parameter typed `INestApplication` or a value from `NestFactory.create`. A
// Nest route has no receiver, so a limiter applied to the application covers its controllers.
func isNestApplication(declaration *ast.Node) bool {
	if declaration.Kind == ast.KindParameter {
		typeNode := tsx.DeclaredType(declaration)
		return typeNode != nil && nestApplicationType.MatchString(tsx.Text(ast.GetSourceFileOfNode(typeNode), typeNode))
	}
	return isNestRoot(declaration)
}

func isNestRoot(declaration *ast.Node) bool {
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if ast.IsAwaitExpression(initializer) {
		initializer = sharedmisc.UnwrapExpression(initializer.Expression())
	}
	if !ast.IsCallExpression(initializer) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(initializer.Expression())
	if callee == nil || !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	object := tsx.Unreparse(callee.Expression())
	return ast.IsIdentifier(object) && object.Text() == "NestFactory" && callee.Name().Text() == "create"
}

func nestRoots(sources []*ast.SourceFile) []*ast.Node {
	roots := []*ast.Node{}
	for _, source := range sources {
		if !strings.Contains(source.Text(), "NestFactory") {
			continue
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if isNestRoot(node) {
				roots = append(roots, node)
			}
			tsx.ForEachChild(node, visit)
		}
		visit(source.AsNode())
	}
	return roots
}

// Controllers carry no link to an application, so a limiter on a Nest application covers them only
// when it is unambiguous: every `NestFactory.create` application is limited, or there is at most one.
func nestApplicationsLimited(uses middlewareUses, sources []*ast.SourceFile) bool {
	anyNestApplication := false
	for _, key := range uses.Limited.Keys() {
		if isNestApplication(key) {
			anyNestApplication = true
			break
		}
	}
	if !anyNestApplication {
		return false
	}
	roots := nestRoots(sources)
	if len(roots) <= 1 {
		return true
	}
	for _, root := range roots {
		if !uses.Limited.Has(root) {
			return false
		}
	}
	return true
}

// The route's app or router applies a limiter before `registration`, or every app or router it is mounted on
// does before mounting it: to every path, or to a prefix that holds the route's path as seen from that app. One
// unprotected mount leaves the route reachable without a limit.
// LimitedReceiver: receiver and registration are Nodes; the TypeScript defaults routePath to an empty string and depth to 0.
func LimitedReceiver(summary *ProgramSummary, receiver *ast.Node, registration *ast.Node, routePath string, depth int) Coverage {
	limiterUses, _ := summary.LimiterUses.Get(receiver)
	own := ownLimiterCoverage(limiterUses, registration, routePath)
	if own == CoverageCovered {
		return own
	}
	mounts, _ := summary.RouterMounts.Get(receiver)
	if len(mounts) == 0 || depth >= maxMountDepth {
		return own
	}
	coverage := CoverageCovered
	for _, mount := range mounts {
		parentCoverage := LimitedReceiver(summary, mount.Parent, mount.Call, secexposure.JoinedPath(mount.Path, routePath), depth+1)
		if parentCoverage == "" {
			return own
		}
		if parentCoverage == CoverageConditional {
			coverage = parentCoverage
		}
	}
	return coverage
}

// Whether the route's app or router, or an app or router it is mounted on, applies a limiter at all: the coverage
// was then decided from those uses, so an order-blind text match elsewhere must not overrule it.
// ChainAppliesLimiter: the TypeScript defaults depth to 0.
func ChainAppliesLimiter(summary *ProgramSummary, receiver *ast.Node, depth int) bool {
	if uses, _ := summary.LimiterUses.Get(receiver); len(uses) > 0 {
		return true
	}
	if depth >= maxMountDepth {
		return false
	}
	mounts, _ := summary.RouterMounts.Get(receiver)
	for _, mount := range mounts {
		if ChainAppliesLimiter(summary, mount.Parent, depth+1) {
			return true
		}
	}
	return false
}

func ownLimiterCoverage(uses []limiterUse, registration *ast.Node, path string) Coverage {
	coverage := Coverage("")
	for _, use := range uses {
		if !registeredBefore(use.Call, registration) {
			continue
		}
		if use.HasPrefix && !secexposure.PrefixLimited(use.Prefix, path) {
			continue
		}
		if !use.Conditional {
			return CoverageCovered
		}
		coverage = CoverageConditional
	}
	return coverage
}

// AppliedInFile: some app or router has a limiter applied from this file.
func AppliedInFile(summary *ProgramSummary, fileName string) bool {
	for _, files := range summary.Limited.Values() {
		if files.Has(fileName) {
			return true
		}
	}
	return false
}

// A limiter file counts as connected when it is the route's file, one the route's file imports, or
// app setup that imports it.
// LimiterIsConnected reports whether some limiter file is connected to the route's file.
func LimiterIsConnected(summary *ProgramSummary, routeFile string) bool {
	if summary.LimiterFiles.Len() == 0 || summary.Graph == nil {
		return false
	}
	connected := reachableFrom(routeFile, summary.Graph.Imports)
	for _, file := range reachableFrom(routeFile, summary.Graph.ImportedBy).Values() {
		connected.Add(file)
	}
	for _, file := range summary.LimiterFiles.Values() {
		if connected.Has(file) {
			return true
		}
	}
	return false
}

// propertyNameOf is the name of an object literal member that has an identifier or string literal name; ok is false
// where the TypeScript returns undefined.
func propertyNameOf(property *ast.Node) (name string, ok bool) {
	propertyName := property.Name()
	if propertyName != nil && (ast.IsIdentifier(propertyName) || ast.IsStringLiteralLike(propertyName)) {
		return propertyName.Text(), true
	}
	return "", false
}

// IsLimiter: expression may be nil; the TypeScript defaults depth to 0.
func IsLimiter(expression *ast.Node, context CheckerHolder, depth int) bool {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil || depth > 3 {
		return false
	}
	if ast.IsArrayLiteralExpression(node) {
		for _, element := range node.Elements() {
			if IsLimiter(element, context, depth+1) {
				return true
			}
		}
		return false
	}
	if ast.IsObjectLiteralExpression(node) {
		return objectHasLimiter(node, context, depth+1)
	}
	if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
		return IsLimiter(node.Expression(), context, depth+1)
	}
	if ast.IsPropertyAccessExpression(node) {
		return limiterName.MatchString(node.Name().Text()) || IsLimiter(node.Expression(), context, depth+1)
	}
	if !ast.IsIdentifier(node) {
		return false
	}
	binding := securitybindings.ImportedFrom(node, context.Checker)
	if limiterName.MatchString(node.Text()) || (binding != nil && limiterModules.Has(binding.Module)) {
		return true
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	return ast.IsVariableDeclaration(declaration) && IsLimiter(declaration.Initializer(), context, depth+1)
}

// Fastify route options: `{ config: { rateLimit: { max: 5 } } }`.
func objectHasLimiter(object *ast.Node, context CheckerHolder, depth int) bool {
	for _, property := range object.Properties() {
		if name, ok := propertyNameOf(property); ok && name != "" && limiterName.MatchString(name) {
			return true
		}
		if ast.IsPropertyAssignment(property) && IsLimiter(property.Initializer(), context, depth) {
			return true
		}
	}
	return false
}

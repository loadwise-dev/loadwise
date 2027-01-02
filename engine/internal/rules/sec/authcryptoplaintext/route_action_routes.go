package authcryptoplaintext

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindingsexpress"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const routeActionRuleId = "server-action-missing-auth"

var remixOnlyModule = jsre.MustCompile(`^@remix-run\/.+`, "")
var reactRouterModule = jsre.MustCompile(`^(?:react-router|@react-router\/.+)$`, "")
var remixRoutePath = jsre.MustCompile(`(?:^|[/\\])app[/\\]routes[/\\]`, "")
var sveltekitHooks = jsre.MustCompile(`^hooks\.server\.[cm]?[jt]s$`, "")
var typesModule = jsre.MustCompile(`^\.\/\+types\/`, "")
var actionOrExportStar = jsre.MustCompile(`\baction|\bexport\s*\*`, "")
var hooksAuthText = jsre.MustCompile(`auth|session|user|redirect`, "i")

// Middleware exported by a React Router route runs before its action.
var routeMiddlewareExports = []string{"middleware", "unstable_middleware"}

const routeActionMessage = "Route action updates or deletes data without an authentication or session check. A parent loader does not protect an action: check the session (for example `requireUser(request)` or `locals.user`) in the action itself."
const middlewareReason = "The route exports middleware that may authenticate requests before the action runs; check that it covers the write."
const hooksReason = "A SvelteKit `hooks.server` file may reject unauthenticated requests before this action runs; check that it covers this route."
const budgetReason = "Route action analysis reached its traversal budget before resolving all helpers or exports; verify that skipped paths are authenticated."
const unresolvedSpreadReason = "SvelteKit `actions` includes an unresolved object spread that may define unauthenticated action handlers; verify that spread actions check authentication."

// hooksAuthByProgram is the WeakMap of the same name, keyed by program.
var hooksAuthByProgram = rule.NewKey[*bool]("authcryptoplaintext.hooksAuthByProgram")

func importsModule(sourceFile *ast.SourceFile, pattern *jsre.Regexp) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) &&
			ast.IsStringLiteral(statement.AsImportDeclaration().ModuleSpecifier) &&
			pattern.Test(statement.AsImportDeclaration().ModuleSpecifier.Text()) {
			return true
		}
	}
	return false
}

// baseName is `path.basename(file)`.
func baseName(file string) string {
	file = strings.TrimRight(file, "/\\")
	if index := strings.LastIndexAny(file, "/\\"); index >= 0 {
		return file[index+1:]
	}
	return file
}

// reportRouteAction takes an empty reason to mean none.
func reportRouteAction(action *ast.Node, anchor *ast.Node, context *model.SecurityRuleContext, reason string) {
	result := securitybindingsexpress.HasUnguardedWrite(action, context.Checker)
	if !result.Unguarded && !result.BudgetExhausted {
		return
	}
	site := anchor
	if ast.GetSourceFileOfNode(action) == context.File {
		site = action
	}
	if reason == "" && result.BudgetExhausted {
		reason = budgetReason
	}
	context.Report(site, routeActionRuleId, routeActionMessage, reason, nil)
}

func checkRemixAction(sourceFile *ast.SourceFile, exports *jskit.Map[string, *ast.Node], context *model.SecurityRuleContext) {
	isRemixRoute := importsModule(sourceFile, remixOnlyModule) ||
		importsModule(sourceFile, reactRouterModule) ||
		importsModule(sourceFile, typesModule) ||
		remixRoutePath.Test(sourceFile.FileName())
	if !isRemixRoute {
		return
	}
	budgetExhausted := false
	noteBudget := func() {
		budgetExhausted = true
	}
	published, _ := exports.Get("action")
	var forwarded *securitybindingsexpress.ForwardedValue
	if published == nil {
		forwarded = securitybindingsexpress.ForwardedExport(sourceFile, "action", context.Checker, nil, noteBudget)
	}
	value := published
	if value == nil && forwarded != nil {
		value = forwarded.Value
	}
	if value == nil {
		if budgetExhausted {
			context.Report(sourceFile.AsNode(), routeActionRuleId, routeActionMessage, budgetReason, nil)
		}
		return
	}
	anchor := value
	if forwarded != nil && forwarded.Anchor != nil {
		anchor = forwarded.Anchor
	}
	action := securitybindingsexpress.ResolveRouteValue(value, context.Checker, true, noteBudget)
	if !securitybindingsexpress.RouteActionValuesActionFunction(action) {
		if budgetExhausted {
			context.Report(anchor, routeActionRuleId, routeActionMessage, budgetReason, nil)
		}
		return
	}
	isReactRouterRoute := importsModule(sourceFile, reactRouterModule) ||
		importsModule(sourceFile, typesModule) ||
		(remixRoutePath.Test(sourceFile.FileName()) &&
			!importsModule(sourceFile, remixOnlyModule) &&
			!importsModule(ast.GetSourceFileOfNode(action), remixOnlyModule))
	reason := ""
	if isReactRouterRoute {
		for _, name := range routeMiddlewareExports {
			if exports.Has(name) || securitybindingsexpress.ForwardedExport(sourceFile, name, context.Checker, nil, nil) != nil {
				reason = middlewareReason
				break
			}
		}
	}
	reportRouteAction(action, anchor, context, reason)
}

// Any `hooks.server` file that reads a session or redirects may gate every route. The TypeScript 7 program lists its
// project sources only through getToolingSourceFiles; here the program lists them all.
func hooksMayGateRoutes(context *model.SecurityRuleContext) bool {
	gated := hooksAuthByProgram.InProgram(context.Program, func() *bool {
		known := false
		for _, file := range context.Program.TS.GetSourceFiles() {
			if sveltekitHooks.Test(baseName(file.FileName())) && hooksAuthText.Test(file.Text()) {
				known = true
				break
			}
		}
		return &known
	})
	return *gated
}

const maxSpreadDepth = 16
const maxSpreadVisits = 512

// collectedActions is the TypeScript's CollectedActions; the sets and the map keep insertion order because the reports
// follow it.
type collectedActions struct {
	named              *jskit.Map[string, *ast.Node]
	uncertainNamed     *jskit.Set[string]
	anonymous          *jskit.Set[*ast.Node]
	uncertainAnonymous *jskit.Set[*ast.Node]
	unresolvedSpreads  *jskit.Set[*ast.Node]
	truncated          bool
}

func newCollectedActions() *collectedActions {
	return &collectedActions{
		named:              jskit.NewMap[string, *ast.Node](),
		uncertainNamed:     jskit.NewSet[string](),
		anonymous:          jskit.NewSet[*ast.Node](),
		uncertainAnonymous: jskit.NewSet[*ast.Node](),
		unresolvedSpreads:  jskit.NewSet[*ast.Node](),
	}
}

func collectSvelteKitActions(root *ast.Node, typeChecker *checker.Checker, noteBudget func()) *collectedActions {
	active := map[*ast.Node]bool{}
	cache := map[*ast.Node]*collectedActions{}
	truncatedCache := map[*ast.Node]map[int]*collectedActions{}
	visits := 0

	var collect func(object *ast.Node, depth int) *collectedActions

	mergeSpread := func(property *ast.Node, collected *collectedActions, depth int) {
		target := securitybindingsexpress.ResolveRouteValue(property.Expression(), typeChecker, true, noteBudget)
		if !ast.IsObjectLiteralExpression(target) {
			collected.unresolvedSpreads.Add(property)
			return
		}
		nested := collect(target, depth+1)
		if nested.truncated {
			for _, key := range collected.named.Keys() {
				collected.uncertainNamed.Add(key)
			}
			for _, node := range collected.anonymous.Values() {
				collected.uncertainAnonymous.Add(node)
			}
			collected.truncated = true
		}
		nested.named.Each(func(key string, value *ast.Node) {
			collected.named.Set(key, value)
			if nested.uncertainNamed.Has(key) {
				collected.uncertainNamed.Add(key)
			} else {
				collected.uncertainNamed.Delete(key)
			}
		})
		for _, node := range nested.anonymous.Values() {
			collected.anonymous.Add(node)
			if nested.uncertainAnonymous.Has(node) {
				collected.uncertainAnonymous.Add(node)
			} else {
				collected.uncertainAnonymous.Delete(node)
			}
		}
		for _, node := range nested.unresolvedSpreads.Values() {
			if ast.GetSourceFileOfNode(node) == ast.GetSourceFileOfNode(property) {
				collected.unresolvedSpreads.Add(node)
			} else {
				collected.unresolvedSpreads.Add(property)
			}
		}
	}

	collect = func(object *ast.Node, depth int) *collectedActions {
		if cached, found := cache[object]; found {
			return cached
		}
		if cached, found := truncatedCache[object][depth]; found {
			return cached
		}
		collected := newCollectedActions()
		if active[object] {
			return collected
		}
		if depth >= maxSpreadDepth || visits >= maxSpreadVisits {
			noteBudget()
			collected.truncated = true
			return collected
		}
		visits++
		active[object] = true
		for _, property := range object.Properties() {
			if ast.IsSpreadAssignment(property) {
				mergeSpread(property, collected, depth)
				continue
			}
			var written *ast.Node
			switch {
			case ast.IsPropertyAssignment(property):
				written = sharedmisc.UnwrapExpression(property.Initializer())
			case ast.IsShorthandPropertyAssignment(property):
				written = property.Name()
			default:
				written = property
			}
			name, named := "", false
			if ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) || ast.IsMethodDeclaration(property) {
				name, named = coresyntaxast.StaticPropertyName(property.Name(), nil)
			}
			if named {
				collected.named.Set(name, written)
				collected.uncertainNamed.Delete(name)
			} else {
				collected.anonymous.Add(written)
			}
		}
		delete(active, object)
		if !collected.truncated {
			cache[object] = collected
		} else {
			byDepth, found := truncatedCache[object]
			if !found {
				byDepth = map[int]*collectedActions{}
				truncatedCache[object] = byDepth
			}
			byDepth[depth] = collected
		}
		return collected
	}

	return collect(root, 0)
}

func checkSvelteKitActions(sourceFile *ast.SourceFile, exports *jskit.Map[string, *ast.Node], context *model.SecurityRuleContext) {
	if !securitybindingsexpress.SVELTEKIT_PAGE_SERVER.Test(baseName(sourceFile.FileName())) {
		return
	}
	budgetExhausted := false
	noteBudget := func() {
		budgetExhausted = true
	}
	published, _ := exports.Get("actions")
	var forwarded *securitybindingsexpress.ForwardedValue
	if published == nil {
		forwarded = securitybindingsexpress.ForwardedExport(sourceFile, "actions", context.Checker, nil, noteBudget)
	}
	value := published
	if value == nil && forwarded != nil {
		value = forwarded.Value
	}
	if value == nil {
		if budgetExhausted {
			context.Report(sourceFile.AsNode(), routeActionRuleId, routeActionMessage, budgetReason, nil)
		}
		return
	}
	anchor := value
	if forwarded != nil && forwarded.Anchor != nil {
		anchor = forwarded.Anchor
	}
	actions := securitybindingsexpress.ResolveRouteValue(value, context.Checker, true, noteBudget)
	if !ast.IsObjectLiteralExpression(actions) {
		if budgetExhausted {
			context.Report(anchor, routeActionRuleId, routeActionMessage, budgetReason, nil)
		}
		return
	}
	reason := ""
	if hooksMayGateRoutes(context) {
		reason = hooksReason
	}
	collected := collectSvelteKitActions(actions, context.Checker, noteBudget)
	reportCollectedActions(collected, anchor, context, reason)
	if budgetExhausted {
		if reason == "" {
			reason = budgetReason
		}
		context.Report(anchor, routeActionRuleId, routeActionMessage, reason, nil)
	}
}

// reportCollectedActions: reason is "" when undefined.
func reportCollectedActions(collected *collectedActions, anchor *ast.Node, context *model.SecurityRuleContext, reason string) {
	type entry struct {
		written   *ast.Node
		uncertain bool
	}
	entries := []entry{}
	collected.named.Each(func(name string, written *ast.Node) {
		entries = append(entries, entry{written, collected.uncertainNamed.Has(name)})
	})
	for _, written := range collected.anonymous.Values() {
		entries = append(entries, entry{written, collected.uncertainAnonymous.Has(written)})
	}
	for _, current := range entries {
		entryReason := reason
		if entryReason == "" && current.uncertain {
			entryReason = budgetReason
		}
		entryBudgetExhausted := false
		action := securitybindingsexpress.ResolveRouteValue(current.written, context.Checker, true, func() {
			entryBudgetExhausted = true
		})
		if securitybindingsexpress.RouteActionValuesActionFunction(action) {
			reportRouteAction(action, anchor, context, entryReason)
		} else if entryBudgetExhausted {
			if entryReason == "" {
				entryReason = budgetReason
			}
			context.Report(anchor, routeActionRuleId, routeActionMessage, entryReason, nil)
		}
	}
	for _, spread := range collected.unresolvedSpreads.Values() {
		site := anchor
		if ast.GetSourceFileOfNode(spread) == context.File {
			site = spread
		}
		spreadReason := reason
		if spreadReason == "" {
			spreadReason = unresolvedSpreadReason
		}
		context.Report(site, routeActionRuleId, routeActionMessage, spreadReason, nil)
	}
}

func CheckRouteActions(sourceFile *ast.SourceFile, context *model.SecurityRuleContext) {
	// None of these reports carries the proof a default report asks for.
	if context.Scan.ProofOnly(routeActionRuleId) {
		return
	}
	if !actionOrExportStar.Test(sourceFile.Text()) || securitybindingsexpress.IsPublicRoute(sourceFile.FileName()) {
		return
	}
	exports := securitybindingsexpress.RouteExports(sourceFile)
	checkRemixAction(sourceFile, exports, context)
	checkSvelteKitActions(sourceFile, exports, context)
}

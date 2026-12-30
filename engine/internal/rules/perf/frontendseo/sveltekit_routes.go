package frontendseo

// SvelteKit page rules, read from the script of a `src/routes/**/+page.svelte`:
// - svelte-missing-route-metadata: neither the page nor any `+layout.svelte` above it writes a <title> in
//   `<svelte:head>`, so the route is served without one.
// - svelte-client-fetched-page-content: the page fills rendered state from a `fetch` inside `onMount`, which runs
//   only in the browser, so the server HTML that crawlers and link previews read lacks that content.
import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var sveltePagePattern = jsre.MustCompile(`^(src\/routes)\/(?:(.*)\/)?\+page(?:@([^/]*))?\.svelte$`, "i")
var layoutFile = jsre.MustCompile(`^\+layout(?:@([^/]*))?\.svelte$`, "i")
var svelteHeadBlock = jsre.MustCompile(`<svelte:head\b[^>]*>([\s\S]*?)<\/svelte:head>`, "gi")
var templateTitle = jsre.MustCompile(`<title\b[^>]*>\s*[^<\s]`, "i")

type svelteKitPageInfo struct {
	component, directory, routesDirectory string
	resetTarget                           *string
}

type layoutComponent struct {
	file        string
	resetTarget *string
}

var layoutsByScan = rule.NewKey[*rule.Memo[string, *layoutComponent]]("frontendseo.layouts")
var layoutTitlesByScan = rule.NewKey[*rule.Memo[string, bool]]("frontendseo.layoutTitles")
var routeSsrByScan = rule.NewKey[*rule.Memo[string, ssrOption]]("frontendseo.routeSsr")
var loadExportsByScan = rule.NewKey[*rule.Memo[string, bool]]("frontendseo.loadExports")

func svelteKitPage(fileSystem vfs.FS, sourceFile *ast.SourceFile) *svelteKitPageInfo {
	page := scriptComponent(fileSystem, sourceFile, ".svelte")
	if page == nil {
		return nil
	}
	match := sveltePagePattern.Exec(page.scoped)
	if match == nil {
		return nil
	}
	path, _ := match.Group(2)
	var segments []string
	for segment := range strings.SplitSeq(path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	if frontendlifecycle.HasPrivateSegment(segments) || frontendlifecycle.InPrivatePackage(fileSystem, page.component) {
		return nil
	}
	if !packageDependsOn(fileSystem, page.component, "@sveltejs/kit") {
		return nil
	}
	root, _ := match.Group(1)
	routesDirectory := tspath.CombinePaths(page.component[:len(page.component)-len(page.scoped)], root)
	result := &svelteKitPageInfo{component: page.component, directory: tspath.GetDirectoryPath(page.component), routesDirectory: routesDirectory}
	if target, ok := match.Group(3); ok {
		result.resetTarget = &target
	}
	return result
}

func jumpToResetTarget(fromDirectory, routesDirectory, target string, includeStart bool) string {
	rootResolved := tspath.NormalizePath(routesDirectory)
	if target == "" {
		return routesDirectory
	}
	current := fromDirectory
	if !includeStart {
		current = tspath.GetDirectoryPath(fromDirectory)
	}
	for {
		if tspath.GetBaseFileName(current) == target {
			return current
		}
		if tspath.NormalizePath(current) == rootResolved {
			return ""
		}
		parent := tspath.GetDirectoryPath(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

// Pages share their ancestor directories, so a scan looks up each directory's layout once.
func layoutComponentInDirectory(context *rule.Context, directory string) *layoutComponent {
	memo := layoutsByScan.InScan(context.Scan, func() *rule.Memo[string, *layoutComponent] { return new(rule.Memo[string, *layoutComponent]) })
	return memo.Get(directory, func() *layoutComponent { return findLayoutComponent(context.FS(), directory) })
}

func findLayoutComponent(fileSystem vfs.FS, directory string) *layoutComponent {
	defaultLayout := tspath.CombinePaths(directory, "+layout.svelte")
	if fileSystem.FileExists(defaultLayout) || fileSystem.DirectoryExists(defaultLayout) {
		return &layoutComponent{file: defaultLayout}
	}
	entries := fileSystem.GetAccessibleEntries(directory)
	names := append(append([]string{}, entries.Files...), entries.Directories...)
	jskit.SortStrings(names)
	for _, entry := range names {
		match := layoutFile.Exec(entry)
		if match == nil {
			continue
		}
		result := &layoutComponent{file: tspath.CombinePaths(directory, entry)}
		if target, ok := match.Group(1); ok {
			result.resetTarget = &target
		}
		return result
	}
	return nil
}

// Effective layout directories from nearest to root, respecting SvelteKit `+page@` / `+layout@` resets.
func effectiveLayoutDirectories(context *rule.Context, page *svelteKitPageInfo) []string {
	rootResolved := tspath.NormalizePath(page.routesDirectory)
	var directories []string
	current := page.directory
	if page.resetTarget != nil {
		current = jumpToResetTarget(current, page.routesDirectory, *page.resetTarget, true)
	}
	visited := make(map[string]bool)
	for current != "" {
		resolved := tspath.NormalizePath(current)
		if visited[resolved] {
			break
		}
		visited[resolved] = true
		directories = append(directories, current)
		if resolved == rootResolved {
			break
		}
		layoutInfo := layoutComponentInDirectory(context, current)
		if layoutInfo != nil && layoutInfo.resetTarget != nil {
			current = jumpToResetTarget(current, page.routesDirectory, *layoutInfo.resetTarget, false)
			continue
		}
		parent := tspath.GetDirectoryPath(current)
		if parent == current {
			break
		}
		current = parent
	}
	return directories
}

func writesTitle(markup string) bool {
	cleaned := stripHtmlComments(markup)
	for _, match := range svelteHeadBlock.All(cleaned) {
		headBody, _ := match.Group(1)
		if templateTitle.Test(headBody) {
			return true
		}
	}
	return rendersHeadComponent(markup)
}

func stripHtmlComments(text string) string {
	var parts strings.Builder
	for {
		before, after, found := strings.Cut(text, "<!--")
		parts.WriteString(before)
		if !found {
			break
		}
		_, text, found = strings.Cut(after, "-->")
		if !found {
			break
		}
	}
	return parts.String()
}

// An unreadable layout may write the title, so it counts as one that does.
func layoutMayWriteTitle(context *rule.Context, file string) bool {
	memo := layoutTitlesByScan.InScan(context.Scan, func() *rule.Memo[string, bool] { return new(rule.Memo[string, bool]) })
	return memo.Get(file, func() bool {
		outcome := componentMarkupOutcome(context.FS(), file)
		return outcome.status == "unreadable" || (outcome.status == "ok" && writesTitle(outcome.markup))
	})
}

func checkSvelteRouteMetadata(sourceFile *ast.SourceFile, page *svelteKitPageInfo, context *rule.Context) {
	markup, _ := componentMarkup(context.FS(), page.component)
	if jskit.Trim(markup) == "" || writesTitle(markup) {
		return
	}
	for _, directory := range effectiveLayoutDirectories(context, page) {
		layoutInfo := layoutComponentInDirectory(context, directory)
		if layoutInfo != nil && layoutMayWriteTitle(context, layoutInfo.file) {
			return
		}
	}
	// `src/app.html` is the template of every response, so a title there reaches each page.
	appHtml := readTextOutcome(context.FS(), tspath.CombinePaths(tspath.GetDirectoryPath(page.routesDirectory), "app.html"))
	if appHtml.status == "unreadable" {
		return
	}
	if appHtml.status == "ok" && templateTitle.Test(stripHtmlComments(appHtml.text)) {
		return
	}
	if node := firstScriptStatement(sourceFile); node != nil {
		context.Report(node, "svelte-missing-route-metadata",
			"This SvelteKit page and every `+layout.svelte` above it write no <title> in `<svelte:head>`, so the route is served without one and search results fall back to text the search engine picks. Add `<svelte:head><title>…</title><meta name=\"description\" content=\"…\" /></svelte:head>` here, or a title in a layout built from `page.data`.",
			"", nil)
	}
}

type ssrOption string

const (
	ssrUnset                   ssrOption = ""
	sveltekitRoutesSsrDisabled ssrOption = "false"
	sveltekitRoutesSsrEnabled  ssrOption = "true"
	ssrDynamic                 ssrOption = "dynamic"
)

func ssrOptionFromInitializer(initializer *ast.Node) ssrOption {
	if initializer == nil {
		return ssrDynamic
	}
	switch ast.SkipOuterExpressions(initializer, ast.OEKAll).Kind {
	case ast.KindFalseKeyword:
		return sveltekitRoutesSsrDisabled
	case ast.KindTrueKeyword:
		return sveltekitRoutesSsrEnabled
	default:
		return ssrDynamic
	}
}

func recordObjectDestructuring(objectNode *ast.Node, record func(*ast.Node), reassigned map[string]bool, source *ast.SourceFile) {
	for _, property := range objectNode.Properties() {
		switch property.Kind {
		case ast.KindShorthandPropertyAssignment:
			if !shadowsTopLevelName(property.Name(), source) {
				reassigned[property.Name().Text()] = true
			}
		case ast.KindPropertyAssignment:
			record(tsx.Unreparse(property.Initializer()))
		case ast.KindSpreadAssignment:
			record(tsx.Unreparse(property.Expression()))
		}
	}
}

func reassignedIdentifiers(source *ast.SourceFile) map[string]bool {
	reassigned := make(map[string]bool)
	var record func(*ast.Node)
	record = func(target *ast.Node) {
		node := ast.SkipOuterExpressions(target, ast.OEKAll)
		switch node.Kind {
		case ast.KindIdentifier:
			if !shadowsTopLevelName(node, source) {
				reassigned[node.Text()] = true
			}
		case ast.KindArrayLiteralExpression:
			for _, element := range node.Elements() {
				if ast.IsSpreadElement(element) {
					record(tsx.Unreparse(element.Expression()))
				} else if !ast.IsOmittedExpression(element) {
					record(tsx.Unreparse(element))
				}
			}
		case ast.KindObjectLiteralExpression:
			recordObjectDestructuring(node, record, reassigned, source)
		case ast.KindBinaryExpression:
			if node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
				record(tsx.Unreparse(node.AsBinaryExpression().Left))
			}
		}
	}
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		switch node.Kind {
		case ast.KindBinaryExpression:
			if ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
				record(tsx.Unreparse(node.AsBinaryExpression().Left))
			}
		case ast.KindPrefixUnaryExpression:
			expression := node.AsPrefixUnaryExpression()
			if expression.Operator == ast.KindPlusPlusToken || expression.Operator == ast.KindMinusMinusToken {
				record(tsx.Unreparse(expression.Operand))
			}
		case ast.KindPostfixUnaryExpression:
			expression := node.AsPostfixUnaryExpression()
			if expression.Operator == ast.KindPlusPlusToken || expression.Operator == ast.KindMinusMinusToken {
				record(tsx.Unreparse(expression.Operand))
			}
		}
	})
	return reassigned
}

func exportedSsr(file, text string) ssrOption {
	return reportcontextunit.WithSyntax(func() ssrOption {
		source := parseComponentSource(file, text)
		reassigned := reassignedIdentifiers(source)
		localValues := make(map[string]ssrOption)
		statements := tsx.Statements(source.AsNode())
		for _, statement := range statements {
			if !ast.IsVariableStatement(statement) {
				continue
			}
			exported := ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
			for _, declaration := range variableDeclarations(statement) {
				if !ast.IsIdentifier(declaration.Name()) {
					continue
				}
				name := declaration.Name().Text()
				option := ssrDynamic
				if !reassigned[name] {
					option = ssrOptionFromInitializer(tsx.Unreparse(declaration.Initializer()))
				}
				if exported && name == "ssr" {
					return option
				}
				localValues[name] = option
			}
		}
		for _, statement := range statements {
			if !ast.IsExportDeclaration(statement) || statement.ModuleSpecifier() != nil {
				continue
			}
			localName, found := svelteExportName(statement.AsExportDeclaration().ExportClause, "ssr", true)
			if !found {
				continue
			}
			if reassigned[localName] {
				return ssrDynamic
			}
			if option, ok := localValues[localName]; ok {
				return option
			}
			return ssrDynamic
		}
		return ssrUnset
	})
}

func routeModuleSsr(context *rule.Context, directory, moduleName string) ssrOption {
	memo := routeSsrByScan.InScan(context.Scan, func() *rule.Memo[string, ssrOption] { return new(rule.Memo[string, ssrOption]) })
	return memo.Get(tspath.CombinePaths(directory, moduleName), func() ssrOption {
		return exportedRouteSsr(context.FS(), directory, moduleName)
	})
}

func exportedRouteSsr(fileSystem vfs.FS, directory, moduleName string) ssrOption {
	for _, name := range []string{moduleName, moduleName + ".server"} {
		for _, extension := range []string{"ts", "js"} {
			file := tspath.CombinePaths(directory, name+"."+extension)
			text, ok := readText(fileSystem, file)
			if !ok {
				continue
			}
			if option := exportedSsr(file, text); option != ssrUnset {
				return option
			}
		}
	}
	return ssrUnset
}

// The page overrides its nearest layout, and the universal module takes priority within each pair.
func skipsServer(context *rule.Context, page *svelteKitPageInfo) (skip, known bool) {
	if option := routeModuleSsr(context, page.directory, "+page"); option != ssrUnset {
		return option == sveltekitRoutesSsrDisabled, option != ssrDynamic
	}
	for _, directory := range effectiveLayoutDirectories(context, page) {
		if option := routeModuleSsr(context, directory, "+layout"); option != ssrUnset {
			return option == sveltekitRoutesSsrDisabled, option != ssrDynamic
		}
	}
	return false, true
}

// The initial value of a `let`, inside Svelte 5's `$state(...)` when present.
func stateRune(initializer *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(initializer)
	if value != nil && ast.IsCallExpression(value) && coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression())), "$state", typeChecker) {
		return value
	}
	return nil
}

// startingValue is what a declaration starts with: its initializer, or the argument of the $state call that wraps it.
func startingValue(declaration *ast.Node, typeChecker *checker.Checker) (initial, stateCall *ast.Node) {
	initial = tsx.Unreparse(declaration.Initializer())
	stateCall = stateRune(initial, typeChecker)
	if stateCall == nil {
		return initial, nil
	}
	if arguments := tsx.Arguments(stateCall); len(arguments) != 0 {
		return tsx.Unreparse(arguments[0]), stateCall
	}
	return nil, stateCall
}

// Empty top-level component state. A const $state array is still reactive
// when mutated via push. A plain const array is not.
func stateNames(sourceFile *ast.SourceFile, typeChecker *checker.Checker) (names, arrays *jskit.Set[string], symbols map[string]*ast.Symbol) {
	names = jskit.NewSet[string]()
	arrays = jskit.NewSet[string]()
	symbols = make(map[string]*ast.Symbol)
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		flags := statement.AsVariableStatement().DeclarationList.Flags
		if flags&(ast.NodeFlagsLet|ast.NodeFlagsConst) == 0 {
			continue
		}
		for _, declaration := range variableDeclarations(statement) {
			name := declaration.Name()
			if !ast.IsIdentifier(name) || evidencefrontendseo.IsCredentialName(name.Text()) {
				continue
			}
			initial, stateCall := startingValue(declaration, typeChecker)
			runeArray := stateCall != nil && initial != nil && ast.IsArrayLiteralExpression(sharedmisc.UnwrapExpression(initial))
			if flags&ast.NodeFlagsConst != 0 && !runeArray || !startsEmpty(initial) {
				continue
			}
			symbol := typeChecker.GetSymbolAtLocation(name)
			if symbol == nil {
				continue
			}
			names.Add(name.Text())
			symbols[name.Text()] = symbol
			if runeArray {
				arrays.Add(name.Text())
			}
		}
	}
	return names, arrays, symbols
}

func onMountBody(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(node) {
		return nil
	}
	name, _ := collections.ImportedName(tsx.Unreparse(node.Expression()), typeChecker, []string{"svelte"})
	if name != "onMount" {
		return nil
	}
	return hookCallbackBody(node, typeChecker)
}

// declaresPageData reports whether the declaration takes the page's data, as `export let data` or out of $props().
func declaresPageData(statement, declaration *ast.Node, typeChecker *checker.Checker) bool {
	name := declaration.Name()
	if ast.IsIdentifier(name) {
		return name.Text() == "data" && statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsLet != 0 && isExported(declaration)
	}
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if !ast.IsObjectBindingPattern(name) || value == nil || !ast.IsCallExpression(value) {
		return false
	}
	for _, element := range name.Elements() {
		if element.PropertyName() == nil && ast.IsIdentifier(element.Name()) && element.Name().Text() == "data" &&
			coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression())), "$props", typeChecker) {
			return true
		}
	}
	return false
}

// SvelteKit passes its load result through a legacy export or a Svelte 5 props binding.
func receivesPageData(sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range variableDeclarations(statement) {
			if declaresPageData(statement, declaration, typeChecker) {
				return true
			}
		}
	}
	return false
}

func routeModuleExportsLoad(context *rule.Context, file string) bool {
	memo := loadExportsByScan.InScan(context.Scan, func() *rule.Memo[string, bool] { return new(rule.Memo[string, bool]) })
	return memo.Get(file, func() bool {
		source, ok := readText(context.FS(), file)
		if !ok {
			return false
		}
		return reportcontextunit.WithSyntax(func() bool {
			module := parseComponentSource(file, source)
			_, found := exportedLoadName(module, true, "load")
			return found
		})
	})
}

func hasRouteLoad(context *rule.Context, page *svelteKitPageInfo) bool {
	exportsLoad := func(directory, module string) bool {
		for _, name := range []string{module, module + ".server"} {
			for _, extension := range []string{"ts", "js"} {
				if routeModuleExportsLoad(context, tspath.CombinePaths(directory, name+"."+extension)) {
					return true
				}
			}
		}
		return false
	}
	if exportsLoad(page.directory, "+page") {
		return true
	}
	for _, directory := range effectiveLayoutDirectories(context, page) {
		if exportsLoad(directory, "+layout") {
			return true
		}
	}
	return false
}

func checkSvelteClientFetch(sourceFile *ast.SourceFile, page *svelteKitPageInfo, context *rule.Context) {
	typeChecker := context.Checker
	states, arrays, symbols := stateNames(sourceFile, typeChecker)
	if states.Len() == 0 {
		return
	}
	if skip, known := skipsServer(context, page); skip || !known {
		return
	}
	markup, _ := renderedComponentMarkup(context.FS(), page.component, "svelte")
	if markup == "" {
		return
	}
	// A page that renders server data can also show a live count without serving that count in its document.
	hasServerData := markupReads(markup, "svelte", "data") && receivesPageData(sourceFile, typeChecker) && hasRouteLoad(context, page)
	stateWrite := func(node *ast.Node) *evidencefrontendseo.StateWriteResult {
		write := evidencefrontendseo.ComponentWrite(node)
		if write == nil {
			return nil
		}
		target := write.Target
		if ast.IsIdentifier(target) && states.Has(target.Text()) && symbols[target.Text()] == typeChecker.GetSymbolAtLocation(target) && (!write.Append || arrays.Has(target.Text())) {
			return &evidencefrontendseo.StateWriteResult{State: target.Text(), Value: write.Value}
		}
		return nil
	}
	isFetch := func(callee *ast.Node) bool { return coresyntaxast.IsUnshadowedGlobal(callee, "fetch", typeChecker) }
	excludeSetupPopulated(states, sourceFile, stateWrite)
	if states.Len() == 0 {
		return
	}
	isRendered := func(state string) bool { return markupReads(markup, "svelte", state, hasServerData) }
	collections.WalkAll(sourceFile.AsNode(), func(node *ast.Node) {
		body := onMountBody(node, typeChecker)
		if body == nil {
			return
		}
		found := evidencefrontendseo.ContentFetch(body, stateWrite, isFetch, isRendered, typeChecker)
		if found == nil {
			return
		}
		context.Report(found.FetchCall, "svelte-client-fetched-page-content",
			"This SvelteKit page fetches the content it renders inside `onMount`, which runs only in the browser, so the server HTML that crawlers and link previews read has none of it. Fetch it in a `load` function in `+page.ts` (or `+page.server.ts`) and render it from `data`.",
			evidencefrontendseo.CLIENT_FETCH_REASON, nil)
	})
}

func CheckSvelteKitPage(sourceFile *ast.SourceFile, context *rule.Context) {
	page := svelteKitPage(context.FS(), sourceFile)
	if page == nil {
		return
	}
	checkSvelteRouteMetadata(sourceFile, page, context)
	checkSvelteClientFetch(sourceFile, page, context)
}

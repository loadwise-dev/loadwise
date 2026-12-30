package frontendseo

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Nuxt page rules, read from the script of a pages/**/*.vue (or app/pages/**/*.vue in Nuxt 4).
var (
	defaultPage       = jsre.MustCompile(`^(?:app\/)?pages\/(.+)\.vue$`, "i")
	defaultSourcePage = jsre.MustCompile(`^pages\/(.+)\.vue$`, "i")
	headCalls         = jskit.NewSet("useHead", "useHeadSafe", "useSeoMeta", "useServerHead", "useServerHeadSafe", "useServerSeoMeta", "useContentHead")
	nuxtPageHost      = jsre.MustCompile(`<NuxtPage[\s>/]`, "")
	titleComponent    = jsre.MustCompile(`<(?:Title|Head)[\s>/]`, "")
	// Modules that give every route a title from the site config.
	seoModules           = jskit.NewSet("@nuxtjs/seo", "nuxt-seo-utils", "nuxt-seo-kit", "@nuxtjs/seo-kit")
	clientPlugin         = jsre.MustCompile(`\.client\.[cm]?[jt]sx?$`, "i")
	nuxtScriptExtensions = []string{".ts", ".mts", ".cts", ".js", ".mjs", ".cjs"}
	rootAliasPrefix      = jsre.MustCompile(`^(?:~~|@@)\/`, "")
	aliasPrefix          = jsre.MustCompile(`^(?:~~|@@|~|@)\/`, "")
	sourcesByProgram     = rule.NewKey[map[string]*ast.SourceFile]("R-perf-frontend-seo.sourcesByProgram")
	siteWideHeadByScan   = rule.NewKey[map[string]bool]("R-perf-frontend-seo.siteWideHeadByScan")
)

type nuxtPageInfo struct {
	component, root, configFile, sourceDirectory string
	// The pages directory and the page's path segments under it.
	pagesDirectory string
	segments       []string
}

var (
	nuxtRegExpCharacters = jsre.MustCompile(`[.*+?^${}()|[\]\\]`, "g")
	nuxtLeadingDots      = jsre.MustCompile(`^(?:\.\/)+`, "")
	nuxtOuterSlashes     = jsre.MustCompile(`^\/+|(?<!\/)\/+$`, "g")
)

func escapeRegExp(value string) string {
	return nuxtRegExpCharacters.Replace(value, func(match *jsre.Match) string { return `\` + match.Groups[0] })
}

func nuxtRemoveMatch(*jsre.Match) string { return "" }

func normalizeRelativeSubdir(value string) string {
	cleaned := nuxtLeadingDots.Replace(system.NormalizeSlashes(jskit.Trim(value)), nuxtRemoveMatch)
	cleaned = nuxtOuterSlashes.Replace(cleaned, nuxtRemoveMatch)
	if cleaned == "" || slices.Contains(strings.Split(cleaned, "/"), "..") {
		return ""
	}
	return cleaned
}

var nuxtPagePatterns = rule.NewKey[*rule.Memo[string, *jsre.Regexp]]("frontendseo.nuxtPagePatterns")

func configuredPagePattern(scan *rule.Scan, directory string) *jsre.Regexp {
	patterns := nuxtPagePatterns.InScan(scan, func() *rule.Memo[string, *jsre.Regexp] {
		return &rule.Memo[string, *jsre.Regexp]{}
	})
	return patterns.Get(directory, func() *jsre.Regexp {
		return jsre.MustCompile("^"+escapeRegExp(directory)+`/(.+)\.vue$`, "i")
	})
}

func nuxtPage(context *rule.Context, sourceFile *ast.SourceFile) *nuxtPageInfo {
	page := scriptComponent(context.FS(), sourceFile, ".vue")
	if page == nil {
		return nil
	}
	root, _ := packageRootOf(context.FS(), page.component)
	if root == "" || !packageDependsOn(context.FS(), page.component, "nuxt") {
		return nil
	}
	configFile := nuxtConfigFile(context, root)
	sourceDirectory, valid := configuredSourceDirectory(context, root, configFile)
	if !valid {
		return nil
	}
	configuredPages, valid := configuredDirectoryOption(context, configFile, "pages")
	if !valid {
		return nil
	}
	relativeTarget, pattern := page.scoped, defaultPage
	if sourceDirectory != "" {
		relativeTarget = system.NormalizeSlashes(system.RelativePosix(sourceDirectory, page.component))
		pattern = defaultSourcePage
	}
	if configuredPages != "" {
		pattern = configuredPagePattern(context.Scan, configuredPages)
	}
	match := pattern.Exec(relativeTarget)
	if match == nil {
		return nil
	}
	segments := strings.Split(match.Groups[1], "/")
	pagesDirectory := jskit.Slice(page.component, 0, jskit.Length(page.component)-jskit.Length(match.Groups[1])-len(".vue")-1)
	return &nuxtPageInfo{page.component, root, configFile, sourceDirectory, pagesDirectory, segments}
}

// A missing option uses the default. An unknown value makes the directory indeterminate.
type nuxtDirectoryOption struct {
	directory string
	valid     bool
}

func configuredSourceDirectory(context *rule.Context, root, configFile string) (string, bool) {
	if configFile == "" {
		return "", true
	}
	result := nuxtConfigValue(context, configFile, func(config *ast.Node, sourceFile *ast.SourceFile) nuxtDirectoryOption {
		value, unknown := propertyExpression(config, "srcDir", sourceFile)
		if unknown {
			return nuxtDirectoryOption{}
		}
		if value == nil {
			return nuxtDirectoryOption{valid: true}
		}
		if !ast.IsStringLiteralLike(value) {
			return nuxtDirectoryOption{}
		}
		directory := tspath.ResolvePath(root, value.Text())
		if !system.IsPathInsideOrEqual(root, directory) {
			return nuxtDirectoryOption{}
		}
		return nuxtDirectoryOption{directory, true}
	})
	return result.directory, result.valid
}

func configuredDirectoryOption(context *rule.Context, configFile, key string) (string, bool) {
	if configFile == "" {
		return "", true
	}
	result := nuxtConfigValue(context, configFile, func(config *ast.Node, sourceFile *ast.SourceFile) nuxtDirectoryOption {
		literal, unknown := envOverrideExpression(config, []string{"dir", key}, sourceFile)
		if unknown {
			return nuxtDirectoryOption{}
		}
		if literal == nil {
			return nuxtDirectoryOption{valid: true}
		}
		if !ast.IsStringLiteralLike(literal) {
			return nuxtDirectoryOption{}
		}
		directory := normalizeRelativeSubdir(literal.Text())
		return nuxtDirectoryOption{directory, directory != ""}
	})
	return result.directory, result.valid
}

func importedDefaultModule(name string, sourceFile *ast.SourceFile) (string, bool) {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteralLike(statement.ModuleSpecifier()) {
			continue
		}
		clause := statement.ImportClause()
		if clause == nil || clause.IsTypeOnly() {
			continue
		}
		if clause.Name() != nil && clause.Name().Text() == name {
			return statement.ModuleSpecifier().Text(), true
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, entry := range bindings.Elements() {
			if !entry.IsTypeOnly() && entry.Name().Text() == name && entry.PropertyName() != nil && entry.PropertyName().Text() == "default" {
				return statement.ModuleSpecifier().Text(), true
			}
		}
	}
	return "", false
}

func configuredSeoModule(config *ast.Node, sourceFile *ast.SourceFile) bool {
	modules, unknown := envOverrideExpression(config, []string{"modules"}, sourceFile)
	if unknown || modules == nil || !ast.IsArrayLiteralExpression(modules) {
		return false
	}
	for _, entry := range modules.Elements() {
		name := sharedmisc.UnwrapExpression(entry)
		if ast.IsArrayLiteralExpression(name) {
			if len(name.Elements()) == 0 {
				continue
			}
			name = sharedmisc.UnwrapExpression(name.Elements()[0])
		}
		if name == nil {
			continue
		}
		if ast.IsStringLiteralLike(name) && seoModules.Has(name.Text()) {
			return true
		}
		if ast.IsIdentifier(name) {
			if imported, ok := importedDefaultModule(name.Text(), sourceFile); ok && seoModules.Has(imported) {
				return true
			}
		}
	}
	return false
}

func configWritesTitle(context *rule.Context, configFile string) bool {
	return nuxtConfigValue(context, configFile, func(config *ast.Node, sourceFile *ast.SourceFile) bool {
		app, unknown := envOverrideExpression(config, []string{"app"}, sourceFile)
		// A mutated app object cannot be proven titleless, so do not report a missing title for it.
		if unknown {
			return true
		}
		if app != nil {
			if head := propertyValue(app, "head"); head != nil && canWriteTitle(head, nil) {
				return true
			}
		}
		return configuredSeoModule(config, sourceFile)
	})
}

var nuxtLayoutName = jsre.MustCompile(`^[\w-]+$`, "")

func selectedLayout(sourceFile *ast.SourceFile, typeChecker *checker.Checker) string {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		call := tsx.Unreparse(statement.Expression())
		if !ast.IsCallExpression(call) {
			continue
		}
		options := sharedmisc.UnwrapExpression(astkit.Argument(call, 0))
		if options == nil || !isNuxtGlobal(call.Expression(), typeChecker, "definePageMeta") {
			continue
		}
		layout := propertyValue(options, "layout")
		if layout == nil {
			continue
		}
		if ast.IsStringLiteralLike(layout) && nuxtLayoutName.Test(layout.Text()) {
			return layout.Text()
		}
		if layout.Kind == ast.KindFalseKeyword {
			return ""
		}
	}
	return "default"
}

func folderFiles(fileSystem vfs.FS, folder string) []string {
	entries := fileSystem.GetAccessibleEntries(folder)
	names := slices.Concat(entries.Files, entries.Directories)
	jskit.SortStrings(names)
	for index, name := range names {
		names[index] = tspath.CombinePaths(folder, name)
	}
	return names
}

func stripScriptExtension(filePath string) string {
	name := tspath.GetBaseFileName(filePath)
	if dot := strings.LastIndexByte(name, '.'); dot > 0 && slices.Contains(nuxtScriptExtensions, jskit.ToLowerCase(name[dot:])) {
		return filePath[:len(filePath)-len(name[dot:])]
	}
	return filePath
}

func pluginRootsForSource(src, root string, sourceRoots []string) []string {
	if rootAliasPrefix.Test(jskit.Trim(src)) {
		return []string{root}
	}
	return sourceRoots
}

var nuxtLeadingSlashes = jsre.MustCompile(`^\/+`, "")

func normalizedPluginSource(src string) string {
	normalized := aliasPrefix.Replace(system.NormalizeSlashes(jskit.Trim(src)), nuxtRemoveMatch)
	normalized = nuxtLeadingDots.Replace(normalized, nuxtRemoveMatch)
	return nuxtLeadingSlashes.Replace(normalized, nuxtRemoveMatch)
}

func resolvePluginCandidates(src, root string, sourceRoots []string) []string {
	normalized := normalizedPluginSource(src)
	if normalized == "" {
		return nil
	}
	var candidates []string
	for _, base := range pluginRootsForSource(src, root, sourceRoots) {
		candidates = append(candidates, stripScriptExtension(tspath.ResolvePath(base, normalized)))
	}
	return candidates
}

func resolvePluginFiles(fileSystem vfs.FS, src, root string, sourceRoots []string) []string {
	normalized := normalizedPluginSource(src)
	if normalized == "" {
		return nil
	}
	hasExtension := stripScriptExtension(normalized) != normalized
	var files []string
	for _, base := range pluginRootsForSource(src, root, sourceRoots) {
		candidate := tspath.ResolvePath(base, normalized)
		if hasExtension {
			files = append(files, candidate)
			continue
		}
		for _, extension := range nuxtScriptExtensions {
			if file := candidate + extension; fileSystem.FileExists(file) || fileSystem.DirectoryExists(file) {
				files = append(files, file)
			}
		}
	}
	return files
}

func configuredPlugins(context *rule.Context, configFile, root string, roots []string) (*jskit.Set[string], []string) {
	clientOnly, nonClient := jskit.NewSet[string](), jskit.NewSet[string]()
	var registered []string
	nuxtConfigValue(context, configFile, func(config *ast.Node, sourceFile *ast.SourceFile) struct{} {
		plugins, unknown := propertyExpression(config, "plugins", sourceFile)
		if unknown || plugins == nil || !ast.IsArrayLiteralExpression(plugins) {
			return struct{}{}
		}
		for _, element := range plugins.Elements() {
			value := sharedmisc.UnwrapExpression(element)
			if value == nil {
				continue
			}
			srcNode := value
			isClient := false
			if ast.IsObjectLiteralExpression(value) {
				srcNode = propertyValue(value, "src")
				if srcNode == nil || !ast.IsStringLiteralLike(srcNode) {
					continue
				}
				modeNode := propertyValue(value, "mode")
				isClient = modeNode != nil && ast.IsStringLiteralLike(modeNode) && modeNode.Text() == "client"
			} else if !ast.IsStringLiteralLike(value) {
				continue
			}
			target := nonClient
			if isClient {
				target = clientOnly
			}
			for _, resolved := range resolvePluginCandidates(srcNode.Text(), root, roots) {
				target.Add(resolved)
			}
			if !isClient {
				registered = append(registered, resolvePluginFiles(context.FS(), srcNode.Text(), root, roots)...)
			}
		}
		return struct{}{}
	})
	for _, active := range nonClient.Values() {
		clientOnly.Delete(active)
	}
	return clientOnly, registered
}

// Pages of one package that select the same layout share the answer, so a scan works it out once per program.
func setsHeadSiteWide(page *nuxtPageInfo, layout string, context *rule.Context) bool {
	byProgram := siteWideHeadByScan.InProgram(context.Program, func() map[string]bool { return make(map[string]bool) })
	key := page.root + "\x00" + layout
	if known, ok := byProgram[key]; ok {
		return known
	}
	answer := shellsSetHead(page, layout, context)
	byProgram[key] = answer
	return answer
}

// The app shell and server/shared plugins apply globally. Layouts contribute only when the page selects them.
func shellsSetHead(page *nuxtPageInfo, layout string, context *rule.Context) bool {
	if configWritesTitle(context, page.configFile) {
		return true
	}
	pluginsDir, pluginsValid := configuredDirectoryOption(context, page.configFile, "plugins")
	layoutsDir, layoutsValid := configuredDirectoryOption(context, page.configFile, "layouts")
	if !pluginsValid || layout != "" && !layoutsValid {
		return true
	}
	if pluginsDir == "" {
		pluginsDir = "plugins"
	}
	if layoutsDir == "" {
		layoutsDir = "layouts"
	}
	roots := []string{page.root, tspath.CombinePaths(page.root, "app")}
	if page.sourceDirectory != "" {
		roots = []string{page.sourceDirectory}
	}
	clientOnly, registered := configuredPlugins(context, page.configFile, page.root, roots)
	var pluginFiles []string
	for _, directory := range roots {
		pluginFiles = append(pluginFiles, folderFiles(context.FS(), tspath.ResolvePath(directory, pluginsDir))...)
	}
	uniquePluginFiles := jskit.NewSet[string]()
	for _, file := range append(pluginFiles, registered...) {
		if clientPlugin.Test(file) {
			continue
		}
		resolved := tspath.ResolvePath(context.Scan.CurrentDirectory, file)
		if !clientOnly.Has(stripScriptExtension(resolved)) {
			uniquePluginFiles.Add(resolved)
		}
	}
	var files []string
	for _, directory := range roots {
		files = append(files, tspath.CombinePaths(directory, "app.vue"))
		if layout != "" {
			files = append(files, tspath.ResolvePath(directory, layoutsDir, layout+".vue"))
		}
	}
	if page.sourceDirectory != "" {
		files = append(files, tspath.CombinePaths(page.sourceDirectory, "app", "app.vue"))
	}
	files = append(files, uniquePluginFiles.Values()...)
	for _, file := range files {
		if writesHead(file, context) {
			return true
		}
	}
	return false
}

func programSource(file string, program *rule.Program) *ast.SourceFile {
	sources := sourcesByProgram.InProgram(program, func() map[string]*ast.SourceFile {
		candidates := program.TS.GetSourceFiles()
		byPath := make(map[string]*ast.SourceFile, len(candidates))
		for _, source := range candidates {
			fileName, ok := sharedmisc.ComponentOfScript(source.FileName())
			if !ok {
				fileName = source.FileName()
			}
			byPath[tspath.ResolvePath(program.Scan.CurrentDirectory, fileName)] = source
		}
		return byPath
	})
	return sources[tspath.ResolvePath(program.Scan.CurrentDirectory, file)]
}

func writesHead(file string, context *rule.Context) bool {
	vue := strings.HasSuffix(file, ".vue")
	if vue {
		outcome := componentMarkupOutcome(context.FS(), file)
		if outcome.status == "unreadable" {
			return true
		}
		if outcome.status == "ok" && (titleComponent.Test(outcome.markup) || rendersHeadComponent(outcome.markup)) {
			return true
		}
	}
	if source := programSource(file, context.Program); source != nil {
		return setsPageTitle(source, context.Checker)
	}
	// A targeted scan may omit the shell's script. Parse syntax to avoid matching comments or titleless calls.
	outcome := readTextOutcome(context.FS(), file)
	if outcome.status != "ok" {
		return outcome.status == "unreadable"
	}
	script := &sharedmisc.ExtractedScript{Text: outcome.text}
	if vue {
		var err error
		script, err = sharedmisc.ExtractComponentScript(file, outcome.text)
		if err != nil {
			return true
		}
		if script == nil {
			return false
		}
	}
	return reportcontextunit.WithSyntax(func() bool {
		parsed := parseComponentSource(file+script.Extension, script.Text)
		return setsPageTitleSyntax(parsed)
	})
}

// pages/shop.vue renders pages/shop/item.vue inside its <NuxtPage>, so a title it sets covers the child.
func parentPageWritesHead(page *nuxtPageInfo, context *rule.Context) bool {
	for index := 1; index < len(page.segments); index++ {
		if writesHead(tspath.ResolvePath(page.pagesDirectory, page.segments[:index]...)+".vue", context) {
			return true
		}
	}
	return false
}

var nuxtTitlePlaceholder = jsre.MustCompile(`%(?:s|separator)\b`, "gi")

func isNonEmptyTitleValue(value *ast.Node, typeChecker *checker.Checker, template bool) bool {
	unwrapped := sharedmisc.UnwrapExpression(value)
	if unwrapped == nil || ast.IsVoidExpression(unwrapped) || unwrapped.Kind == ast.KindNullKeyword {
		return false
	}
	if typeChecker != nil && coresyntaxast.IsUnshadowedGlobal(unwrapped, "undefined", typeChecker) {
		return false
	}
	if typeChecker == nil && ast.IsIdentifier(unwrapped) && unwrapped.Text() == "undefined" {
		return false
	}
	if ast.IsStringLiteralLike(unwrapped) {
		text := unwrapped.Text()
		if template {
			text = nuxtTitlePlaceholder.Replace(text, nuxtRemoveMatch)
		}
		if jskit.Trim(text) == "" {
			return false
		}
	}
	return true
}

func canWriteTitle(options *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(options)
	if value == nil {
		return false
	}
	if !ast.IsObjectLiteralExpression(value) {
		return isNonEmptyTitleValue(value, typeChecker, false)
	}
	for _, property := range value.Properties() {
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known {
			return true
		}
		if name != "title" && name != "titleTemplate" {
			continue
		}
		if !ast.IsPropertyAssignment(property) || isNonEmptyTitleValue(tsx.Unreparse(property.Initializer()), typeChecker, name == "titleTemplate") {
			return true
		}
	}
	return false
}

// unvisitedLocalFunction is the file's own function that the call names, unless its body was already visited.
func unvisitedLocalFunction(call *ast.Node, localFunctions map[string]*ast.Node, visitedFunctions map[string]bool) (string, *ast.Node) {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if callee == nil || !ast.IsIdentifier(callee) || visitedFunctions[callee.Text()] {
		return "", nil
	}
	return callee.Text(), localFunctions[callee.Text()]
}

func executableTitleCalls(sourceFile *ast.SourceFile, matchesHeadCall func(*ast.Node) bool) bool {
	localFunctions := make(map[string]*ast.Node)
	statements := tsx.Statements(sourceFile.AsNode())
	for _, statement := range statements {
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && statement.Body() != nil {
			localFunctions[statement.Name().Text()] = statement.Body()
			continue
		}
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
			if ast.IsIdentifier(declaration.Name()) && initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) && initializer.Body() != nil {
				localFunctions[declaration.Name().Text()] = tsx.Unreparse(initializer.Body())
			}
		}
	}
	visitedFunctions := make(map[string]bool)
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		// A head call inside any callback runs when that callback runs, not during setup, so it is not a page title.
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsIfStatement(node) && sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression())).Kind == ast.KindFalseKeyword {
			alternative := node.AsIfStatement().ElseStatement
			return alternative != nil && visit(alternative)
		}
		if ast.IsCallExpression(node) {
			if matchesHeadCall(node) {
				return true
			}
			if name, body := unvisitedLocalFunction(node, localFunctions, visitedFunctions); body != nil {
				visitedFunctions[name] = true
				if visit(body) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return slices.ContainsFunc(statements, visit)
}

func setsPageTitleSyntax(sourceFile *ast.SourceFile) bool {
	return executableTitleCalls(sourceFile, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
		return callee != nil && ast.IsIdentifier(callee) && headCalls.Has(callee.Text()) && canWriteTitle(astkit.Argument(node, 0), nil)
	})
}

// definePageMeta({ title }) is route data. It only affects the document once a shell renders it.
func setsPageTitle(sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	return executableTitleCalls(sourceFile, func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		expression := tsx.Unreparse(node.Expression())
		callee := sharedmisc.UnwrapExpression(expression)
		if !ast.IsIdentifier(callee) {
			return false
		}
		headCall, ok := collections.ImportedName(expression, typeChecker, nuxtModules)
		if !ok {
			headCall = callee.Text()
		}
		return headCalls.Has(headCall) && isNuxtGlobal(expression, typeChecker, headCall) && canWriteTitle(astkit.Argument(node, 0), typeChecker)
	})
}

var nuxtPageHostSuffix = jsre.MustCompile(`^[A-Za-z0-9_]`, "")

func nuxtPageHostEnd(markup string, start int) int {
	const closing = "</NuxtPage"
	if strings.HasPrefix(markup[start:], closing) {
		rest := jskit.TrimStart(markup[start+len(closing):])
		if strings.HasPrefix(rest, ">") {
			return len(markup) - len(rest) + 1
		}
		return -1
	}
	const opening = "<NuxtPage"
	if !strings.HasPrefix(markup[start:], opening) {
		return -1
	}
	after := start + len(opening)
	if after < len(markup) && nuxtPageHostSuffix.Test(markup[after:after+1]) {
		return -1
	}
	end := strings.IndexByte(markup[after:], '>')
	if end == -1 {
		return -1
	}
	return after + end + 1
}

func onlyHostsNestedPages(markup string) bool {
	if !nuxtPageHost.Test(markup) {
		return false
	}
	withoutHosts := stripMarkupRanges(markup, func(start int) int { return nuxtPageHostEnd(markup, start) })
	return jskit.Trim(stripHtmlTags(withoutHosts)) == ""
}

func checkNuxtRouteMetadata(sourceFile *ast.SourceFile, page *nuxtPageInfo, context *rule.Context) {
	markup, _ := componentMarkup(context.FS(), page.component)
	// A page that only hosts <NuxtPage> hands the route to its child pages.
	if jskit.Trim(markup) == "" || onlyHostsNestedPages(markup) || titleComponent.Test(markup) || rendersHeadComponent(markup) {
		return
	}
	if setsPageTitle(sourceFile, context.Checker) || parentPageWritesHead(page, context) || setsHeadSiteWide(page, selectedLayout(sourceFile, context.Checker), context) {
		return
	}
	if node := firstScriptStatement(sourceFile); node != nil {
		context.Report(node, "nuxt-missing-route-metadata",
			"This Nuxt page sets no title, and neither `app.vue`, a layout, a plugin nor `nuxt.config` sets one for every page, so the route is served without a <title> and search results fall back to text the search engine picks. Call `useSeoMeta({ title: '…', description: '…' })` here, or set `app.head.titleTemplate` in `nuxt.config`.",
			"", nil)
	}
}

type nuxtRefKind string

const (
	nuxtValueRef nuxtRefKind = "value"
	nuxtArrayRef nuxtRefKind = "array"
)

// ref(...) or shallowRef(...) from Vue, imported or auto-imported, that starts without content, such as ref([]).
// ref(await $fetch(url)) already renders its content on the server.
func emptyRefKind(expression *ast.Node, typeChecker *checker.Checker) nuxtRefKind {
	call := sharedmisc.UnwrapExpression(expression)
	if call == nil || !ast.IsCallExpression(call) || !startsEmpty(astkit.Argument(call, 0)) {
		return ""
	}
	callee := tsx.Unreparse(call.Expression())
	isRef := collections.IsVueImport(callee, typeChecker, "ref") || isNuxtGlobal(callee, typeChecker, "ref")
	first := sharedmisc.UnwrapExpression(astkit.Argument(call, 0))
	if isRef && first != nil && ast.IsArrayLiteralExpression(first) {
		return nuxtArrayRef
	}
	if isRef || collections.IsVueImport(callee, typeChecker, "shallowRef") || isNuxtGlobal(callee, typeChecker, "shallowRef") {
		return nuxtValueRef
	}
	return ""
}

// Top-level const items = ref([]) names of the page script.
func refNames(sourceFile *ast.SourceFile, typeChecker *checker.Checker) (*jskit.Map[string, nuxtRefKind], map[string]*ast.Symbol) {
	refs := jskit.NewMap[string, nuxtRefKind]()
	symbols := make(map[string]*ast.Symbol)
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			name := declaration.Name()
			if !ast.IsIdentifier(name) || evidencefrontendseo.IsCredentialName(name.Text()) {
				continue
			}
			kind := emptyRefKind(tsx.Unreparse(declaration.Initializer()), typeChecker)
			if kind == "" {
				continue
			}
			if symbol := typeChecker.GetSymbolAtLocation(name); symbol != nil {
				refs.Set(name.Text(), kind)
				symbols[name.Text()] = symbol
			}
		}
	}
	return refs, symbols
}

func onMountedBody(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(node) {
		return nil
	}
	callee := tsx.Unreparse(node.Expression())
	if !collections.IsVueImport(callee, typeChecker, "onMounted") && !isNuxtGlobal(callee, typeChecker, "onMounted") {
		return nil
	}
	return hookCallbackBody(node, typeChecker)
}

func checkNuxtClientFetch(sourceFile *ast.SourceFile, page *nuxtPageInfo, context *rule.Context) {
	typeChecker := context.Checker
	refKinds, symbols := refNames(sourceFile, typeChecker)
	refs := jskit.NewSet(refKinds.Keys()...)
	// Report only when server rendering is known to be on: an unknown SSR setting cannot prove the content is
	// client-only, so it must not silence or produce this finding.
	if refs.Len() == 0 {
		return
	}
	if disabled, unknown := configDisablesSsr(context, page.configFile, nil); disabled || unknown {
		return
	}
	markup, _ := renderedComponentMarkup(context.FS(), page.component, "vue")
	if markup == "" {
		return
	}
	route := leafPageRoute(context.FS(), page.pagesDirectory, page.segments, sourceFile, typeChecker)
	if route != "" && routeDisablesServerRendering(context, page.configFile, route, sourceFile, typeChecker) {
		return
	}
	refWrite := func(node *ast.Node) *evidencefrontendseo.StateWriteResult {
		write := evidencefrontendseo.ComponentWrite(node)
		if write == nil {
			return nil
		}
		target := write.Target
		if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "value" {
			return nil
		}
		owner := sharedmisc.UnwrapExpression(tsx.Unreparse(target.Expression()))
		if !ast.IsIdentifier(owner) || !refs.Has(owner.Text()) || symbols[owner.Text()] != typeChecker.GetSymbolAtLocation(owner) {
			return nil
		}
		if kind, _ := refKinds.Get(owner.Text()); write.Append && kind != nuxtArrayRef {
			return nil
		}
		return &evidencefrontendseo.StateWriteResult{State: owner.Text(), Value: write.Value}
	}
	isFetch := func(callee *ast.Node) bool {
		return coresyntaxast.IsUnshadowedGlobal(callee, "fetch", typeChecker) || isNuxtGlobal(callee, typeChecker, "$fetch")
	}
	excludeSetupPopulated(refs, sourceFile, refWrite)
	if refs.Len() == 0 {
		return
	}
	forEachClientFetch(clientFetchScan{
		sourceFile: sourceFile,
		mountBody:  func(call *ast.Node) *ast.Node { return onMountedBody(call, typeChecker) },
		stateWrite: refWrite,
		isFetch:    isFetch,
		isRendered: func(state string) bool { return markupReads(markup, "vue", state) },
		checker:    typeChecker,
		visit: func(found *evidencefrontendseo.ClientFetch) {
			context.Report(found.FetchCall, "nuxt-client-fetched-page-content",
				"This Nuxt page fetches the content it renders inside `onMounted`, which runs only in the browser, so the server HTML that crawlers and link previews read has none of it. Load it with `useFetch` or `useAsyncData` in the page setup instead, which fetch on the server and hand the data to the client.",
				evidencefrontendseo.CLIENT_FETCH_REASON, nil)
		},
	})
}

// CheckNuxtPage is checkNuxtPage.
func CheckNuxtPage(sourceFile *ast.SourceFile, context *rule.Context) {
	page := nuxtPage(context, sourceFile)
	if page == nil || frontendlifecycle.HasPrivateSegment(page.segments) || frontendlifecycle.InPrivatePackage(context.FS(), page.component) {
		return
	}
	checkNuxtRouteMetadata(sourceFile, page, context)
	checkNuxtClientFetch(sourceFile, page, context)
}

// Another Nuxt rule may only know the project root, so it resolves the active config itself.
func nuxtSsrDisabled(context *rule.Context, root string, segments []string) bool {
	disabled, unknown := configDisablesSsr(context, nuxtConfigFile(context, root), segments)
	return disabled && !unknown
}

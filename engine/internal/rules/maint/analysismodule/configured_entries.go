package analysismodule

import (
	"maps"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type configImport struct {
	name     *ast.Node
	exported string
	shadows  map[*ast.Node]bool
}

type configImports map[string]configImport

func configuredSourcePaths(source *ast.SourceFile, name string, electron bool, rendererPage func(string)) []string {
	if namedWebpackConfig(name) {
		config := defaultConfigValue(source)
		if config != nil && ast.IsArrowFunction(config) {
			config = architecture.ResolvedPath(outerExpression(config.Body()))
		}
		fields := configFields(config)
		if context := fields["context"]; context != nil && (!ast.IsIdentifier(context) || context.Text() != "__dirname") {
			return nil
		}
		if entry := fields["entry"]; entry != nil && (!ast.IsObjectLiteralExpression(entry) || configFields(entry) != nil) {
			return stringsOf(entry, entryImports(source).pathCall)
		}
		return nil
	}
	if strings.HasPrefix(name, "webpack.") && (strings.Contains(source.Text(), "entry") || strings.Contains(source.Text(), "loader") || strings.Contains(source.Text(), "alias")) {
		return webpackSourcePaths(source)
	}
	if strings.HasPrefix(name, "tsdown.config.") {
		return tsdownEntries(source)
	}
	if strings.HasPrefix(name, "vitest.config.") {
		options := exportedConfigOptions(source, "vitest/config")
		if options == nil {
			options = defaultConfigValue(source)
		}
		fields := configFields(options)
		test := configFields(fields["test"])
		environment := test["environment"]
		if fields["root"] == nil && test["root"] == nil && environment != nil && ast.IsStringLiteralLike(environment) &&
			strings.HasPrefix(environment.Text(), "./") && sourcePath.Test(environment.Text()) && !containsSegment(environment.Text(), "..") {
			return []string{environment.Text()}
		}
	}
	if name == "gulpfile.js" {
		return gulpEntries(source)
	}
	if electron || strings.HasPrefix(name, "vite.config.") &&
		(strings.Contains(source.Text(), "vite-plugin-pwa") || strings.Contains(source.Text(), "laravel-vite-plugin") ||
			strings.Contains(source.Text(), "alias") && strings.Contains(source.Text(), "fileURLToPath")) {
		return viteSourcePaths(source, electron, rendererPage)
	}
	return nil
}

func namedWebpackConfig(name string) bool {
	return strings.HasPrefix(name, "webpack.config.") && strings.Count(name, ".") == 3
}

func defaultConfigValue(source *ast.SourceFile) *ast.Node {
	for _, statement := range source.Statements.Nodes {
		if ast.IsExportAssignment(statement) && !statement.AsExportAssignment().IsExportEquals {
			return architecture.ResolvedPath(outerExpression(statement.Expression()))
		}
		if ast.IsFunctionDeclaration(statement) && tsx.HasModifier(statement, ast.KindDefaultKeyword) {
			return statement
		}
	}
	return nil
}

func exportedConfigOptions(source *ast.SourceFile, module string) *ast.Node {
	factory := nodeImport(source, module, "defineConfig", false)
	call := defaultConfigValue(source)
	if factory == nil || call == nil || !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 ||
		!ast.IsIdentifier(call.Expression()) || call.Expression().Text() != factory.Text() {
		return nil
	}
	return outerExpression(tsx.Arguments(call)[0])
}

func starlightEntries(source *ast.SourceFile) []string {
	plugin := nodeImport(source, "@astrojs/starlight", "", false)
	if plugin == nil {
		return nil
	}
	fields := configFields(exportedConfigOptions(source, "astro/config"))
	list := fields["integrations"]
	if fields["root"] != nil || list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	var entries []string
	for _, call := range list.Elements() {
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) ||
			call.Expression().Text() != plugin.Text() || len(tsx.Arguments(call)) != 1 {
			continue
		}
		options := configFields(outerExpression(tsx.Arguments(call)[0]))
		if route := options["routeMiddleware"]; route != nil && ast.IsStringLiteralLike(route) &&
			strings.HasPrefix(route.Text(), "./") && sourcePath.Test(route.Text()) && !containsSegment(route.Text(), "..") {
			entries = append(entries, route.Text())
		}
	}
	return entries
}

func cozyTargetOptions(source *ast.SourceFile) map[string]*ast.Node {
	factory := nodeImport(source, "rsbuild-config-cozy-app", "getRsbuildConfig", false)
	options := exportedConfigOptions(source, "@rsbuild/core")
	if factory == nil || options == nil {
		return nil
	}
	call := architecture.ResolvedPath(options)
	merge := nodeImport(source, "@rsbuild/core", "mergeRsbuildConfig", false)
	if merge != nil && ast.IsCallExpression(call) && ast.IsIdentifier(call.Expression()) && call.Expression().Text() == merge.Text() {
		args := tsx.Arguments(call)
		if len(args) != 2 {
			return nil
		}
		extra := configFields(args[1])
		if extra == nil || extra["environments"] != nil || extra["root"] != nil {
			return nil
		}
		if fields := configFields(extra["source"]); extra["source"] != nil && (fields == nil || fields["entry"] != nil) {
			return nil
		}
		call = architecture.ResolvedPath(args[0])
	}
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != factory.Text() || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	fields := configFields(tsx.Arguments(call)[0])
	if fields["root"] != nil || fields["source"] != nil || fields["environments"] != nil {
		return nil
	}
	return fields
}

func cozyManifestEntries(options map[string]*ast.Node, manifest jsonObject) []string {
	enabled := func(key string) bool {
		return options[key] != nil && options[key].Kind == ast.KindTrueKeyword
	}
	var entries []string
	if services, ok := asJSONObject(valueOf(manifest, "services")); ok && enabled("hasServices") {
		for _, raw := range objectValues(services) {
			service, ok := asJSONObject(raw)
			if !ok || valueOf(service, "type") != "node" {
				continue
			}
			file, _ := valueOf(service, "file").(string)
			if strings.HasPrefix(file, "services/") && sourcePath.Test(file) && !containsSegment(file, "..") {
				entries = append(entries, "src/targets/"+file)
			}
		}
	}
	if routes, ok := asJSONObject(valueOf(manifest, "routes")); ok && enabled("hasIntents") {
		route, ok := asJSONObject(valueOf(routes, "/intents"))
		if ok && valueOf(route, "folder") == "/intents" && valueOf(route, "index") == "index.html" {
			entries = append(entries, "src/targets/intents/index.jsx")
		}
	}
	return entries
}

func usesDefaultPreload(source *ast.SourceFile) bool {
	preload := configFields(configFields(exportedConfigOptions(source, "electron-vite"))["preload"])
	if preload == nil || preload["root"] != nil {
		return false
	}
	if preload["build"] == nil {
		return true
	}
	build := configFields(preload["build"])
	return build != nil && build["lib"] == nil && build["rollupOptions"] == nil && build["rolldownOptions"] == nil
}

// Don't guess among competing default entries when more than one source exists.
func defaultPreload(directory string, known func(string) bool) string {
	candidate := ""
	for _, extension := range []string{".js", ".ts", ".mjs", ".cjs"} {
		file := path.Join(directory, "src/preload/index"+extension)
		if known(file) {
			if candidate != "" {
				return ""
			}
			candidate = file
		}
	}
	return candidate
}

func viteSourcePaths(source *ast.SourceFile, electron bool, rendererPage func(string)) []string {
	imports := entryImports(source)
	var paths []string
	for _, config := range imports.configRoots(defaultConfigValue(source)) {
		fields := configFields(config)
		if !electron {
			if fields["root"] == nil {
				paths = append(paths, imports.pluginPaths(fields["plugins"])...)
				paths = append(paths, imports.viteBuiltinAliases(configFields(fields["resolve"])["alias"])...)
			}
			continue
		}
		for _, target := range []string{"main", "preload", "renderer"} {
			options := configFields(fields[target])
			build := configFields(options["build"])
			input := configFields(build["rollupOptions"])["input"]
			if input == nil || (ast.IsObjectLiteralExpression(input) && configFields(input) == nil) {
				continue
			}
			entries := stringsOf(input, imports.pathCall)
			paths = append(paths, entries...)
			if target != "renderer" || options["root"] != nil || fields["root"] != nil {
				continue
			}
			for _, entry := range entries {
				rendererPage(entry)
			}
		}
	}
	return paths
}

// Dependencies can import Node builtins without an import in the scanned app.
// Only count local replacements resolved relative to this config's own URL.
func (imports configImports) viteBuiltinAliases(aliases *ast.Node) []string {
	if aliases == nil {
		return nil
	}
	var paths []string
	for module, call := range objectFields(architecture.ResolvedPath(aliases), true) {
		if !analysis.IsNodeBuiltin(module) || !ast.IsCallExpression(call) || !imports.matches(call.Expression(), "resolve") {
			continue
		}
		args := tsx.Arguments(call)
		if len(args) != 2 || !ast.IsStringLiteralLike(args[1]) {
			continue
		}
		target := args[1].Text()
		if !sourcePath.Test(target) || containsSegment(target, "..") || containsSegment(target, "node_modules") {
			continue
		}
		base := architecture.ResolvedPath(outerExpression(args[0]))
		file := imports.singleArgument(base, "dirname")
		if url := imports.singleArgument(file, "fileURLToPath"); url != nil && maintanalysis.IsImportMetaUrl(url) {
			paths = append(paths, target)
		}
	}
	return paths
}

func (imports configImports) singleArgument(call *ast.Node, name string) *ast.Node {
	if call == nil || !ast.IsCallExpression(call) || !imports.matches(call.Expression(), name) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	return tsx.Arguments(call)[0]
}

// Follow the exported value through defineConfig and local factory returns.
// Visiting every object in the file would count retired or shadow configs.
func (imports configImports) configRoots(exported *ast.Node) []*ast.Node {
	var roots []*ast.Node
	visited := map[*ast.Node]bool{}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if node == nil || visited[node] {
			return
		}
		visited[node] = true
		node = architecture.ResolvedPath(outerExpression(node))
		switch {
		case ast.IsObjectLiteralExpression(node):
			roots = append(roots, node)
		case ast.IsCallExpression(node):
			callee := node.Expression()
			if imports.matches(callee, "defineConfig") && len(tsx.Arguments(node)) == 1 {
				visit(tsx.Arguments(node)[0])
			} else if imports.matches(callee, "factory") {
				visit(imports[callee.Text()].name.Parent)
			}
		case ast.IsFunctionDeclaration(node), ast.IsArrowFunction(node), ast.IsFunctionExpression(node):
			if body := node.Body(); body != nil && ast.IsBlock(body) {
				ast.ForEachReturnStatement(body, func(statement *ast.Node) bool {
					visit(statement.Expression())
					return false
				})
			} else {
				visit(body)
			}
		}
	}
	visit(exported)
	return roots
}

func (imports configImports) pathCall(call *ast.Node) (string, bool) {
	callee := outerExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && imports.matches(callee.Expression(), "path") &&
		(callee.Name().Text() == "join" || callee.Name().Text() == "resolve") {
		return relativePathCall(call)
	}
	if !imports.matches(callee, "resolve") && !imports.matches(callee, "join") {
		return "", false
	}
	return relativePathCall(call)
}

func relativePathCall(call *ast.Node) (string, bool) {
	args := tsx.Arguments(call)
	for _, arg := range args {
		part := outerExpression(arg)
		if ast.IsStringLiteralLike(part) && platformIsAbsolute(part.Text()) {
			return "", false
		}
	}
	return anchoredFilePath(args)
}

// A same-named local helper does not establish a path. Drop calls shadowed
// inside config factories without requiring a TypeScript checker.
func entryImports(source *ast.SourceFile) configImports {
	imported := configImports{}
	for _, module := range []string{"node:path", "path"} {
		if name := nodeImport(source, module, "", true); name != nil {
			imported[name.Text()] = configImport{name, "path", map[*ast.Node]bool{}}
		}
	}
	for _, item := range [][2]string{
		{"path", "resolve"}, {"node:path", "resolve"}, {"path", "join"}, {"node:path", "join"},
		{"path", "dirname"}, {"node:path", "dirname"}, {"url", "fileURLToPath"}, {"node:url", "fileURLToPath"},
		{"vite-plugin-pwa", "VitePWA"}, {"laravel-vite-plugin", ""},
		{"vite", "defineConfig"}, {"electron-vite", "defineConfig"},
	} {
		if name := nodeImport(source, item[0], item[1], false); name != nil {
			imported[name.Text()] = configImport{name, item[1], map[*ast.Node]bool{}}
		}
	}
	for _, statement := range source.Statements.Nodes {
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil {
			name := statement.Name()
			imported[name.Text()] = configImport{name, "factory", map[*ast.Node]bool{}}
		}
	}
	if len(imported) == 0 {
		return nil
	}
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if !ast.IsIdentifier(node) {
			return
		}
		binding := imported[node.Text()]
		if binding.name != nil && node != binding.name && architecture.IntroducesBinding(node) {
			binding.shadows[architecture.BindingScope(node)] = true
		}
	})
	return imported
}

func (imports configImports) matches(callee *ast.Node, exported string) bool {
	if !ast.IsIdentifier(callee) {
		return false
	}
	binding := imports[callee.Text()]
	if binding.name == nil || binding.exported != exported {
		return false
	}
	return tsx.FindAncestor(callee, func(parent *ast.Node) bool { return binding.shadows[parent] }) == nil
}

// Keep only explicit object fields. An override from a spread, duplicate
// or computed key can make an otherwise literal source path stale.
func configFields(object *ast.Node) map[string]*ast.Node {
	return objectFields(object, false)
}

func objectFields(object *ast.Node, allowStaticSpread bool) map[string]*ast.Node {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	fields := map[string]*ast.Node{}
	for _, item := range object.Properties() {
		if allowStaticSpread && ast.IsSpreadAssignment(item) {
			spread := configFields(architecture.ResolvedPath(outerExpression(item.Expression())))
			if spread == nil {
				return nil
			}
			distinctKeys := len(fields) + len(spread)
			maps.Copy(fields, spread)
			if len(fields) != distinctKeys {
				return nil
			}
			continue
		}
		if item.Name() == nil || ast.IsComputedPropertyName(item.Name()) {
			return nil
		}
		key := item.Name().Text()
		if fields[key] != nil || key == "__proto__" {
			return nil
		}
		switch {
		case ast.IsPropertyAssignment(item):
			fields[key] = outerExpression(item.Initializer())
		case ast.IsShorthandPropertyAssignment(item), ast.IsMethodDeclaration(item):
			// Reserve opaque keys so a hook can coexist with, but never override, a literal input.
			fields[key] = item
		default:
			return nil
		}
	}
	return fields
}

func (imports configImports) pluginPaths(list *ast.Node) []string {
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	var paths []string
	for _, element := range list.Elements() {
		if !ast.IsCallExpression(element) || len(tsx.Arguments(element)) != 1 {
			continue
		}
		options := outerExpression(tsx.Arguments(element)[0])
		switch {
		case imports.matches(element.Expression(), "VitePWA"):
			if file := workerPath(configFields(options)); file != "" {
				paths = append(paths, file)
			}
		case imports.matches(element.Expression(), ""): // laravel-vite-plugin default export
			input := configFields(options)["input"]
			paths = append(paths, spreadInputs(input)...)
		}
	}
	return paths
}

// generateSW names build output. Only injectManifest takes a source file.
func workerPath(options map[string]*ast.Node) string {
	if disabled := options["disable"]; options["root"] != nil || (disabled != nil && disabled.Kind != ast.KindFalseKeyword) {
		return ""
	}
	if nested := options["injectManifest"]; nested != nil {
		settings := configFields(nested)
		if settings == nil {
			return ""
		}
		// Cache selection cannot redirect the source. Other options may override swSrc or the build.
		for key := range settings {
			switch key {
			case "maximumFileSizeToCacheInBytes", "globIgnores", "globPatterns", "globDirectory":
			default:
				return ""
			}
		}
	}
	for _, key := range []string{"strategies", "srcDir", "filename"} {
		if options[key] == nil || !ast.IsStringLiteralLike(options[key]) || options[key].Text() == "" {
			return ""
		}
	}
	if options["strategies"].Text() != "injectManifest" || platformIsAbsolute(options["filename"].Text()) {
		return ""
	}
	return options["srcDir"].Text() + "/" + options["filename"].Text()
}

// A const array may be mutated. Only follow a binding with exactly one
// use besides its declaration, the spread in this input list.
func spreadInputs(input *ast.Node) []string {
	if input == nil || !ast.IsArrayLiteralExpression(input) {
		return nil
	}
	occurrences := map[string]int{}
	maintanalysis.WalkNodes(ast.GetSourceFileOfNode(input).AsNode(), func(node *ast.Node) {
		if ast.IsIdentifier(node) {
			occurrences[node.Text()]++
		}
	})
	var paths []string
	for _, element := range input.Elements() {
		if !ast.IsSpreadElement(element) {
			continue
		}
		name := element.Expression()
		if !ast.IsIdentifier(name) || occurrences[name.Text()] != 2 {
			continue
		}
		array := architecture.ResolvedPath(name)
		if ast.IsArrayLiteralExpression(array) && array.End() < name.Pos() {
			paths = append(paths, literalStrings(array)...)
		}
	}
	return paths
}

func commonJSValue(source *ast.SourceFile) *ast.Node {
	if source == nil {
		return nil
	}
	var value *ast.Node
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
			continue
		}
		assign := statement.Expression().AsBinaryExpression()
		if assign.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsModuleExportsAccessExpression(assign.Left) {
			continue
		}
		if value != nil {
			return nil
		}
		value = architecture.ResolvedPath(outerExpression(assign.Right))
	}
	return value
}

func webpackSourcePaths(source *ast.SourceFile) []string {
	var paths []string
	exported := commonJSValue(source)
	config := configFields(exported)
	if entry := config["entry"]; entry != nil {
		if file := webpackDirectory(entry); file != "" && !webpackFieldChanged(source, exported, "entry") {
			paths = append(paths, file)
		}
	}
	// An exact package substitution can be loaded by third-party code.
	for name, target := range configFields(configFields(config["resolve"])["alias"]) {
		if strings.HasSuffix(name, "$") && len(name) > 1 {
			if file, ok := nodePathCall(target); ok {
				paths = append(paths, file)
			}
		}
	}
	rules := configFields(config["module"])["rules"]
	if rules != nil && ast.IsArrayLiteralExpression(rules) {
		for _, rule := range rules.Elements() {
			if file, ok := nodePathCall(configFields(rule)["loader"]); ok {
				paths = append(paths, file)
			}
		}
	}
	return paths
}

func nodePathCall(call *ast.Node) (string, bool) {
	if !callsNodePath(call) {
		return "", false
	}
	return relativePathCall(call)
}

func callsNodePath(call *ast.Node) bool {
	if call == nil || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	method := call.Expression()
	if method.Name().Text() != "resolve" && method.Name().Text() != "join" {
		return false
	}
	module := architecture.ResolvedPath(method.Expression())
	return requiresModule(module, "path") || requiresModule(module, "node:path")
}

package maintinputs

// SvelteKit, Nuxt and WXT define their default import aliases in a generated tsconfig, which a fresh
// clone and most CI jobs lack. Meteor resolves an import that starts with `/` from the application root without any
// config. These are the documented defaults, used when ordinary resolution fails.

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/binder"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// frameworkAliases are `paths` entries with absolute targets.
type frameworkAliases = collections.OrderedMap[string, []string]

type aliasedKey struct {
	base    *resolutionSettings
	aliases *frameworkAliases
}

var configExtensions = []string{"js", "ts", "mjs", "mts", "cjs", "cts"}

// Nuxt 4 keeps the sources in app/, and falls back to the package root without any of these.
var nuxtAppMarkers = []string{"app.vue", "pages", "components", "composables", "layouts", "plugins", "utils"}

// packageAliases is nil for a folder whose package depends on none of the frameworks and lies in no Meteor application.
func (project *projectResolver) packageAliases(folder string) *frameworkAliases {
	if known, ok := project.aliases[folder]; ok {
		return known
	}
	var aliases *frameworkAliases
	parent := tspath.GetDirectoryPath(folder)
	if manifest := tspath.CombinePaths(folder, "package.json"); project.fs.FileExists(manifest) {
		aliases = project.readAliases(folder, manifest)
	} else if parent != folder {
		aliases = project.packageAliases(parent)
	}
	if project.isMeteorApp(folder) || project.isMeteorPackage(folder) {
		aliases = withMeteorRoot(aliases, folder)
	}
	project.aliases[folder] = aliases
	return aliases
}

// meteorMarkers are the files every Meteor application keeps in its `.meteor` folder.
var meteorMarkers = []string{".meteor/release", ".meteor/packages"}

func (project *projectResolver) isMeteorApp(folder string) bool {
	for _, marker := range meteorMarkers {
		if project.fs.FileExists(tspath.CombinePaths(folder, marker)) {
			return true
		}
	}
	return false
}

// isMeteorPackage tells a Meteor package, inside which a `/` specifier starts at the package instead of the application.
func (project *projectResolver) isMeteorPackage(folder string) bool {
	description := tspath.CombinePaths(folder, "package.js")
	// The listing of the folder is known by now. Opening a file that is missing from nearly every folder is not free.
	if !project.fs.FileExists(description) {
		return false
	}
	describe, found := project.fs.ReadFile(description)
	return found && strings.Contains(describe, "Package.describe(")
}

// withMeteorRoot adds the application root for `/` specifiers to a copy, since a parent folder's aliases are shared.
func withMeteorRoot(inherited *frameworkAliases, root string) *frameworkAliases {
	aliases := collections.NewOrderedMapWithSizeHint[string, []string](1)
	if inherited != nil {
		aliases = inherited.Clone()
	}
	aliases.Set("/*", []string{root + "/*"})
	return aliases
}

func (project *projectResolver) readAliases(folder, manifest string) *frameworkAliases {
	text, ok := project.fs.ReadFile(manifest)
	var sections struct {
		Dependencies, DevDependencies, PeerDependencies map[string]any
	}
	if !ok || json.Unmarshal([]byte(strings.TrimPrefix(text, "\ufeff")), &sections) != nil {
		return nil
	}
	depends := func(name string) bool {
		return sections.Dependencies[name] != nil || sections.DevDependencies[name] != nil || sections.PeerDependencies[name] != nil
	}
	aliases := collections.NewOrderedMapWithSizeHint[string, []string](8)
	switch {
	case depends("@sveltejs/kit"):
		project.addSvelteKitAliases(aliases, folder)
	case depends("nuxt"):
		project.addNuxtAliases(aliases, folder)
	case depends("wxt"):
		config := project.readConfigObject(folder, "wxt.config")
		source := tspath.ResolvePath(folder, stringValue(property(config, "srcDir")))
		addRootAliases(aliases, folder, source)
	default:
		return nil
	}
	return aliases
}

func (project *projectResolver) addSvelteKitAliases(aliases *frameworkAliases, folder string) {
	kit := property(project.readConfigObject(folder, "svelte.config"), "kit")
	library := stringValue(property(property(kit, "files"), "lib"))
	if library == "" {
		library = "src/lib"
	}
	addAlias(aliases, folder, "$lib", library)
	addConfiguredAliases(aliases, folder, property(kit, "alias"))
}

func (project *projectResolver) addNuxtAliases(aliases *frameworkAliases, folder string) {
	config := project.readConfigObject(folder, "nuxt.config")
	source := stringValue(property(config, "srcDir"))
	if source == "" && project.hasNuxtAppLayout(folder) {
		source = "app"
	}
	addRootAliases(aliases, folder, tspath.ResolvePath(folder, source))
	addAlias(aliases, folder, "#shared", "shared")
	addConfiguredAliases(aliases, folder, property(config, "alias"))
}

func (project *projectResolver) hasNuxtAppLayout(folder string) bool {
	application := tspath.CombinePaths(folder, "app")
	for _, marker := range nuxtAppMarkers {
		candidate := tspath.CombinePaths(application, marker)
		if project.fs.FileExists(candidate) || project.fs.DirectoryExists(candidate) {
			return true
		}
	}
	return false
}

// addRootAliases adds the `~` and `@` family Nuxt and WXT share.
func addRootAliases(aliases *frameworkAliases, folder, source string) {
	addAlias(aliases, folder, "~", source)
	addAlias(aliases, folder, "@", source)
	addAlias(aliases, folder, "~~", folder)
	addAlias(aliases, folder, "@@", folder)
}

func addConfiguredAliases(aliases *frameworkAliases, folder string, configured *ast.Node) {
	if configured == nil || !ast.IsObjectLiteralExpression(configured) {
		return
	}
	for _, member := range configured.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(member) || member.Name() == nil {
			continue
		}
		name := member.Name()
		target := stringValue(ast.SkipOuterExpressions(member.Initializer(), ast.OEKAll))
		// A target that starts with another alias or `/` is not a folder we can place.
		if (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) && target != "" && !strings.ContainsAny(target[:1], "~@$#/") {
			addAlias(aliases, folder, name.Text(), target)
		}
	}
}

// addAlias maps `name` and everything under it; a name that ends in `/*` maps only what is under it.
func addAlias(aliases *frameworkAliases, folder, name, target string) {
	absolute := tspath.ResolvePath(folder, strings.TrimSuffix(target, "/*"))
	name, wildcardOnly := strings.CutSuffix(name, "/*")
	if !wildcardOnly {
		aliases.Set(name, []string{absolute})
	}
	aliases.Set(name+"/*", []string{absolute + "/*"})
}

// readConfigObject is the object a config file exports as a literal, or nil.
func (project *projectResolver) readConfigObject(folder, stem string) *ast.Node {
	for _, extension := range configExtensions {
		file := tspath.CombinePaths(folder, stem+"."+extension)
		if !project.fs.FileExists(file) {
			continue
		}
		text, ok := project.fs.ReadFile(file)
		if !ok {
			return nil
		}
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: project.key(file)}, text, core.GetScriptKindFromFileName(file))
		return exportedConfig(source)
	}
	return nil
}

// exportedConfig follows `export default`, a wrapper such as `defineNuxtConfig(...)` and a stable top-level binding.
func exportedConfig(source *ast.SourceFile) *ast.Node {
	bindings := map[string]*ast.Node{}
	mutable := map[string]bool{}
	var exported *ast.Node
	for _, statement := range source.Statements.Nodes {
		switch {
		case ast.IsVariableStatement(statement):
			list := statement.AsVariableStatement().DeclarationList
			for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
				if !ast.IsIdentifier(declaration.Name()) || declaration.Initializer() == nil {
					continue
				}
				name := declaration.Name().Text()
				bindings[name] = ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
				if list.LoadFlags()&ast.NodeFlagsConst == 0 {
					mutable[name] = true
				}
			}
		case ast.IsExportAssignment(statement):
			exported = statement.AsExportAssignment().Expression
		}
	}
	if exported == nil {
		return nil
	}
	if len(mutable) > 0 {
		tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
			if ast.IsIdentifier(node) && mutable[node.Text()] && ast.IsAssignmentTarget(node) && !shadowsConfigBinding(source, node) {
				delete(bindings, node.Text())
			}
		})
	}
	resolve := func(expression *ast.Node) *ast.Node {
		value := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if ast.IsIdentifier(value) {
			return bindings[value.Text()]
		}
		return value
	}
	exported = resolve(exported)
	if exported != nil && ast.IsCallExpression(exported) && len(exported.AsCallExpression().Arguments.Nodes) > 0 {
		return resolve(exported.AsCallExpression().Arguments.Nodes[0])
	}
	return exported
}

// Bind only when an assignment might replace a top-level config. A write to a
// parameter or a nested local of the same name leaves that config intact.
func shadowsConfigBinding(source *ast.SourceFile, target *ast.Node) bool {
	binder.BindSourceFile(source)
	for scope := target.Parent; scope != nil && !ast.IsSourceFile(scope); scope = scope.Parent {
		if local := scope.Locals()[target.Text()]; local != nil && local.Flags&ast.SymbolFlagsValue != 0 {
			return true
		}
	}
	return false
}

func property(object *ast.Node, name string) *ast.Node {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	for _, member := range object.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsPropertyAssignment(member) && member.Name() != nil && (ast.IsIdentifier(member.Name()) || ast.IsStringLiteral(member.Name())) && member.Name().Text() == name {
			return ast.SkipOuterExpressions(member.Initializer(), ast.OEKAll)
		}
	}
	return nil
}

func stringValue(node *ast.Node) string {
	if node == nil || !ast.IsStringLiteralLike(node) {
		return ""
	}
	return node.Text()
}

// namesAlias reports whether the specifier is one of the aliases or lies under one.
func namesAlias(aliases *frameworkAliases, specifier string) bool {
	head, _, nested := strings.Cut(specifier, "/")
	if nested {
		head += "/*"
	}
	if _, known := aliases.Get(head); known {
		return true
	}
	// A configured name may itself hold a slash.
	for pattern := range aliases.Keys() {
		if prefix, wildcard := strings.CutSuffix(pattern, "*"); specifier == pattern || wildcard && strings.HasPrefix(specifier, prefix) {
			return true
		}
	}
	return false
}

// aliasedSettings is base with the aliases of the file's package added, where the project's own `paths` do not
// name them; nil when the package has no framework aliases.
func (project *projectResolver) aliasedSettings(base *resolutionSettings, filename string) (*resolutionSettings, *frameworkAliases) {
	aliases := project.packageAliases(tspath.GetDirectoryPath(filename))
	if aliases == nil {
		return nil, nil
	}
	key := aliasedKey{base, aliases}
	if known := project.aliased[key]; known != nil {
		return known, aliases
	}
	options := base.options.Clone()
	paths := collections.NewOrderedMapWithSizeHint[string, []string](aliases.Size() + base.options.Paths.Size())
	for pattern, targets := range aliases.Entries() {
		paths.Set(pattern, targets)
	}
	for pattern, targets := range base.options.Paths.Entries() {
		paths.Set(pattern, absoluteTargets(base.options, targets))
	}
	options.Paths = paths
	if options.BaseUrl == "" && options.PathsBasePath == "" {
		options.PathsBasePath = project.folder
	}
	project.aliased[key] = project.newSettings(tspath.GetDirectoryPath(filename), options)
	return project.aliased[key], aliases
}

// absoluteTargets keeps a project's relative targets meaning what they meant before options gained a base.
func absoluteTargets(options *core.CompilerOptions, targets []string) []string {
	base := options.BaseUrl
	if base == "" {
		base = options.PathsBasePath
	}
	if base == "" {
		return targets
	}
	absolute := make([]string, len(targets))
	for index, target := range targets {
		absolute[index] = tspath.ResolvePath(base, target)
	}
	return absolute
}

package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var (
	nameImportPlugin = regexp.MustCompile(`^(?:unplugin-auto-import(?:/\w+)?|unimport/unplugin)$`)
	aliasedModule    = regexp.MustCompile(`^(?:@|~~?|@@)/(.+)$`)
)

// listedModule is a local module whose names the `imports` option of an auto-import plugin lists.
type listedModule struct {
	// The module's path without its extension.
	path  string
	names []string
	// The file that holds the list, which may be one that the configuration imports.
	listedIn string
}

func (module listedModule) lists(finding *rule.Finding) bool {
	return rootunused.ModulePath(finding.File()) == module.path &&
		(finding.RuleID() == "unreferenced-file" || slices.Contains(module.names, "*") || slices.Contains(module.names, finding.String("exportName")))
}

// explainAutoImportedNames hides what an auto-import plugin is told to import: the plugin writes the import while it
// builds, so no file shows one.
func explainAutoImportedNames(project scannedProject, inventory []string, unused []*rule.Finding) {
	for _, module := range autoImportedModules(project, inventory) {
		reason := module.listedIn + " lists this module in the `imports` option of an auto-import plugin, which imports its names wherever they are used."
		for _, finding := range unused {
			if finding.String("contextualReason") == "" && module.lists(finding) {
				hideUnused(finding, reason)
			}
		}
	}
}

// autoImportedModules reads the bundler configurations and the modules that they import by a relative path. The files
// are read at the same time and the modules keep the order of the inventory.
func autoImportedModules(project scannedProject, inventory []string) []listedModule {
	present := fileSet(inventory)
	var configs []string
	for _, file := range inventory {
		if isBundlerConfig(file) {
			configs = append(configs, file)
		}
	}
	found := make([][]listedModule, len(configs))
	parallel.For(len(configs), project.host.WorkerLimit, func(index int) {
		config := configs[index]
		text := readSmallFile(project.fileSystem, project.root, config)
		sources := []string{config}
		for _, match := range relativeImport.FindAllStringSubmatch(text, -1) {
			if imported := moduleFileOf(present, nodepath.Posix.Join(nodepath.Posix.Dirname(config), match[1])); imported != "" {
				sources = append(sources, imported)
			}
		}
		for _, source := range sources {
			found[index] = append(found[index], modulesListedIn(project, inventory, config, source)...)
		}
	})
	return slices.Concat(found...)
}

func modulesListedIn(project scannedProject, inventory []string, config, source string) []listedModule {
	text := readSmallFile(project.fileSystem, project.root, source)
	if !strings.Contains(text, "unplugin-auto-import") && !strings.Contains(text, "unimport/unplugin") {
		return nil
	}
	parsed := project.parseScript(source)
	if parsed == nil {
		return nil
	}
	listed := map[string][]string{}
	for _, imports := range importOptions(parsed) {
		for _, item := range imports.Elements() {
			addListedNames(listed, outerExpression(item))
		}
	}
	if len(listed) == 0 {
		return nil
	}
	aliases := bundlerAliases(project, []string{config})
	var modules []listedModule
	for specifier, names := range listed {
		// An entry without names imports nothing.
		if len(names) == 0 {
			continue
		}
		if path := localModule(specifier, config, aliases, inventory); path != "" {
			modules = append(modules, listedModule{path: path, names: names, listedIn: source})
		}
	}
	return modules
}

// importOptions are the literal `imports` lists handed to the plugin's calls.
func importOptions(source *ast.SourceFile) []*ast.Node {
	bindings := pluginBindings(source)
	var lists []*ast.Node
	maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if !ast.IsCallExpression(node) || len(node.Arguments()) != 1 || !callsPlugin(node.Expression(), bindings) {
			return model.WalkStepContinue
		}
		if list := literalField(outerExpression(node.Arguments()[0]), "imports"); list != nil {
			if list = architecture.ResolvedPath(list); ast.IsArrayLiteralExpression(list) {
				lists = append(lists, list)
			}
		}
		return model.WalkStepContinue
	})
	return lists
}

// pluginBindings are the names that `import x from` and `const x = require(...)` give the plugin.
func pluginBindings(source *ast.SourceFile) map[string]bool {
	bindings := map[string]bool{}
	maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		switch {
		case ast.IsImportDeclaration(node):
			clause := node.ImportClause()
			if clause != nil && clause.Name() != nil && nameImportPlugin.MatchString(node.AsImportDeclaration().ModuleSpecifier.Text()) {
				bindings[clause.Name().Text()] = true
			}
		case ast.IsVariableDeclaration(node) && node.Initializer() != nil && ast.IsIdentifier(node.Name()):
			if requiresPlugin(outerExpression(node.Initializer())) {
				bindings[node.Name().Text()] = true
			}
		}
		return model.WalkStepContinue
	})
	return bindings
}

func requiresPlugin(node *ast.Node) bool {
	return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "require" &&
		len(node.Arguments()) == 1 && ast.IsStringLiteralLike(node.Arguments()[0]) && nameImportPlugin.MatchString(node.Arguments()[0].Text())
}

// callsPlugin accepts `AutoImport(…)`, `Unimport.vite(…)` and `require('unplugin-auto-import/webpack')(…)`.
func callsPlugin(callee *ast.Node, bindings map[string]bool) bool {
	callee = outerExpression(callee)
	for ast.IsPropertyAccessExpression(callee) {
		callee = outerExpression(callee.Expression())
	}
	return ast.IsIdentifier(callee) && bindings[callee.Text()] || requiresPlugin(callee)
}

// addListedNames reads `{ '~/x': ['a', ['default', 'b']] }`, `{ name: 'a', from: '~/x' }` and
// `{ from: '~/x', imports: ['a'] }`. Other entries name a preset.
func addListedNames(listed map[string][]string, entry *ast.Node) {
	if !ast.IsObjectLiteralExpression(entry) {
		return
	}
	if from := literalField(entry, "from"); from != nil && ast.IsStringLiteralLike(from) {
		if name := literalField(entry, "name"); name != nil && ast.IsStringLiteralLike(name) {
			listed[from.Text()] = append(listed[from.Text()], name.Text())
		}
		listed[from.Text()] = append(listed[from.Text()], listedExportNames(literalField(entry, "imports"))...)
		return
	}
	for _, property := range entry.Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsStringLiteral(property.Name()) && !ast.IsIdentifier(property.Name()) {
			continue
		}
		specifier := property.Name().Text()
		listed[specifier] = append(listed[specifier], listedExportNames(outerExpression(property.Initializer()))...)
	}
}

// listedExportNames reads a list of names and `[name, localName]` pairs.
func listedExportNames(list *ast.Node) []string {
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	var names []string
	for _, item := range list.Elements() {
		if ast.IsArrayLiteralExpression(item) && len(item.Elements()) > 0 {
			item = item.Elements()[0]
		}
		if ast.IsStringLiteralLike(item) {
			names = append(names, item.Text())
		}
	}
	return names
}

// localModule follows a specifier through the configuration's aliases to a path without an extension. `~/x` and `@/x`
// name some folder of the project even when the alias is written in a way this scan cannot read.
func localModule(specifier, config string, aliases []bundlerAlias, inventory []string) string {
	for _, alias := range aliases {
		name := strings.TrimSuffix(alias.name, "/")
		if rest, found := strings.CutPrefix(specifier, name+"/"); found {
			return specifiedPath(nodepath.Posix.Join(alias.target, rest))
		}
	}
	found := aliasedModule.FindStringSubmatch(specifier)
	if found == nil {
		return ""
	}
	return onlyModuleEndingIn(specifiedPath(found[1]), nodepath.Posix.Dirname(config), inventory)
}

// specifiedPath keeps the last part of a name such as `user.service`, which is no extension.
func specifiedPath(specifier string) string {
	if sourcePath.Test(specifier) {
		return rootunused.ModulePath(specifier)
	}
	return strings.TrimSuffix(specifier, "/index")
}

// onlyModuleEndingIn finds the module below folder that the end of a path names. With two of them nothing says which one
// the alias means, so neither counts.
func onlyModuleEndingIn(ending, folder string, inventory []string) string {
	only := ""
	for _, file := range inventory {
		if !sourcePath.Test(file) || folder != "." && !strings.HasPrefix(file, folder+"/") {
			continue
		}
		path := rootunused.ModulePath(file)
		if path == only || !strings.HasSuffix("/"+path, "/"+ending) {
			continue
		}
		if only != "" {
			return ""
		}
		only = path
	}
	return only
}

package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var relativeImport = regexp.MustCompile(`(?m)^\s*import\b[^\n'"]*['"](\.{1,2}/[^'"]+)['"]`)

// explainAutoImportModules reads component plugins in bundler configs and auto-import plugins in imported modules.
func explainAutoImportModules(project scannedProject, inventory []string, open []*rule.Finding) {
	present := fileSet(inventory)
	for _, config := range inventory {
		if !strings.Contains(config, ".config.") || !isBundlerConfig(config) {
			continue
		}
		root := nodepath.Posix.Dirname(config)
		text := readSmallFile(project.fileSystem, project.root, config)
		if strings.Contains(text, "unplugin-vue-components/") {
			hideLoaded(autoImportFolders(project, root, config), open)
		}
		for _, found := range relativeImport.FindAllStringSubmatch(text, -1) {
			module := moduleFileOf(present, nodepath.Posix.Join(root, found[1]))
			if module != "" && strings.Contains(readSmallFile(project.fileSystem, project.root, module), "unplugin-") {
				hideLoaded(autoImportFolders(project, root, module), open)
			}
		}
	}
}

func hideLoaded(loads []configuredLoad, open []*rule.Finding) {
	for _, load := range loads {
		for _, finding := range open {
			if load.holds(finding.File()) {
				hideUnused(finding, load.reason)
			}
		}
	}
}

func fileSet(inventory []string) map[string]bool {
	present := make(map[string]bool, len(inventory))
	for _, file := range inventory {
		present[file] = true
	}
	return present
}

func moduleFileOf(present map[string]bool, path string) string {
	for _, suffix := range []string{"", ".ts", ".js", ".mjs", ".mts", "/index.ts", "/index.js"} {
		if present[path+suffix] && sourcePath.Test(path+suffix) {
			return path + suffix
		}
	}
	return ""
}

var autoImportPlugins = regexp.MustCompile(`^(unplugin-auto-import|unplugin-vue-components)/(?:vite|webpack|rollup|rspack|esbuild)$`)

// autoImportFolders reads the literal `dirs` of each plugin call. The component plugin takes only the extensions that it
// lists, which are `.vue` files when it lists none.
func autoImportFolders(project scannedProject, root, module string) []configuredLoad {
	source := project.parseScript(module)
	if source == nil {
		return nil
	}
	plugins := map[string]string{}
	for _, statement := range source.Statements.Nodes {
		if !ast.IsImportDeclaration(statement) || statement.ImportClause() == nil || statement.ImportClause().Name() == nil {
			continue
		}
		specifier := statement.AsImportDeclaration().ModuleSpecifier
		if found := autoImportPlugins.FindStringSubmatch(specifier.Text()); found != nil {
			plugins[statement.ImportClause().Name().Text()] = found[1]
		}
	}
	if len(plugins) == 0 {
		return nil
	}
	var loads []configuredLoad
	maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && plugins[node.Expression().Text()] != "" && len(node.Arguments()) == 1 {
			loads = append(loads, pluginCallFolders(root, module, plugins[node.Expression().Text()], outerExpression(node.Arguments()[0]))...)
		}
		return model.WalkStepContinue
	})
	return loads
}

func pluginExtensions(options *ast.Node, ofComponents bool) []string {
	if !ofComponents || !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	if field := literalField(options, "extensions"); field != nil {
		return literalTexts(field)
	}
	// A dynamic option can override the default.
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) || ast.IsComputedPropertyName(property.Name()) || property.Name().Text() == "extensions" {
			return nil
		}
	}
	return []string{"vue"}
}

func pluginCallFolders(root, module, plugin string, options *ast.Node) []configuredLoad {
	ofComponents := plugin == "unplugin-vue-components"
	if ofComponents && literalField(options, "globs") != nil {
		// The component plugin ignores its folders when it gets patterns.
		return nil
	}
	extensions := pluginExtensions(options, ofComponents)
	entries := literalTexts(literalField(options, "dirs"))
	leftOut := excludedFolders(root, entries)
	var loads []configuredLoad
	for _, entry := range entries {
		folder, known := nuxtFolder(root, root, entry)
		if !known || strings.HasPrefix(entry, "!") {
			continue
		}
		// The component plugin looks through the folders of its folders.
		folder.deep = folder.deep || ofComponents
		holds := func(file string) bool {
			return folder.holds(file) && !slices.ContainsFunc(leftOut, func(excluded importedFolder) bool { return excluded.holds(file) }) &&
				(!ofComponents || slices.Contains(extensions, strings.TrimPrefix(nodepath.Posix.Extname(file), ".")))
		}
		loads = append(loads, configuredLoad{holds: holds, reason: plugin + " in " + module + " imports what this folder defines wherever it is named, so no import of this file is expected."})
	}
	return loads
}

// excludedFolders are the entries that start with an exclamation mark. A pattern leaves out all below its fixed part here,
// so a file that it might exclude stays reported.
func excludedFolders(root string, entries []string) []importedFolder {
	var folders []importedFolder
	for _, entry := range entries {
		if excluded, isExclusion := strings.CutPrefix(entry, "!"); isExclusion {
			if folder, known := nuxtFolder(root, root, excluded); known {
				folder.deep = true
				folders = append(folders, folder)
			}
		}
	}
	return folders
}

func literalTexts(list *ast.Node) []string {
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	var texts []string
	for _, item := range list.Elements() {
		if ast.IsStringLiteralLike(item) {
			texts = append(texts, item.Text())
		}
	}
	return texts
}

// explainBundlerAliases follows the imports that only the alias of a bundler configuration can resolve. An alias applies
// to the files beside and below its configuration.
func explainBundlerAliases(project scannedProject, inventory, scripts []string, usages []model.ModuleUsage, open []*rule.Finding) {
	aliases := bundlerAliases(project, inventory)
	if len(aliases) == 0 {
		return
	}
	wanted := map[string][]*rule.Finding{}
	for _, finding := range open {
		module := rootunused.ModulePath(finding.File())
		wanted[module] = append(wanted[module], finding)
		if folder, isIndex := strings.CutSuffix(module, "/index"); isIndex {
			wanted[folder] = append(wanted[folder], finding)
		}
	}
	for position, importer := range scripts {
		for _, unresolved := range usages[position].Unresolved {
			followAliases(aliases, importer, unresolved.Specifier, wanted)
		}
	}
}

// followAliases hides the findings that an import of importer names through an alias.
func followAliases(aliases []bundlerAlias, importer, specifier string, wanted map[string][]*rule.Finding) {
	for _, alias := range aliases {
		rest, found := strings.CutPrefix(specifier, alias.name)
		if !found || rest != "" && rest[0] != '/' || alias.root != "." && !strings.HasPrefix(importer, alias.root+"/") {
			continue
		}
		for _, finding := range wanted[rootunused.ModulePath(nodepath.Posix.Join(alias.target, rest))] {
			if finding.String("contextualReason") == "" && finding.File() != importer {
				hideUnused(finding, alias.config+" aliases `"+alias.name+"` to "+alias.target+", and "+importer+" imports this file through it.")
			}
		}
	}
}

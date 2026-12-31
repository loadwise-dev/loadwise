package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const (
	generatedFolderReason = "This file is in a folder of generated code. Review the generator before removing it."
	nuxtReason            = "Nuxt imports the exports of this folder by itself, so they may be used without an import."
	importPluginReason    = "The bundler configuration imports the exports of this folder by itself, so they may be used without an import."
)

var generatorFolder = regexp.MustCompile(`(?i)(?:^|/)(?:_*generated_*)/`)

// explainImplicitUse gives unused files and exports their context when a folder or name says who uses them: a generator
// that writes every file it can, Nuxt, which imports what some folders export wherever it is named, translation bundles
// that a host loads by locale, and tests that a runner picks up by name.
func explainImplicitUse(project scannedProject, inventory []string, findings []*rule.Finding) {
	var unused []*rule.Finding
	for _, finding := range findings {
		isFile := finding.RuleID() == "unreferenced-file"
		if !isFile && finding.RuleID() != "unused-export" || finding.String("contextualReason") != "" {
			continue
		}
		if isFile && generatorFolder.MatchString(finding.File()) {
			hideUnused(finding, generatedFolderReason)
			continue
		}
		unused = append(unused, finding)
	}
	if len(unused) == 0 {
		return
	}
	explainPickedUpByName(project, inventory, unused)
	explainPublishedByPath(project, inventory, unused)
	explainHandedFolders(project, inventory, unused)
	explainAutoImportedNames(project, inventory, unused)
	var folders, pluginFolders []importedFolder
	for _, file := range inventory {
		if strings.Contains(file, "nuxt.config.") && nuxtConfigName.MatchString(nodepath.Posix.Basename(file)) {
			folders = append(folders, nuxtImportFolders(project, file)...)
		} else if strings.Contains(file, ".config.") && isBundlerConfig(file) {
			pluginFolders = append(pluginFolders, pluginImportFolders(project, file)...)
		}
	}
	for _, finding := range unused {
		holdsFinding := func(folder importedFolder) bool { return folder.holds(finding.File()) }
		if slices.ContainsFunc(folders, holdsFinding) {
			hideUnused(finding, nuxtReason)
		} else if slices.ContainsFunc(pluginFolders, holdsFinding) {
			hideUnused(finding, importPluginReason)
		}
	}
}

func hideUnused(finding *rule.Finding, reason string) {
	finding.Set("contextualReason", reason)
	// Hidden findings must not carry an edit.
	finding.Delete("fix")
	finding.Delete("suggestedRecipe")
}

var nuxtConfigName = regexp.MustCompile(`^nuxt\.config\.[cm]?[jt]s$`)

// importedFolder is a folder whose files Nuxt imports: the files in it and the index files of its folders, or all of
// them when deep.
type importedFolder struct {
	path string
	deep bool
}

func (folder importedFolder) holds(file string) bool {
	member, inside := strings.CutPrefix(file, folder.path+"/")
	return inside && (folder.deep || !strings.Contains(rootunused.ModulePath(member), "/"))
}

var importPlugin = regexp.MustCompile(`["'](?:unimport/unplugin|unplugin-auto-import/\w+)["']`)
var importPluginFolders = regexp.MustCompile(`\bdirs\s*:\s*\[([^\]]*)\]`)
var quotedEntry = regexp.MustCompile(`["']([^"'\n]+)["']`)

// pluginImportFolders reads the folders that unimport and unplugin-auto-import get their automatic imports from.
func pluginImportFolders(project scannedProject, configFile string) []importedFolder {
	text := readSmallFile(project.fileSystem, project.root, configFile)
	if !importPlugin.MatchString(text) {
		return nil
	}
	root := nodepath.Posix.Dirname(configFile)
	var folders []importedFolder
	for _, list := range importPluginFolders.FindAllStringSubmatch(text, -1) {
		for _, entry := range quotedEntry.FindAllStringSubmatch(list[1], -1) {
			if folder, known := nuxtFolder(root, root, entry[1]); known && !strings.HasPrefix(entry[1], "!") {
				folders = append(folders, folder)
			}
		}
	}
	return folders
}

var firstNumber = regexp.MustCompile(`\d+`)

// nuxtImportFolders reads the folders that the package of a Nuxt configuration gets its automatic imports from: the
// documented ones and the literal entries of imports.dirs.
func nuxtImportFolders(project scannedProject, configFile string) []importedFolder {
	root := nodepath.Posix.Dirname(configFile)
	manifest := project.readConfig(nodepath.Posix.Join(root, "package.json"))
	version := ""
	for _, section := range []string{"dependencies", "devDependencies"} {
		if dependencies, isObject := asJSONObject(valueOf(manifest, section)); isObject && version == "" {
			version, _ = valueOf(dependencies, "nuxt").(string)
		}
	}
	major := firstNumber.FindString(version)
	if major == "2" {
		return nil
	}
	config := nuxtOptions(parseScript(project.fileSystem, platformJoin(project.root, configFile)))
	imports := literalField(config, "imports")
	if isFalse(literalField(imports, "autoImport")) {
		return nil
	}
	sources := []string{root, nodepath.Posix.Join(root, "app")}
	if folder := literalField(config, "srcDir"); folder != nil && ast.IsStringLiteralLike(folder) {
		sources = []string{nodepath.Posix.Join(root, strings.TrimRight(folder.Text(), "/"))}
	}
	folders := []importedFolder{{path: nodepath.Posix.Join(root, "server/utils"), deep: true}}
	scans := !isFalse(literalField(imports, "scan"))
	layout := literalField(literalField(config, "future"), "compatibilityVersion")
	if scans && (major != "3" || layout != nil && ast.IsNumericLiteral(layout) && layout.Text() == "4") {
		folders = append(folders, importedFolder{path: nodepath.Posix.Join(root, "shared/utils")}, importedFolder{path: nodepath.Posix.Join(root, "shared/types")})
	}
	var listed []string
	if list := literalField(imports, "dirs"); list != nil && ast.IsArrayLiteralExpression(list) {
		for _, item := range list.Elements() {
			if ast.IsStringLiteralLike(item) {
				listed = append(listed, item.Text())
			}
		}
	}
	for _, source := range sources {
		if scans {
			folders = append(folders, importedFolder{path: nodepath.Posix.Join(source, "composables")}, importedFolder{path: nodepath.Posix.Join(source, "utils")})
		}
		for _, entry := range listed {
			if folder, known := nuxtFolder(root, source, entry); known {
				folders = append(folders, folder)
			}
		}
	}
	return folders
}

// nuxtFolder reads an entry of imports.dirs, which starts at the source folder unless an alias says otherwise. A
// pattern stands for everything below its fixed part.
func nuxtFolder(root, source, entry string) (importedFolder, bool) {
	start := source
	switch alias, rest, _ := strings.Cut(entry, "/"); {
	case alias == "~" || alias == "@":
		entry = rest
	case alias == "~~" || alias == "@@":
		start, entry = root, rest
	case alias == "" || strings.HasPrefix(alias, "@") || strings.HasPrefix(alias, "#"):
		return importedFolder{}, false
	}
	fixed, deep := entry, false
	if pattern := strings.IndexAny(entry, "*{?["); pattern >= 0 {
		fixed, deep = entry[:strings.LastIndexByte(entry[:pattern], '/')+1], true
	}
	return importedFolder{path: nodepath.Posix.Join(start, strings.TrimRight(fixed, "/")), deep: deep}, true
}

// nuxtOptions is the exported configuration object, nil when it is not written as one.
func nuxtOptions(source *ast.SourceFile) *ast.Node {
	if source == nil {
		return nil
	}
	exported := defaultConfigValue(source)
	if exported == nil {
		exported = commonJSValue(source)
	}
	if exported != nil && ast.IsCallExpression(exported) && ast.IsIdentifier(exported.Expression()) &&
		exported.Expression().Text() == "defineNuxtConfig" && len(exported.Arguments()) == 1 {
		return outerExpression(exported.Arguments()[0])
	}
	return exported
}

// literalField is the value an object literal gives a property, whatever else it holds.
func literalField(object *ast.Node, name string) *ast.Node {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	for _, property := range object.Properties() {
		if ast.IsPropertyAssignment(property) && !ast.IsComputedPropertyName(property.Name()) && property.Name().Text() == name {
			return outerExpression(property.Initializer())
		}
	}
	return nil
}

func isFalse(value *ast.Node) bool {
	return value != nil && value.Kind == ast.KindFalseKeyword
}

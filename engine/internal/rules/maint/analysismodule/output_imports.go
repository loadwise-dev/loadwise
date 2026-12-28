package analysismodule

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type emittedTree struct {
	directory, root string
	config          jsonObject
}

// Static imports can refer to a TypeScript build before it exists. Only
// map unambiguous trees, leaving unresolved re-exports to the usual checks.
func outputImports(project scannedProject, files projectFiles, input rootunused.UnusedModulesInput) []model.ModuleImport {
	outputs := map[string]emittedTree{}
	libraries := map[string]bool{}
	for _, file := range files.inventory {
		if !strings.Contains(file, "tsconfig") || !tsconfigName.Test(path.Base(file)) {
			continue
		}
		config := project.readConfig(file)
		options, ok := asJSONObject(valueOf(config, "compilerOptions"))
		if !ok || valueOf(options, "noEmit") == true || valueOf(options, "emitDeclarationOnly") == true || valueOf(options, "outFile") != nil {
			continue
		}
		out, _ := valueOf(options, "outDir").(string)
		root, _ := valueOf(options, "rootDir").(string)
		directory := path.Dir(file)
		// Expo's module scripts build the src tree of a published package.
		if valueOf(config, "extends") == "expo-module-scripts/tsconfig.base" && root == "" &&
			path.Clean(out) == "build" && valueOf(options, "composite") != true && valueOf(config, "files") == nil {
			if includes := stringValues(valueOf(config, "include")); len(includes) == 1 && path.Clean(includes[0]) == "src" {
				root = "src"
			}
		} else if valueOf(config, "extends") != nil {
			continue
		}
		if root == "" || path.IsAbs(root) || containsSegment(root, "..") || path.Clean(out) == "." || path.IsAbs(out) || containsSegment(out, "..") {
			continue
		}
		manifest := project.readConfig(path.Join(directory, "package.json"))
		if name, _ := valueOf(manifest, "name").(string); name != "" && valueOf(manifest, "exports") == nil {
			libraries[name] = true
		}
		target := path.Join(directory, out)
		if _, duplicate := outputs[target]; duplicate {
			outputs[target] = emittedTree{}
		} else {
			outputs[target] = emittedTree{directory, root, config}
		}
	}
	if len(outputs) == 0 {
		return nil
	}
	packages := packageFolders(files.inventory)
	var known *jskit.Set[string]
	var usages []model.ModuleImport
	for index, importer := range input.Files {
		var source *ast.SourceFile
		for _, item := range input.Usages[index].Unresolved {
			if item.AliasTargets != nil || !strings.Contains(item.Specifier, "/") {
				continue
			}
			request := path.Join(path.Dir(importer), item.Specifier)
			relative := strings.HasPrefix(item.Specifier, "./") || strings.HasPrefix(item.Specifier, "../")
			if !relative {
				request = linkedOutput(project, importer, item.Specifier, packages, libraries)
			}
			folder, tree := outputTree(request, outputs)
			if tree.config == nil || (relative && valueOf(tree.config, "extends") != nil) {
				continue
			}
			if known == nil {
				known = jskit.NewSet(files.jsFiles...)
			}
			target := tree.source(strings.TrimPrefix(request, folder+"/"), known)
			if target == "" || target == importer {
				continue
			}
			if source == nil {
				source = project.parseScript(importer)
			}
			if importsOutput(source, item.Specifier) {
				usages = append(usages, model.ModuleImport{To: target, Names: item.Names})
			}
		}
	}
	return usages
}

func outputTree(request string, outputs map[string]emittedTree) (string, emittedTree) {
	var directory string
	for folder := path.Dir(request); folder != "." && folder != "/"; folder = path.Dir(folder) {
		if _, exists := outputs[folder]; exists {
			if directory != "" {
				return "", emittedTree{}
			}
			directory = folder
		}
	}
	return directory, outputs[directory]
}

// A matching package name alone does not establish which copy is installed.
func linkedOutput(project scannedProject, importer, specifier string, packages, libraries map[string]bool) string {
	name, below := packageAndPath(specifier)
	if !libraries[name] || below == "" || containsSegment(below, "..") {
		return ""
	}
	directory := packageFolderOf(importer, packages)
	consumer := project.readConfig(path.Join(directory, "package.json"))
	for _, section := range []string{"dependencies", "devDependencies"} {
		deps, ok := asJSONObject(valueOf(consumer, section))
		if !ok {
			continue
		}
		version, _ := valueOf(deps, name).(string)
		if !localVersion.MatchString(version) {
			continue
		}
		_, relative, tagged := strings.Cut(version, ":")
		if !tagged {
			relative = version
		}
		if strings.ContainsAny(relative, "\\:") {
			continue
		}
		folder := path.Join(directory, relative)
		if containsSegment(folder, "..") {
			continue
		}
		manifest := project.readConfig(path.Join(folder, "package.json"))
		main, _ := valueOf(manifest, "main").(string)
		if valueOf(manifest, "name") == name && valueOf(manifest, "exports") == nil && strings.HasPrefix(below, path.Dir(main)+"/") {
			return path.Join(folder, below)
		}
	}
	return ""
}

func importsOutput(source *ast.SourceFile, specifier string) bool {
	if source == nil {
		return false
	}
	found := false
	for _, statement := range source.Statements.Nodes {
		if ast.IsExportDeclaration(statement) {
			module := statement.AsExportDeclaration().ModuleSpecifier
			if module != nil && ast.IsStringLiteral(module) && module.Text() == specifier {
				return false
			}
		}
		if ast.IsImportDeclaration(statement) {
			module := statement.AsImportDeclaration().ModuleSpecifier
			if ast.IsStringLiteral(module) && module.Text() == specifier {
				found = true
			}
		}
	}
	return found
}

func (tree emittedTree) source(output string, known *jskit.Set[string]) string {
	if path.Ext(output) != "" && path.Ext(output) != ".js" {
		return ""
	}
	base := path.Join(tree.root, strings.TrimSuffix(output, ".js"))
	candidates := []string{base + ".ts"}
	if path.Ext(output) == "" {
		candidates = append(candidates, path.Join(base, "index.ts"))
	}
	for _, relative := range candidates {
		file := path.Join(tree.directory, relative)
		if !known.Has(file) {
			continue
		}
		include, exclude := valueOf(tree.config, "include"), valueOf(tree.config, "exclude")
		if (include == nil && valueOf(tree.config, "files") == nil || matchesSourcePath(include, relative)) && !matchesSourcePath(exclude, relative) {
			return file
		}
	}
	return ""
}

func matchesSourcePath(patterns any, file string) bool {
	for _, pattern := range stringValues(patterns) {
		pattern = path.Clean(pattern)
		if pattern == "." || strings.HasPrefix(file, pattern+"/") || anyGlobMatches(toolGlobExpressions(pattern), file) {
			return true
		}
	}
	return false
}

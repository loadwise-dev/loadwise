package analysismodule

import (
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Gecko packages can map bare imports to registered chrome:// content URLs.
// Only a literal directory mapping passed to Loader supplies an import edge.
func chromeImports(project scannedProject, files projectFiles, input rootunused.UnusedModulesInput) []model.ModuleImport {
	const manifest = "chrome.manifest"
	if !slices.Contains(files.inventory, manifest) {
		return nil
	}
	name, root, loader := chromeRegistration(readSmallFile(project.fileSystem, project.root, manifest))
	if root == "" || !slices.Contains(files.jsFiles, loader) {
		return nil
	}
	text := readSmallFile(project.fileSystem, project.root, loader)
	paths := chromeLoaderPaths(createSourceFile(platformJoin(project.root, loader), text))
	if len(paths) == 0 {
		return nil
	}
	resolve := project.host.CreateResolver(project.root, files.jsFiles, nil).Resolve
	var imports []model.ModuleImport
	for index := range input.Usages {
		if !strings.HasPrefix(input.Files[index], root) {
			continue
		}
		for _, item := range input.Usages[index].Unresolved {
			prefix, tail, found := strings.Cut(item.Specifier, "/")
			folder := chromeTarget(paths[prefix+"/"], name)
			if !found || folder == "" || !fs.ValidPath(tail) || strings.ContainsAny(tail, ":\\") {
				continue
			}
			importer := platformJoin(project.root, input.Files[index])
			destination := platformJoin(project.root, path.Join(root, folder, tail))
			specifier := "./" + withForwardSlashes(platformRelative(platformDirname(importer), destination))
			if file, _ := resolve(specifier, importer, nil, nil); file != "" {
				imports = append(imports, model.ModuleImport{To: file, Names: item.Names})
			}
		}
	}
	return imports
}

// Limit resolution to a single resource namespace with unconditional content.
func chromeRegistration(manifest string) (string, string, string) {
	content := map[string]string{}
	var name, loader string
	for line := range strings.SplitSeq(manifest, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || !chromeFolder(fields[2]) {
			continue
		}
		switch fields[0] {
		case "content":
			if content[fields[1]] != "" {
				return "", "", ""
			}
			content[fields[1]] = fields[2]
		case "resource":
			if loader != "" {
				return "", "", ""
			}
			name, loader = fields[1], path.Join(fields[2], "require.js")
		}
	}
	return name, content[name], loader
}

func chromeFolder(folder string) bool {
	dir, ok := strings.CutSuffix(folder, "/")
	return ok && fs.ValidPath(dir) && !strings.ContainsAny(dir, ":\\")
}

func chromeTarget(node *ast.Node, name string) string {
	if node == nil || !ast.IsStringLiteralLike(node) {
		return ""
	}
	folder, ok := strings.CutPrefix(node.Text(), "chrome://"+name+"/content/")
	if !ok || !chromeFolder(folder) {
		return ""
	}
	return folder
}

func chromeLoaderPaths(source *ast.SourceFile) map[string]*ast.Node {
	var loaders []*ast.Node
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ast.IsNewExpression(node) && ast.IsIdentifier(node.Expression()) &&
			node.Expression().Text() == "Loader" && len(tsx.Arguments(node)) == 1 {
			loaders = append(loaders, tsx.Arguments(node)[0])
		}
	})
	if len(loaders) != 1 {
		return nil
	}
	value := configFields(loaders[0])["paths"]
	if value == nil {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(value) {
		value = value.Name()
	}
	return configFields(architecture.ResolvedPath(value))
}

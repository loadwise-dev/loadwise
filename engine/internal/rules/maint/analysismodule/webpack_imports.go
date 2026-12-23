package analysismodule

import (
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A root Webpack config can supply the only resolution of a bare import.
// Apply it only within a single package and follow its explicit extension order.
func webpackImports(project scannedProject, files projectFiles, input rootunused.UnusedModulesInput) []model.ModuleImport {
	const config = "webpack.config.js"
	if !slices.Contains(files.jsFiles, config) || !declaresDependency(readConfig(project.fileSystem, project.root, "package.json"), "webpack") {
		return nil
	}
	text := readSmallFile(project.fileSystem, project.root, config)
	if !strings.Contains(text, "alias") {
		return nil
	}
	source := createSourceFile(platformJoin(project.root, config), text)
	exported := commonJSValue(source)
	resolve := configFields(configFields(exported)["resolve"])
	extensions := resolve["extensions"]
	if extensions == nil || !ast.IsArrayLiteralExpression(extensions) || resolve["plugins"] != nil ||
		resolve["byDependency"] != nil || resolve["extensionAlias"] != nil || webpackFieldChanged(source, exported, "resolve") {
		return nil
	}
	suffixes := []string{""}
	for _, extension := range extensions.Elements() {
		if !ast.IsStringLiteralLike(extension) || !strings.HasPrefix(extension.Text(), ".") ||
			extension.Text() == "..." || strings.ContainsAny(extension.Text(), "/:\\") {
			return nil
		}
		suffixes = append(suffixes, extension.Text())
	}
	aliases := map[string]string{}
	configured := configFields(resolve["alias"])
	for key, target := range configured {
		if strings.ContainsAny(key, "/*") {
			return nil
		}
		if strings.HasSuffix(key, "$") {
			continue
		}
		if directory := webpackDirectory(target); directory != "" {
			aliases[key] = directory
		}
	}
	if len(aliases) == 0 {
		return nil
	}
	known := map[string]bool{}
	for _, file := range files.inventory {
		if strings.HasSuffix(file, "/package.json") {
			return nil
		}
		known[file] = true
	}
	var imports []model.ModuleImport
	for index := range input.Usages {
		for _, item := range input.Usages[index].Unresolved {
			key, tail, subpath := strings.Cut(item.Specifier, "/")
			if aliases[key] == "" || len(item.AliasTargets) != 0 || (!subpath && configured[key+"$"] != nil) ||
				(subpath && (!fs.ValidPath(tail) || strings.ContainsAny(tail, ":\\"))) {
				continue
			}
			base := path.Join(aliases[key], tail)
			file := webpackTarget(base, suffixes, known)
			// A file wins over a directory. Only assume the default index
			// when Webpack has no custom directory resolution.
			if file == "" && resolve["mainFiles"] == nil && resolve["fullySpecified"] == nil {
				file = webpackTarget(base+"/index", suffixes, known)
			}
			if file != "" && file != input.Files[index] {
				imports = append(imports, model.ModuleImport{To: file, Names: item.Names})
			}
		}
	}
	return imports
}

// A later write can invalidate the exported entry, alias map or extension order.
func webpackFieldChanged(source *ast.SourceFile, exported *ast.Node, field string) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.End() <= exported.End() {
			return false
		}
		if ast.IsAssignmentExpression(node, false) && writesWebpackField(node.AsBinaryExpression().Left, exported, field) ||
			ast.IsDeleteExpression(node) && writesWebpackField(node.Expression(), exported, field) ||
			ast.IsCallExpression(node) && assignsWebpackField(node, exported, field) {
			return true
		}
		return node.ForEachChild(visit)
	}
	return source.AsNode().ForEachChild(visit)
}

func assignsWebpackField(call, exported *ast.Node, field string) bool {
	callee := call.Expression()
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "assign" ||
		!ast.IsIdentifier(callee.Expression()) || callee.Expression().Text() != "Object" {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) < 2 {
		return false
	}
	target := outerExpression(args[0])
	if !ast.IsModuleExportsAccessExpression(target) && architecture.ResolvedPath(target) != exported {
		return writesWebpackField(target, exported, field)
	}
	// An opaque source can replace any field. Literal updates to unrelated
	// fields such as mode leave the original entry and resolver intact.
	for _, update := range args[1:] {
		fields := configFields(outerExpression(update))
		if fields == nil || fields[field] != nil {
			return true
		}
	}
	return false
}

func writesWebpackField(target, exported *ast.Node, field string) bool {
	for ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target) {
		owner := outerExpression(target.Expression())
		if ast.IsModuleExportsAccessExpression(owner) || architecture.ResolvedPath(owner) == exported {
			if ast.IsPropertyAccessExpression(target) {
				return target.Name().Text() == field
			}
			key := target.AsElementAccessExpression().ArgumentExpression
			return !ast.IsStringLiteralLike(key) || key.Text() == field
		}
		target = owner
	}
	return false
}

func webpackTarget(base string, suffixes []string, known map[string]bool) string {
	for _, suffix := range suffixes {
		if known[base+suffix] {
			return base + suffix
		}
	}
	return ""
}

// Each constant lookup can scan the preceding declarations in the config.
const maxWebpackPathCalls = 32

// Follow constant path.resolve/path.join chains anchored at this config,
// stopping at the first computed segment or repeated declaration.
func webpackDirectory(target *ast.Node) string {
	seen := map[*ast.Node]bool{}
	var parts []string
	for node := architecture.ResolvedPath(target); len(seen) < maxWebpackPathCalls && !seen[node] && callsNodePath(node); {
		seen[node] = true
		args := tsx.Arguments(node)
		if len(args) < 2 {
			return ""
		}
		for index := len(args) - 1; index > 0; index-- {
			part := outerExpression(args[index])
			if !ast.IsStringLiteralLike(part) || !fs.ValidPath(part.Text()) || strings.ContainsAny(part.Text(), ":\\") {
				return ""
			}
			parts = append(parts, part.Text())
		}
		node = architecture.ResolvedPath(outerExpression(args[0]))
		if ast.IsIdentifier(node) && node.Text() == "__dirname" {
			slices.Reverse(parts)
			return path.Join(parts...)
		}
	}
	return ""
}

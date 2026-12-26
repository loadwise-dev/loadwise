package analysismodule

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var (
	docusaurusConfig = jsre.MustCompile(`^docusaurus\.config\.[cm]?[jt]s$`, "")
	// docusaurusModuleLists are the options that load modules by path or package name.
	docusaurusModuleLists = jskit.NewSet("plugins", "themes", "presets", "clientModules")
)

// docusaurusModules are the project files a Docusaurus configuration loads by path. An entry with options is a list that
// starts with the path.
func docusaurusModules(config *ast.SourceFile) []string {
	var modules []string
	maintanalysis.WalkNodes(config.AsNode(), func(node *ast.Node) {
		if !ast.IsPropertyAssignment(node) || !(ast.IsIdentifier(node.Name()) || ast.IsStringLiteral(node.Name())) ||
			!docusaurusModuleLists.Has(node.Name().Text()) || insideOption(node) {
			return
		}
		list := outerExpression(node.Initializer())
		if !ast.IsArrayLiteralExpression(list) {
			return
		}
		for _, element := range list.Elements() {
			entry := outerExpression(element)
			if ast.IsArrayLiteralExpression(entry) && len(entry.Elements()) > 0 {
				entry = outerExpression(entry.Elements()[0])
			}
			if ast.IsStringLiteralLike(entry) && isRelativeModule(entry.Text()) {
				modules = append(modules, entry.Text())
			}
		}
	})
	return modules
}

// insideOption is whether a property belongs to the value of another one. Docusaurus loads only what its own options
// list; a `plugins` list below customFields or themeConfig is data for something else.
func insideOption(property *ast.Node) bool {
	for parent := property.Parent; parent != nil; parent = parent.Parent {
		if ast.IsPropertyAssignment(parent) {
			return true
		}
	}
	return false
}

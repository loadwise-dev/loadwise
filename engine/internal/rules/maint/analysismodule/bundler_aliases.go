package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type bundlerAlias struct{ name, target, config, root string }

func bundlerAliases(project scannedProject, inventory []string) []bundlerAlias {
	var aliases []bundlerAlias
	for _, config := range inventory {
		if !strings.Contains(config, ".config.") || !isBundlerConfig(config) ||
			!strings.Contains(readSmallFile(project.fileSystem, project.root, config), "alias") {
			continue
		}
		source := project.parseScript(config)
		if source == nil {
			continue
		}
		maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
			aliases = append(aliases, aliasesIn(aliasObject(node), config)...)
			return model.WalkStepContinue
		})
	}
	return aliases
}

// aliasObject is the object of `alias: { … }` or `const alias = { … }`.
func aliasObject(node *ast.Node) *ast.Node {
	if !ast.IsPropertyAssignment(node) && !ast.IsVariableDeclaration(node) || node.Initializer() == nil {
		return nil
	}
	name, value := node.Name(), outerExpression(node.Initializer())
	if !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) || name.Text() != "alias" || !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	return value
}

func aliasesIn(object *ast.Node, config string) []bundlerAlias {
	if object == nil {
		return nil
	}
	var aliases []bundlerAlias
	root := nodepath.Posix.Dirname(config)
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			continue
		}
		if target := pathBesideConfig(outerExpression(property.Initializer())); target != "" {
			aliases = append(aliases, bundlerAlias{name: property.Name().Text(), target: nodepath.Posix.Join(root, target), config: config, root: root})
		}
	}
	return aliases
}

// pathBesideConfig reads `path.resolve(__dirname, 'folder')` and `fileURLToPath(new URL('./folder', import.meta.url))`.
func pathBesideConfig(value *ast.Node) string {
	if !ast.IsCallExpression(value) || len(value.Arguments()) == 0 {
		return ""
	}
	called, arguments := value.Expression(), value.Arguments()
	if ast.IsPropertyAccessExpression(called) {
		called = called.Name()
	}
	if !ast.IsIdentifier(called) {
		return ""
	}
	switch called.Text() {
	case "resolve", "join":
		if len(arguments) == 2 && ast.IsIdentifier(arguments[0]) && arguments[0].Text() == "__dirname" {
			return relativeText(arguments[1])
		}
	case "fileURLToPath":
		if location := outerExpression(arguments[0]); ast.IsNewExpression(location) && len(location.Arguments()) == 2 {
			return relativeText(location.Arguments()[0])
		}
	}
	return ""
}

func relativeText(literal *ast.Node) string {
	if !ast.IsStringLiteralLike(literal) || strings.HasPrefix(literal.Text(), "/") {
		return ""
	}
	return literal.Text()
}

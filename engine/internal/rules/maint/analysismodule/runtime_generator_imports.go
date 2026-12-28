package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// explainRuntimeGeneratorImports covers svg-sprite-loader with its own runtime generator: the generator writes an
// import of the module that a runtime option names. That path starts at the compiler context, which the configuration
// does not state, so only the one file below the configuration that ends with it counts.
func explainRuntimeGeneratorImports(project scannedProject, inventory []string, open []*rule.Finding) {
	for _, config := range inventory {
		if !strings.Contains(config, ".config.") || !strings.Contains(readSmallFile(project.fileSystem, project.root, config), "runtimeGenerator") {
			continue
		}
		source := project.parseScript(config)
		if source == nil {
			continue
		}
		maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
			if loader := literalField(node, "loader"); loader != nil && strings.Contains(tsx.Text(source, loader), "svg-sprite-loader") {
				explainSpriteOptions(project, inventory, config, literalField(node, "options"), open)
			}
			return model.WalkStepContinue
		})
	}
}

func explainSpriteOptions(project scannedProject, inventory []string, config string, options *ast.Node, open []*rule.Finding) {
	generator, modules := literalField(options, "runtimeGenerator"), literalField(options, "runtimeOptions")
	if generator == nil || modules == nil || !ast.IsObjectLiteralExpression(modules) || !ast.IsCallExpression(generator) ||
		len(generator.Arguments()) != 1 || !ast.IsStringLiteralLike(generator.Arguments()[0]) {
		return
	}
	root := nodepath.Posix.Dirname(config)
	generatorText := generatorSource(project, inventory, nodepath.Posix.Join(root, generator.Arguments()[0].Text()))
	for _, option := range modules.Properties() {
		if !ast.IsPropertyAssignment(option) || !ast.IsStringLiteralLike(option.Initializer()) || !strings.HasPrefix(option.Initializer().Text(), "./") {
			continue
		}
		name := option.Name().Text()
		if !strings.Contains(generatorText, "runtimeOptions."+name) {
			continue
		}
		if finding := onlyModuleBelow(inventory, root, option.Initializer().Text(), open); finding != nil {
			hideUnused(finding, "The runtime generator that "+config+" configures imports the module of its `"+name+"` option, so no import of this file is expected.")
		}
	}
}

func generatorSource(project scannedProject, inventory []string, path string) string {
	module := moduleFileOf(fileSet(inventory), path)
	if module == "" {
		return ""
	}
	return readSmallFile(project.fileSystem, project.root, module)
}

// onlyModuleBelow is the finding of the one source file under root that the specifier can name.
func onlyModuleBelow(inventory []string, root, specifier string, open []*rule.Finding) *rule.Finding {
	wanted := "/" + rootunused.ModulePath(nodepath.Posix.Normalize(specifier))
	var named []string
	for _, file := range inventory {
		below := root == "." || strings.HasPrefix(file, root+"/")
		if below && sourcePath.Test(file) && strings.HasSuffix("/"+rootunused.ModulePath(file), wanted) {
			named = append(named, file)
		}
	}
	if len(named) != 1 {
		return nil
	}
	for _, finding := range open {
		if finding.File() == named[0] {
			return finding
		}
	}
	return nil
}

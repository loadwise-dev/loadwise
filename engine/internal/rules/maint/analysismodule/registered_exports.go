package analysismodule

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const medusaUtils = "@medusajs/framework/utils"
const nuxtKit = "@nuxt/kit"

// These frameworks name exports in configuration instead of importing them.
// Check individual registrations so unrelated exports in the same file stay visible.
func explainRegisteredExports(project scannedProject, input rootunused.UnusedModulesInput, unused []*rule.Finding) {
	var known *jskit.Set[string]
	var candidates map[string][]*rule.Finding
	for _, file := range input.Files {
		medusa := path.Base(file) == "medusa-config.ts"
		if !medusa && path.Base(file) != "module.ts" {
			continue
		}
		source := project.parseScript(file)
		if source == nil {
			continue
		}
		mark := func(relative string, names []string, reason string) {
			if known == nil {
				known = jskit.NewSet(input.Files...)
				candidates = map[string][]*rule.Finding{}
				for _, finding := range unused {
					if (finding.RuleID() == "unreferenced-file" || finding.RuleID() == "unused-export") && finding.String("contextualReason") == "" {
						candidates[finding.File()] = append(candidates[finding.File()], finding)
					}
				}
			}
			target := moduleFile(path.Join(path.Dir(file), relative), known)
			if len(candidates[target]) == 0 || (medusa && !medusaModule(project.parseScript(target))) {
				return
			}
			exports := input.Usages[slices.Index(input.Files, target)].Exports
			for _, export := range exports {
				if export.TypeOnly || !slices.Contains(names, export.Name) {
					continue
				}
				for _, finding := range candidates[target] {
					if finding.RuleID() == "unreferenced-file" || finding.String("exportName") == export.Name {
						hideUnused(finding, reason)
					}
				}
			}
		}
		if medusa {
			medusaRegistrations(source, mark)
		} else {
			nuxtRegistrations(source, mark)
		}
	}
}

func medusaRegistrations(source *ast.SourceFile, mark func(string, []string, string)) {
	options := exportedConfigOptions(source, medusaUtils)
	modules := configFields(options)["modules"]
	if modules == nil || !ast.IsArrayLiteralExpression(modules) {
		return
	}
	for _, item := range modules.Elements() {
		resolve := configFields(item)["resolve"]
		if resolve != nil && ast.IsStringLiteralLike(resolve) && strings.HasPrefix(resolve.Text(), "./") {
			mark(resolve.Text(), []string{defaultExportName}, "Medusa loads this default export through the modules list in medusa-config.ts.")
		}
	}
}

func medusaModule(source *ast.SourceFile) bool {
	if source == nil {
		return false
	}
	return callsRegistration(defaultConfigValue(source), nodeImport(source, medusaUtils, "Module", false))
}

func callsRegistration(call, name *ast.Node) bool {
	return call != nil && name != nil && ast.IsCallExpression(call) && ast.IsIdentifier(call.Expression()) && call.Expression().Text() == name.Text()
}

// Follow addImports(names.map(name => ({ name, from: resolve('./runtime') })))
// inside the module's setup method. The resolver must use this file as its base.
func nuxtRegistrations(source *ast.SourceFile, mark func(string, []string, string)) {
	add := nodeImport(source, nuxtKit, "addImports", false)
	if add == nil {
		return
	}
	module := defaultConfigValue(source)
	if !callsRegistration(module, nodeImport(source, nuxtKit, "defineNuxtModule", false)) || len(tsx.Arguments(module)) != 1 {
		return
	}
	setup := configFields(tsx.Arguments(module)[0])["setup"]
	if setup == nil || !ast.IsMethodDeclaration(setup) || setup.Body() == nil {
		return
	}
	create := nodeImport(source, nuxtKit, "createResolver", false)
	var resolve *ast.Node
	for _, statement := range tsx.Statements(setup.Body()) {
		if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
			return
		}
		if binding := nuxtResolver(statement, create); binding != nil {
			if shadowedInSetup(setup, add, create, binding) {
				return
			}
			resolve = binding
		}
		if resolve == nil || !ast.IsExpressionStatement(statement) {
			continue
		}
		call := statement.Expression()
		if !callsRegistration(call, add) || len(tsx.Arguments(call)) != 1 {
			continue
		}
		fields, names := nuxtImportNames(tsx.Arguments(call)[0])
		from := fields["from"]
		if len(names) == 0 || !callsRegistration(from, resolve) || len(tsx.Arguments(from)) != 1 {
			continue
		}
		if file := tsx.Arguments(from)[0]; ast.IsStringLiteralLike(file) && !path.IsAbs(file.Text()) {
			mark(file.Text(), names, "Nuxt registers this export through addImports in the module setup.")
		}
	}
}

func nuxtResolver(statement, create *ast.Node) *ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	list := statement.AsVariableStatement().DeclarationList
	if list.LoadFlags()&ast.NodeFlagsConst == 0 {
		return nil
	}
	for _, item := range list.AsVariableDeclarationList().Declarations.Nodes {
		init := item.Initializer()
		if !ast.IsObjectBindingPattern(item.Name()) || !callsRegistration(init, create) || len(tsx.Arguments(init)) != 1 || !maintanalysis.IsImportMetaUrl(tsx.Arguments(init)[0]) {
			continue
		}
		for _, binding := range item.Name().Elements() {
			key := binding.PropertyNameOrName()
			if ast.IsIdentifier(binding.Name()) && ast.IsIdentifier(key) && key.Text() == "resolve" {
				return binding.Name()
			}
		}
	}
	return nil
}

func shadowedInSetup(setup, add, create, resolve *ast.Node) bool {
	shadowed := false
	maintanalysis.WalkNodes(setup, func(node *ast.Node) {
		if node != resolve && ast.IsIdentifier(node) && (node.Text() == add.Text() || node.Text() == create.Text() || node.Text() == resolve.Text()) && architecture.IntroducesBinding(node) {
			shadowed = true
		}
	})
	return shadowed
}

func nuxtImportNames(value *ast.Node) (map[string]*ast.Node, []string) {
	if fields := configFields(value); fields != nil {
		if name := fields["name"]; name != nil && ast.IsStringLiteralLike(name) {
			return fields, []string{name.Text()}
		}
	}
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(value.Expression()) || value.Expression().Name().Text() != "map" || len(tsx.Arguments(value)) != 1 {
		return nil, nil
	}
	callback := tsx.Arguments(value)[0]
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 1 {
		return nil, nil
	}
	param := tsx.Parameters(callback)[0].Name()
	body := callback.Body()
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return nil, nil
		}
		body = statements[0].Expression()
	}
	fields := configFields(outerExpression(body))
	name := fields["name"]
	if name != nil && ast.IsShorthandPropertyAssignment(name) {
		name = name.Name()
	}
	if name == nil || !ast.IsIdentifier(name) || !ast.IsIdentifier(param) || name.Text() != param.Text() {
		return nil, nil
	}
	receiver := value.Expression().Expression()
	array := architecture.ResolvedPath(receiver)
	if !ast.IsArrayLiteralExpression(array) {
		return nil, nil
	}
	// Const keeps the binding fixed, but a second use can mutate the array.
	if ast.IsIdentifier(receiver) {
		scope := tsx.FindAncestor(array, func(node *ast.Node) bool { return ast.IsBlock(node) || ast.IsSourceFile(node) })
		if scope == nil || !ast.IsVariableDeclaration(array.Parent) {
			return nil, nil
		}
		otherUse := false
		maintanalysis.WalkNodes(scope, func(node *ast.Node) {
			if node != receiver && node != array.Parent.Name() && ast.IsIdentifier(node) && node.Text() == receiver.Text() {
				otherUse = true
			}
		})
		if otherUse {
			return nil, nil
		}
	}
	return fields, literalStrings(array)
}

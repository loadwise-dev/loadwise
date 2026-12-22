// Port of lib/performance/orm/instance-save-overrides.ts.
package orminstance

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type modelOverrideContext struct {
	targetsModel        func(*ast.Node) bool
	targetsPrototype    func(*ast.Node) bool
	targetsModelOptions func(*ast.Node) bool
	methods             *jskit.Set[string]
	checker             *checker.Checker
}

func writesModelConfiguration(call *ast.Node, context modelOverrideContext) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	method, _ := coresyntaxast.StaticMemberName(callee)
	receiver := tsx.Unreparse(callee.Expression())
	if (method == "addHook" || method == "addScope") && context.targetsModel(receiver) {
		return true
	}
	target, value := astkit.Argument(call, 0), astkit.Argument(call, 1)
	if target == nil || value == nil {
		return false
	}
	object := coresyntaxast.IsUnshadowedGlobal(receiver, "Object", context.checker)
	reflect := coresyntaxast.IsUnshadowedGlobal(receiver, "Reflect", context.checker)
	if method == "setPrototypeOf" && (object || reflect) {
		return context.targetsModel(target) || context.targetsPrototype(target) || context.targetsModelOptions(target)
	}
	if (method == "defineProperty" && (object || reflect)) || (method == "set" && reflect) {
		name, known := perfanalysis.StringValue(value)
		return context.targetsPrototype(target) || context.targetsModelOptions(target) ||
			(context.targetsModel(target) && (!known || name == "options" || context.methods.Has(name)))
	}
	if (method != "assign" && method != "defineProperties") || !object {
		return false
	}
	if context.targetsPrototype(target) || context.targetsModelOptions(target) {
		return true
	}
	if !context.targetsModel(target) {
		return false
	}
	for _, source := range tsx.Arguments(call)[1:] {
		properties := sharedmisc.UnwrapExpression(source)
		if !ast.IsObjectLiteralExpression(properties) || hasEffectiveProperty(properties, "options") {
			return true
		}
		for _, name := range context.methods.Values() {
			if hasEffectiveProperty(properties, name) {
				return true
			}
		}
	}
	return false
}

func constAliasRoot(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := sharedmisc.UnwrapExpression(expression)
	visited := make(map[*ast.Node]bool)
	for ast.IsIdentifier(current) {
		if visited[current] {
			return nil
		}
		visited[current] = true
		initializer := sharedmisc.ConstInitializer(current, typeChecker)
		if initializer == nil {
			return current
		}
		current = initializer
	}
	return current
}

var modelOverrides = rule.NewKey[map[*ast.Node]map[string]bool]("R-perf-orm-instance.modelOverrides")

func overrideMethodsKey(methods *jskit.Set[string]) string {
	names := methods.Values()
	jskit.SortStrings(names)
	return strings.Join(names, ",")
}

func hasRuntimeModelOverrides(model *ast.Node, context *rule.Context, packages []string, methods *jskit.Set[string]) bool {
	typeChecker := context.Checker
	definition := perfanalysis.InitializerOf(model, typeChecker)
	if definition == nil {
		return false
	}
	cache := modelOverrides.InProgram(context.Program, func() map[*ast.Node]map[string]bool {
		return make(map[*ast.Node]map[string]bool)
	})
	byMethod := cache[definition]
	if byMethod == nil {
		byMethod = make(map[string]bool)
		cache[definition] = byMethod
	}
	key := overrideMethodsKey(methods)
	if prior, known := byMethod[key]; known {
		return prior
	}
	declarations := map[*ast.Node]bool{definition: true}
	declared := definition
	for ast.IsClassDeclaration(declared) {
		parent := ast.GetExtendsHeritageClauseElement(declared)
		if parent == nil {
			break
		}
		ancestor := perfanalysis.InitializerOf(tsx.Unreparse(parent.Expression()), typeChecker)
		if ancestor == nil || declarations[ancestor] {
			break
		}
		declarations[ancestor] = true
		declared = ancestor
	}
	targetsModel := func(expression *ast.Node) bool {
		unwrapped := sharedmisc.UnwrapExpression(expression)
		if unwrapped == nil {
			unwrapped = expression
		} else if declarations[perfanalysis.InitializerOf(unwrapped, typeChecker)] {
			return true
		}
		return perfanalysis.DeclaredInPackage(context.FS(), unwrapped, typeChecker, packages)
	}
	targetsPrototype := func(owner *ast.Node) bool {
		prototype := constAliasRoot(owner, typeChecker)
		if prototype == nil || (!ast.IsPropertyAccessExpression(prototype) && !ast.IsElementAccessExpression(prototype)) {
			return false
		}
		name, _ := coresyntaxast.StaticMemberName(prototype)
		return name == "prototype" && targetsModel(tsx.Unreparse(prototype.Expression()))
	}
	overridesStatic := func(owner *ast.Node, method string, known bool) bool {
		return targetsModel(owner) && (!known || methods.Has(method))
	}
	targetsModelOptions := func(expression *ast.Node) bool {
		options := constAliasRoot(expression, typeChecker)
		if options == nil || (!ast.IsPropertyAccessExpression(options) && !ast.IsElementAccessExpression(options)) {
			return false
		}
		name, _ := coresyntaxast.StaticMemberName(options)
		return name == "options" && targetsModel(tsx.Unreparse(options.Expression()))
	}
	overrideContext := modelOverrideContext{
		targetsModel:        targetsModel,
		targetsPrototype:    targetsPrototype,
		targetsModelOptions: targetsModelOptions,
		methods:             methods,
		checker:             typeChecker,
	}
	var overrides func(*ast.Node) bool
	overrides = func(node *ast.Node) bool {
		if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			member := sharedmisc.UnwrapExpression(node.AsBinaryExpression().Left)
			if ast.IsPropertyAccessExpression(member) || ast.IsElementAccessExpression(member) {
				receiver := tsx.Unreparse(member.Expression())
				name, known := coresyntaxast.StaticMemberName(member)
				if targetsPrototype(receiver) || targetsModelOptions(receiver) ||
					(name == "options" && targetsModel(receiver)) || overridesStatic(receiver, name, known) {
					return true
				}
			}
		}
		if ast.IsCallExpression(node) && writesModelConfiguration(node, overrideContext) {
			return true
		}
		return tsx.ForEachChildUntil(node, overrides)
	}
	found := false
	for _, file := range context.Program.TS.SourceFiles() {
		if !file.IsDeclarationFile && overrides(file.AsNode()) {
			found = true
			break
		}
	}
	byMethod[key] = found
	return found
}

// Port of lib/security/vm-xml-parser.ts.
package coreproject

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxLoaderDepth = 8

var loaderParameterName = jsre.MustCompile(`^[a-zA-Z_$][\w$]*$`, "")

// Some CommonJS builds wrap a native ESM import to prevent downlevel rewriting.
// Recognize only the literal forwarding body, never evaluate the loader.
func nativeImport(expression *ast.Node, context *model.SecurityRuleContext) bool {
	loader := secexposure.ResolveConstant(expression, context.Checker, 0)
	if loader.Kind == ast.KindImportKeyword {
		return true
	}
	if !ast.IsNewExpression(loader) || !coresyntaxast.IsUnshadowedGlobal(loader.Expression(), "Function", context.Checker) {
		return false
	}
	loaderArguments := tsx.Arguments(loader)
	if len(loaderArguments) != 2 {
		return false
	}
	parameter, body := loaderArguments[0], loaderArguments[1]
	return ast.IsStringLiteral(parameter) &&
		loaderParameterName.Test(parameter.Text()) &&
		ast.IsStringLiteral(body) &&
		jskit.Trim(body.Text()) == "return import("+parameter.Text()+")"
}

// A lazy import cache must have just one possible value. Reject aliases and writes through it.
func cachedImport(references []*ast.Node) *ast.Node {
	var initializer *ast.Node
	for _, reference := range references {
		binary := tsx.Parent(reference)
		if !ast.IsBinaryExpression(binary) || tsx.Unreparse(binary.AsBinaryExpression().Left) != reference {
			return nil
		}
		operator := binary.AsBinaryExpression().OperatorToken.Kind
		if operator == ast.KindEqualsEqualsToken && binary.AsBinaryExpression().Right.Kind == ast.KindNullKeyword {
			continue
		}
		if initializer != nil || operator != ast.KindEqualsToken {
			return nil
		}
		initializer = binary.AsBinaryExpression().Right
	}
	return initializer
}

func readsParseOption(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	return ast.IsPropertyAccessExpression(parent) && parent.Name().Text() == "ParseOption" && !ast.IsAssignmentTarget(parent)
}

func moduleBinding(identifier *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	declaration := firstDeclaration(sharedmisc.SymbolOf(identifier, context.Checker))
	if declaration == nil || !(ast.IsVariableDeclaration(declaration) || ast.IsNamespaceImport(declaration)) {
		return false
	}
	if !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	references := slices.DeleteFunc(
		coresyntaxast.ReferencesOf(declaration.Name(), context.File.AsNode(), context.Checker),
		func(reference *ast.Node) bool { return reference == identifier },
	)
	allReadParseOption := !slices.ContainsFunc(references, func(reference *ast.Node) bool { return !readsParseOption(reference) })
	if ast.IsNamespaceImport(declaration) {
		return allReadParseOption && importedModuleIs(identifier, context, "libxml2-wasm")
	}
	if declaration.Initializer() != nil && (!coresyntaxast.IsConstDeclaration(declaration) || !allReadParseOption) {
		return false
	}
	source := declaration.Initializer()
	if source == nil {
		source = cachedImport(references)
	}
	return source != nil && xmlModule(source, context, depth+1)
}

// xmlModule: depth is 0 for the first call (the TS default).
func xmlModule(expression *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	if depth > maxLoaderDepth {
		return false
	}
	typeChecker := context.Checker
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsAwaitExpression(value) {
		return xmlModule(value.Expression(), context, depth+1)
	}
	if ast.IsIdentifier(value) {
		return moduleBinding(value, context, depth)
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	callArguments := tsx.Arguments(value)
	if len(callArguments) > 0 {
		specifier := callArguments[0]
		return len(callArguments) == 1 &&
			ast.IsStringLiteral(specifier) &&
			specifier.Text() == "libxml2-wasm" &&
			nativeImport(value.Expression(), context)
	}
	callee := secexposure.ResolveConstant(value.Expression(), typeChecker, 0)
	loader := callee
	if ast.IsIdentifier(callee) {
		loader = astkit.ValueDeclaration(callee, typeChecker)
	}
	if loader == nil || !(ast.IsArrowFunction(loader) || ast.IsFunctionDeclaration(loader)) || len(tsx.Parameters(loader)) > 0 {
		return false
	}
	if ast.IsFunctionDeclaration(loader) &&
		loader.Name() != nil &&
		slices.ContainsFunc(
			coresyntaxast.ReferencesOf(loader.Name(), context.File.AsNode(), typeChecker),
			ast.IsAssignmentTarget,
		) {
		return false
	}
	returned := queryloopsguard.ReturnedExpressions(loader)
	return len(returned) == 1 && xmlModule(returned[0], context, depth+1)
}

func importedModuleIs(identifier *ast.Node, context *model.SecurityRuleContext, module string) bool {
	binding := coresyntaxast.ResolveImportedBinding(identifier, context.Checker, nil)
	return binding != nil && binding.Module == module
}

func createsContext(reference *ast.Node, context *model.SecurityRuleContext) bool {
	call := tsx.Parent(reference)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(call.Expression().Expression(), context.Checker, nil)
	return binding != nil &&
		binding.Module == "vm" &&
		binding.Exported != nil && (*binding.Exported == "default" || *binding.Exported == "*") &&
		call.Expression().Name().Text() == "createContext"
}

// FixedXmlParser is fixedXmlParser.
func FixedXmlParser(receiver *ast.Node, sandbox *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsIdentifier(sandbox) {
		sandboxValue := sandbox
		if declaration := secexposure.VariableDeclarationOf(sandbox, context.Checker); declaration != nil && declaration.Initializer() != nil {
			sandboxValue = declaration.Initializer()
		}
		if !ast.IsObjectLiteralExpression(sandboxValue) {
			return false
		}
	}
	if requestforgeryupload.MayChangeBeforeUse(sandbox, context, sandbox, tsx.Parent(sandbox), func(reference *ast.Node) bool {
		return createsContext(reference, context)
	}) {
		return false
	}
	return xmlModule(receiver, context, 0)
}

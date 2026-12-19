package filesinjection

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Go-only helpers: the TypeScript reads these members inline (`call.arguments`, `node.expression`,
// `ts.skipOuterExpressions(node)`); typescript-go needs a small function for each.

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds, on the expression slot as TypeScript
// holds it (without the casts typescript-go synthesizes in JavaScript files). A nil node stays nil.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}

// unwrap is `unwrapAwaited as unwrap` of exposure/literals.ts, which exposure/frontend-security.ts re-exports.
func unwrap(expression *ast.Node) *ast.Node {
	return secexposure.UnwrapAwaited(tsx.Unreparse(expression))
}

// argumentsOf is `call.arguments` as TypeScript has it; nil where TypeScript has no list (`new X` without arguments).
func argumentsOf(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	unwrapped := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		unwrapped[index] = tsx.Unreparse(argument)
	}
	return unwrapped
}

// elementsOf is `array.elements` as TypeScript has it.
func elementsOf(array *ast.Node) []*ast.Node {
	elements := array.Elements()
	unwrapped := make([]*ast.Node, len(elements))
	for index, element := range elements {
		unwrapped[index] = tsx.Unreparse(element)
	}
	return unwrapped
}

// at is `list[index]`; nil where JavaScript yields undefined.
func at(list []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(list) {
		return nil
	}
	return list[index]
}

// expressionOf is `node.expression` as TypeScript has it.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// initializerOfDeclaration is `declaration.initializer` as TypeScript has it; nil when absent.
func initializerOfDeclaration(declaration *ast.Node) *ast.Node {
	return tsx.Unreparse(declaration.Initializer())
}

// libraryModuleIs is `library?.module === module`.
func libraryModuleIs(library *model.LibraryCall, module string) bool {
	return library != nil && library.Module != nil && *library.Module == module
}

// libraryModule is `library?.module ?? ”`; module names are never empty, so "" stands for undefined.
func libraryModule(library *model.LibraryCall) string {
	if library == nil || library.Module == nil {
		return ""
	}
	return *library.Module
}

// bindingExportedIs is `binding.exported === exported`.
func bindingExportedIs(binding *model.ModuleBinding, exported string) bool {
	return binding.Exported != nil && *binding.Exported == exported
}

// parentOf is `node.parent` as TypeScript has it.
func parentOf(node *ast.Node) *ast.Node {
	return tsx.Parent(node)
}

// stringPointer is the address of a copy of text.
func stringPointer(text string) *string {
	return &text
}

// unreparse is tsx.Unreparse: the expression slot as TypeScript holds it.
func unreparse(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node)
}

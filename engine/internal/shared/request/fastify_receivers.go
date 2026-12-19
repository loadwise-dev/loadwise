// Port of lib/performance/request/fastify-receivers.ts.
package request

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// bindingIndex is BindingIndex of fastify-receivers.ts: a declared name maps to its identifier, or to nil when the
// name is declared more than once (the TS `undefined`).
type bindingIndex = *jskit.Map[string, *ast.Node]

// bindingsByFile is the WeakMap of fastify-receivers.ts. Its value is a pure function of the file, so a memo does.
var bindingsByFile rule.Memo[*ast.SourceFile, bindingIndex]

// A name declared in more than one scope is ambiguous without a checker. Skip it rather than
// mistaking a shadowed parameter, import, or local for a Fastify binding.
func bindingsOf(file *ast.SourceFile) bindingIndex {
	return bindingsByFile.Get(file, func() bindingIndex {
		bindings := jskit.NewMap[string, *ast.Node]()
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if node.Kind == ast.KindIdentifier && isDeclarationName(node) {
				if bindings.Has(node.Text()) {
					bindings.Set(node.Text(), nil)
				} else {
					bindings.Set(node.Text(), node)
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(file.AsNode())
		return bindings
	})
}

func isDeclarationName(node *ast.Node) bool {
	parent := node.Parent
	if parent == nil || parent.Name() != node {
		return false
	}
	switch parent.Kind {
	case ast.KindVariableDeclaration, ast.KindBindingElement, ast.KindParameter, ast.KindImportClause,
		ast.KindImportSpecifier, ast.KindNamespaceImport, ast.KindImportEqualsDeclaration,
		ast.KindEnumDeclaration, ast.KindModuleDeclaration:
		return true
	}
	return ast.IsClassLike(parent) || ast.IsFunctionLike(parent)
}

func importedFastifyFactory(name *ast.Node) bool {
	binding := name.Parent
	if binding.Kind == ast.KindImportClause {
		moduleSpecifier := binding.Parent.ModuleSpecifier()
		return !binding.IsTypeOnly() && ast.IsStringLiteralLike(moduleSpecifier) && moduleSpecifier.Text() == "fastify"
	}
	if binding.Kind != ast.KindImportSpecifier || binding.IsTypeOnly() {
		return false
	}
	clause := binding.Parent.Parent
	moduleSpecifier := clause.Parent.ModuleSpecifier()
	imported := binding.AsImportSpecifier().PropertyName
	if imported == nil {
		imported = binding.Name()
	}
	return !clause.IsTypeOnly() &&
		(imported.Text() == "default" || imported.Text() == "fastify") &&
		ast.IsStringLiteralLike(moduleSpecifier) &&
		moduleSpecifier.Text() == "fastify"
}

func isFastifyRequire(expression *ast.Node, bindings bindingIndex) bool {
	if expression.Kind != ast.KindCallExpression {
		return false
	}
	callee := expression.Expression()
	arguments := tsx.Arguments(expression)
	return callee.Kind == ast.KindIdentifier &&
		callee.Text() == "require" &&
		!bindings.Has("require") &&
		len(arguments) == 1 &&
		ast.IsStringLiteralLike(arguments[0]) &&
		arguments[0].Text() == "fastify"
}

// constantInitializer is constantInitializer of fastify-receivers.ts; nil is undefined.
func constantInitializer(identifier *ast.Node, bindings bindingIndex) *ast.Node {
	binding, _ := bindings.Get(identifier.Text())
	if binding == nil {
		return nil
	}
	declaration := binding.Parent
	if declaration.Kind != ast.KindVariableDeclaration || declaration.Initializer() == nil {
		return nil
	}
	if declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	return ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
}

func createsFastifyInstance(expression *ast.Node, bindings bindingIndex) bool {
	if expression.Kind != ast.KindCallExpression {
		return false
	}
	factory := ast.SkipOuterExpressions(expression.Expression(), ast.OEKAll)
	if isFastifyRequire(factory, bindings) {
		return true
	}
	if factory.Kind != ast.KindIdentifier {
		return false
	}
	binding, _ := bindings.Get(factory.Text())
	if binding != nil && importedFastifyFactory(binding) {
		return true
	}
	initializer := constantInitializer(factory, bindings)
	return initializer != nil && isFastifyRequire(initializer, bindings)
}

// IsProvenFastifyReceiver is isProvenFastifyReceiver of fastify-receivers.ts.
func IsProvenFastifyReceiver(expression *ast.Node) bool {
	receiver := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if receiver.Kind != ast.KindIdentifier && receiver.Kind != ast.KindCallExpression {
		return false
	}
	bindings := bindingsOf(ast.GetSourceFileOfNode(receiver))
	value := receiver
	if receiver.Kind == ast.KindIdentifier {
		value = constantInitializer(receiver, bindings)
	}
	if value == nil || value.Kind != ast.KindCallExpression {
		return false
	}
	method := ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	if method.Kind == ast.KindPropertyAccessExpression && method.Name().Text() == "withTypeProvider" {
		// Fastify returns the same server. Calling through an alias could invoke a replacement method.
		return len(tsx.Arguments(value)) == 0 &&
			!ast.IsOptionalChain(value) &&
			createsFastifyInstance(ast.SkipOuterExpressions(method.Expression(), ast.OEKAll), bindings)
	}
	return createsFastifyInstance(value, bindings)
}

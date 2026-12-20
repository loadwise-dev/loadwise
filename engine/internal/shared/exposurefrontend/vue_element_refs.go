// Port of lib/security/exposure/vue-element-refs.ts.
// A Vue template ref, `const el = ref<HTMLElement | null>(null)`, holds a DOM element. Without `vue` installed `ref`
// returns `any`, so `el.value.innerHTML` resolves to no DOM declaration; the explicit type argument still names the
// element type, and it resolves from the compiler's DOM library.
package exposurefrontend

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

var vueModules = map[string]bool{"vue": true, "@vue/reactivity": true, "@vue/runtime-core": true, "@vue/runtime-dom": true}
var refFactories = map[string]bool{"ref": true, "shallowRef": true}
var domElementType = jsre.MustCompile(`^(?:Element|HTML\w*Element|SVG\w*Element)$`, "")

func isDomElementTypeName(typeNode *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsTypeReferenceNode(typeNode) || !ast.IsIdentifier(typeNode.AsTypeReferenceNode().TypeName) {
		return false
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	if !domElementType.Test(typeName.Text()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(typeName)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !isDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return false
		}
	}
	return true
}

func isNullish(typeNode *ast.Node) bool {
	if typeNode.Kind == ast.KindUndefinedKeyword {
		return true
	}
	return ast.IsLiteralTypeNode(typeNode) && typeNode.AsLiteralTypeNode().Literal.Kind == ast.KindNullKeyword
}

// `HTMLElement`, `HTMLDivElement | null`: every non-nullish member must be a DOM element type.
func namesOnlyDomElements(typeNode *ast.Node, typeChecker *checker.Checker) bool {
	members := []*ast.Node{typeNode}
	if ast.IsUnionTypeNode(typeNode) {
		members = typeNode.AsUnionTypeNode().Types.Nodes
	}
	elements := 0
	for _, member := range members {
		if isNullish(member) {
			continue
		}
		elements++
		if !isDomElementTypeName(member, typeChecker) {
			return false
		}
	}
	return elements > 0
}

func isVueElementRefInitializer(initializer *ast.Node, typeChecker *checker.Checker) bool {
	if initializer == nil {
		return false
	}
	call := securitybindings.StripExpression(initializer)
	if call == nil || !ast.IsCallExpression(call) || len(call.TypeArguments()) != 1 {
		return false
	}
	binding := securitybindings.ImportedFrom(call.Expression(), typeChecker)
	if binding == nil || !vueModules[binding.Module] {
		return false
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	if !refFactories[exported] {
		return false
	}
	return namesOnlyDomElements(call.TypeArguments()[0], typeChecker)
}

// `el.value` (or `el.value!`) where `el` is a const Vue ref typed with a DOM element and its own type is unresolved.
func IsUnresolvedVueElementRef(receiver *ast.Node, typeChecker *checker.Checker) bool {
	access := securitybindings.StripExpression(receiver)
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "value" {
		return false
	}
	if !ast.IsIdentifier(access.Expression()) {
		return false
	}
	if typeChecker.GetTypeAtLocation(access).Flags()&checker.TypeFlagsAny == 0 {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(access.Expression())
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	isConst := ast.GetCombinedNodeFlags(declaration)&ast.NodeFlagsConst != 0
	return isConst && isVueElementRefInitializer(declaration.Initializer(), typeChecker)
}

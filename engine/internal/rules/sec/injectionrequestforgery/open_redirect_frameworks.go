// Port of lib/security/request-forgery/open-redirect-frameworks.ts.
// open-redirect targets of SvelteKit, h3/Nitro, Next's `permanentRedirect` and AdonisJS's redirect
// builder.
package injectionrequestforgery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Imported redirect functions and the position of their target argument.
var redirectExports = map[string]map[string]int{
	"@sveltejs/kit":   {"redirect": 1},
	"next/navigation": {"permanentRedirect": 0},
	// `sendRedirect(event, url)` on h3 1.x and Nitro; `redirect(url)` on h3 2.x.
	"h3":                {"sendRedirect": 1, "redirect": 0},
	"nitropack":         {"sendRedirect": 1},
	"nitropack/runtime": {"sendRedirect": 1},
	// Nuxt's explicit form of its auto-imports.
	"#imports": {"sendRedirect": 1},
}

// AdonisJS `Redirect` builder methods that return the builder; the members are every key of redirectExports.
var redirectMembers = stringSet([]string{"redirect", "permanentRedirect", "sendRedirect"})
var adonisBuilderMethods = stringSet([]string{"withQs", "clearQs", "status"})

// The AdonisJS HTTP context type of each module that exports one (v6+, and v5's IoC alias).
var adonisContextTypes = map[string]string{
	"@adonisjs/core/http":          "HttpContext",
	"@adonisjs/http-server":        "HttpContext",
	"@ioc:Adonis/Core/HttpContext": "HttpContextContract",
}

// isAdonisContextType is `binding !== undefined && adonisContextTypes[binding.module] === binding.exported`: a module
// that is no key reads undefined, which an undefined export equals.
func isAdonisContextType(binding *model.ModuleBinding) bool {
	if binding == nil {
		return false
	}
	expected, known := adonisContextTypes[binding.Module]
	if !known {
		return binding.Exported == nil
	}
	return binding.Exported != nil && *binding.Exported == expected
}

// `response` destructured from a parameter typed as the AdonisJS context, or `ctx.response`.
func isAdonisResponse(receiver *ast.Node, typeChecker *checker.Checker) bool {
	node := strip(receiver)
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text() == "response" && isAdonisContextType(securitybindings.DeclaredTypeImport(node.Expression(), typeChecker))
	}
	if !ast.IsIdentifier(node) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsBindingElement(declaration) {
		return false
	}
	key := declaration.PropertyNameOrName()
	parameter := tsx.Parent(tsx.Parent(declaration))
	var declaredType *ast.Node
	if ast.IsParameterDeclaration(parameter) {
		declaredType = tsx.DeclaredType(parameter)
	}
	return ast.IsIdentifier(key) &&
		key.Text() == "response" &&
		declaredType != nil &&
		ast.IsTypeReferenceNode(declaredType) &&
		ast.IsIdentifier(declaredType.AsTypeReferenceNode().TypeName) &&
		isAdonisContextType(securitybindings.ImportedFrom(declaredType.AsTypeReferenceNode().TypeName, typeChecker))
}

func importedRedirectTarget(callee *ast.Node, call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(callee) {
		memberName, _ := coresyntaxast.StaticMemberName(callee)
		if !redirectMembers[memberName] {
			return nil
		}
	}
	binding := coresyntaxast.ImportedMember(callee, typeChecker)
	if binding == nil || binding.Exported == nil || *binding.Exported == "" {
		return nil
	}
	position, found := redirectExports[binding.Module][*binding.Exported]
	if !found {
		return nil
	}
	return astkit.RawArgument(call, position)
}

// `response.redirect().toPath(url)` and `response.redirect().withQs().toPath(url)`.
func adonisPathTarget(callee *ast.Node, call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "toPath" {
		return nil
	}
	builder := strip(callee.Expression())
	for ast.IsCallExpression(builder) &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(builder.Expression())) &&
		adonisBuilderMethods[tsx.Unreparse(builder.Expression()).Name().Text()] {
		builder = strip(tsx.Unreparse(builder.Expression()).Expression())
	}
	isRedirectBuilder := ast.IsCallExpression(builder) &&
		len(tsx.Arguments(builder)) == 0 &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(builder.Expression())) &&
		tsx.Unreparse(builder.Expression()).Name().Text() == "redirect" &&
		isAdonisResponse(tsx.Unreparse(builder.Expression()).Expression(), typeChecker)
	if isRedirectBuilder {
		return astkit.RawArgument(call, 0)
	}
	return nil
}

// FrameworkRedirectTarget returns the redirect target argument of a framework redirect call, or nil.
func FrameworkRedirectTarget(call *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	callee := strip(tsx.Unreparse(call.Expression()))
	if target := importedRedirectTarget(callee, call, checkerAdapter); target != nil {
		return target
	}
	return adonisPathTarget(callee, call, checkerAdapter)
}

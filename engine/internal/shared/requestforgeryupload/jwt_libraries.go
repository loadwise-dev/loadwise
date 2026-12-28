// Call shapes of the JWT libraries beyond jsonwebtoken: jose builders, fast-jwt factories and
// passport-jwt strategies. Each shape needs import evidence; an unknown receiver matches nothing.
package requestforgeryupload

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const Jose = "jose"
const FastJwt = "fast-jwt"
const passportJwt = "passport-jwt"
const nestPassport = "@nestjs/passport"

// skipOuter is ts.skipOuterExpressions(expression).
func skipOuter(expression *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(expression, ast.OEKAll)
}

// `Name` imported from `module`, or `ns.Name` on a namespace, default or require binding of it.
func isExportOf(expression *ast.Node, module string, name string, typeChecker *checker.Checker) bool {
	target := skipOuter(expression)
	if ast.IsIdentifier(target) {
		binding := securitybindings.ImportedFrom(target, typeChecker)
		return binding != nil && binding.Module == module && binding.Exported != nil && *binding.Exported == name
	}
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != name {
		return false
	}
	namespace := securitybindings.ImportedFrom(skipOuter(tsx.Unreparse(target.Expression())), typeChecker)
	return namespace != nil && namespace.Module == module && namespace.Exported != nil &&
		(*namespace.Exported == "*" || *namespace.Exported == "default")
}

// BuilderChain is the constructor at the root of one unbroken method chain and the methods called on the way.
type BuilderChain struct {
	Construction *ast.Node
	Links        []string
}

// `new SignJWT(p).setA().setB()`: the constructor at the root of one unbroken method chain and the
// methods called on the way. A builder held in a variable can be changed by other statements, so it
// is not a chain.
func builderChain(receiver *ast.Node) *BuilderChain {
	var links []string
	node := skipOuter(receiver)
	for ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
		access := tsx.Unreparse(node.Expression())
		links = append(links, access.Name().Text())
		node = skipOuter(tsx.Unreparse(access.Expression()))
	}
	if ast.IsNewExpression(node) {
		return &BuilderChain{Construction: node, Links: links}
	}
	return nil
}

// JoseBuilderCall is `new <joseClass>(...)....<terminal>(...)` as one chain (nil when it is not one).
func JoseBuilderCall(call *ast.Node, joseClass string, terminal string, context *model.SecurityRuleContext) *BuilderChain {
	if !secexposure.FileMentions(context.File, []string{Jose}) {
		return nil
	}
	callee := skipOuter(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != terminal {
		return nil
	}
	chain := builderChain(tsx.Unreparse(callee.Expression()))
	if chain != nil && isExportOf(tsx.Unreparse(chain.Construction.Expression()), Jose, joseClass, context.Checker) {
		return chain
	}
	return nil
}

// IsUnsecuredJwtDecode is `UnsecuredJWT.decode(token)` from jose.
func IsUnsecuredJwtDecode(call *ast.Node, context *model.SecurityRuleContext) bool {
	if !secexposure.FileMentions(context.File, []string{Jose}) {
		return false
	}
	callee := skipOuter(tsx.Unreparse(call.Expression()))
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "decode" &&
		isExportOf(tsx.Unreparse(callee.Expression()), Jose, "UnsecuredJWT", context.Checker)
}

// FastJwtFactoryCall is the fast-jwt `factory(...)` call that made the function `callee` calls (nil when none).
// `createDecoder()(token)` or `const decode = createDecoder(); decode(token)`.
func FastJwtFactoryCall(callee *ast.Node, factory string, context *model.SecurityRuleContext) *ast.Node {
	if !secexposure.FileMentions(context.File, []string{FastJwt}) {
		return nil
	}
	target := skipOuter(callee)
	if ast.IsIdentifier(target) {
		var declaration *ast.Node
		if symbol := context.Checker.GetSymbolAtLocation(target); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil ||
			!ast.IsVariableDeclaration(declaration) ||
			!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) ||
			declaration.Initializer() == nil {
			return nil
		}
		target = skipOuter(declaration.Initializer())
	}
	if ast.IsCallExpression(target) && IsFastJwtFactory(target, factory, context) {
		return target
	}
	return nil
}

func IsFastJwtFactory(call *ast.Node, factory string, context *model.SecurityRuleContext) bool {
	if !secexposure.FileMentions(context.File, []string{FastJwt}) {
		return false
	}
	name, ok := secexposure.LibraryFunction(call, context, []string{FastJwt})
	return ok && name == factory
}

func isPassportJwtStrategy(expression *ast.Node, typeChecker *checker.Checker) bool {
	return isExportOf(expression, passportJwt, "Strategy", typeChecker)
}

// `extends Strategy` from passport-jwt, or Nest's `extends PassportStrategy(Strategy)`.
func extendsPassportJwtStrategy(heritage *ast.Node, typeChecker *checker.Checker) bool {
	base := skipOuter(heritage)
	if isPassportJwtStrategy(base, typeChecker) {
		return true
	}
	if !ast.IsCallExpression(base) {
		return false
	}
	arguments := base.Arguments()
	return len(arguments) > 0 &&
		isExportOf(tsx.Unreparse(base.Expression()), nestPassport, "PassportStrategy", typeChecker) &&
		isPassportJwtStrategy(arguments[0], typeChecker)
}

// PassportJwtOptions is the options argument of a passport-jwt strategy (nil when none): `new Strategy(options, verify)`
// or the `super(options)` of a class that extends it.
func PassportJwtOptions(node *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if !secexposure.FileMentions(context.File, []string{passportJwt}) {
		return nil
	}
	if ast.IsNewExpression(node) {
		if !isPassportJwtStrategy(tsx.Unreparse(node.Expression()), context.Checker) {
			return nil
		}
		if arguments := tsx.Arguments(node); len(arguments) > 0 {
			return tsx.Unreparse(arguments[0])
		}
		return nil
	}
	if tsx.Unreparse(node.Expression()).Kind != ast.KindSuperKeyword {
		return nil
	}
	owner := tsx.FindAncestor(node, ast.IsClassLike)
	var base *ast.Node
	if owner != nil {
		base = extendedType(owner)
	}
	if base != nil && extendsPassportJwtStrategy(tsx.Unreparse(base.Expression()), context.Checker) {
		if arguments := node.Arguments(); len(arguments) > 0 {
			return tsx.Unreparse(arguments[0])
		}
	}
	return nil
}

// extendedType is the type the class extends, nil where it extends none.
func extendedType(class *ast.Node) *ast.Node {
	heritageClauses := class.ClassLikeData().HeritageClauses
	if heritageClauses == nil {
		return nil
	}
	for _, clause := range heritageClauses.Nodes {
		if clause.AsHeritageClause().Token != ast.KindExtendsKeyword {
			continue
		}
		if types := clause.AsHeritageClause().Types; types != nil && len(types.Nodes) > 0 {
			return types.Nodes[0]
		}
		return nil
	}
	return nil
}

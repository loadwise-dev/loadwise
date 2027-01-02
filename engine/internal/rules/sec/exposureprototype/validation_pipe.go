// nest-validation-without-whitelist: a ValidationPipe that keeps properties the DTO does not
// declare.
package exposureprototype

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ValidationPipeNamespace holds the ValidationPipe checks. Registered in register.go.
var ValidationPipeNamespace model.SecurityCheckModule

const validationPipeRuleId = "nest-validation-without-whitelist"
const nestCommon = "@nestjs/common"
const validationPipe = "ValidationPipe"
const validationPipeMessage = "This `ValidationPipe` keeps properties that the DTO does not declare, so extra fields reach your handlers. Set `whitelist: true` (and `forbidNonWhitelisted: true` to reject them)."
const validationPipeStripsMessage = "This `ValidationPipe` strips undeclared properties. Set `forbidNonWhitelisted: true` to reject requests containing them."
const validationPipeUnrejectedReason = "Unknown properties are stripped but not rejected; set `forbidNonWhitelisted: true` to reject them."

func isValidationPipe(expression *ast.Node, context *model.SecurityRuleContext) bool {
	callee := unwrap(expression)
	if ast.IsIdentifier(callee) {
		binding := securitybindings.ImportedFrom(callee, context.Checker)
		return binding != nil && binding.Module == nestCommon && binding.Exported != nil && *binding.Exported == validationPipe
	}
	member, ok := coresyntaxast.MemberAccess(callee)
	if !ok || member.Name != validationPipe {
		return false
	}
	receiver := unwrap(member.Receiver)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsNamespaceImport(declaration) || declaration.Parent.IsTypeOnly() {
		return false
	}
	specifier := declaration.Parent.Parent.ModuleSpecifier()
	return ast.IsStringLiteral(specifier) && specifier.Text() == nestCommon
}

func validationPipeCheck(node *ast.Node, context *model.SecurityRuleContext) {
	if !isValidationPipe(node.Expression(), context) {
		return
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		context.Report(node, validationPipeRuleId, validationPipeMessage, "", keptPropertiesDetails(node, context))
		return
	}
	options := sharedmisc.SingleUseConstValue(arguments[0], context.Checker, nil)
	if options == nil || !ast.IsObjectLiteralExpression(options) || !secexposure.IsFullyLiteral(options) {
		return
	}
	whitelist, unknown := secexposure.EffectiveDataProperty(options, "whitelist")
	if whitelist == nil && !unknown || whitelist != nil && secexposure.IsFalse(whitelist.Value) {
		context.Report(node, validationPipeRuleId, validationPipeMessage, "", keptPropertiesDetails(node, context))
		return
	}
	if whitelist == nil || !secexposure.IsTrue(whitelist.Value) {
		return
	}
	forbid, forbidUnknown := secexposure.EffectiveDataProperty(options, "forbidNonWhitelisted")
	if forbid == nil && !forbidUnknown || forbid != nil && secexposure.IsFalse(forbid.Value) {
		context.Report(node, validationPipeRuleId, validationPipeStripsMessage, validationPipeUnrejectedReason, nil)
	}
}

// keptPropertiesDetails confirms a pipe that keeps undeclared properties when it is bound to a request body whose DTO
// class-validator checks. A pipe the code calls itself, and a project that validates another way, prove nothing.
func keptPropertiesDetails(node *ast.Node, context *model.SecurityRuleContext) *rule.Object {
	if !validatesRequestDTO(node, context) {
		return nil
	}
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.RequestDTOKeepsExtraFields)
}

func validatesRequestDTO(pipe *ast.Node, context *model.SecurityRuleContext) bool {
	bound := sharedmisc.OutermostExpression(pipe)
	parent := tsx.Parent(bound)
	if ast.IsPropertyAssignment(parent) {
		return isGlobalPipeProvider(parent) && projectHasValidatedBody(context)
	}
	if !ast.IsCallExpression(parent) {
		return false
	}
	callee := unwrap(parent.Expression())
	if member, ok := coresyntaxast.MemberAccess(callee); ok {
		return member.Name == "useGlobalPipes" && projectHasValidatedBody(context)
	}
	if !ast.IsIdentifier(callee) || !ast.IsDecorator(tsx.Parent(parent)) {
		return false
	}
	decorated := tsx.Parent(tsx.Parent(parent))
	switch callee.Text() {
	case "Body":
		return ast.IsParameterDeclaration(decorated) && receivesWholeValidatedBody(decorated, context.Checker) && !stripsGlobally(context)
	case "UsePipes":
		if ast.IsMethodDeclaration(decorated) {
			return hasValidatedBodyParameter(decorated, context.Checker) && !stripsGlobally(context)
		}
		return ast.IsClassDeclaration(decorated) && !stripsGlobally(context) && slices.ContainsFunc(decorated.Members(), func(member *ast.Node) bool {
			return ast.IsMethodDeclaration(member) && hasValidatedBodyParameter(member, context.Checker)
		})
	}
	return false
}

// `{ provide: APP_PIPE, useValue: new ValidationPipe() }`.
func isGlobalPipeProvider(property *ast.Node) bool {
	return slices.ContainsFunc(tsx.Parent(property).Properties(), func(sibling *ast.Node) bool {
		if !ast.IsPropertyAssignment(sibling) {
			return false
		}
		value := unwrap(sibling.Initializer())
		return ast.IsIdentifier(value) && value.Text() == "APP_PIPE"
	})
}

var validatedBodyCache = rule.NewKey[map[string]bool]("sec.validation-pipe.validated-body")

// projectHasValidatedBody looks only in the package that owns the pipe: another app of the workspace has its own.
func projectHasValidatedBody(context *model.SecurityRuleContext) bool {
	root := packageFolder(context, context.File.FileName())
	answers := validatedBodyCache.InProgram(context.Program, func() map[string]bool { return map[string]bool{} })
	if answer, known := answers[root]; known {
		return answer
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsParameterDeclaration(node) && receivesWholeValidatedBody(node, context.Checker) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	answers[root] = anyPackageSource(context, root, func(source *ast.SourceFile) bool {
		return strings.Contains(source.Text(), "@Body") && visit(source.AsNode())
	})
	return answers[root]
}

var strippedGloballyCache = rule.NewKey[map[string]bool]("sec.validation-pipe.stripped-globally")

// stripsGlobally reports whether the app registers a pipe with `whitelist`. Nest runs global pipes first, so the
// properties are gone before a controller's own pipe sees the body.
func stripsGlobally(context *model.SecurityRuleContext) bool {
	root := packageFolder(context, context.File.FileName())
	answers := strippedGloballyCache.InProgram(context.Program, func() map[string]bool { return map[string]bool{} })
	if answer, known := answers[root]; known {
		return answer
	}
	answers[root] = anyPackageSource(context, root, func(source *ast.SourceFile) bool {
		text := source.Text()
		return strings.Contains(text, "whitelist") && (strings.Contains(text, "useGlobalPipes") || strings.Contains(text, "APP_PIPE"))
	})
	return answers[root]
}

func anyPackageSource(context *model.SecurityRuleContext, root string, matches func(source *ast.SourceFile) bool) bool {
	return slices.ContainsFunc(context.Program.TS.GetSourceFiles(), func(source *ast.SourceFile) bool {
		return queryloopsguard.IsProjectSource(source) && matches(source) && packageFolder(context, source.FileName()) == root
	})
}

func packageFolder(context *model.SecurityRuleContext, fileName string) string {
	folder, _ := frontendlifecycle.NearestPackageRoot(context.FS(), tspath.GetDirectoryPath(fileName))
	return folder
}

func hasValidatedBodyParameter(method *ast.Node, typeChecker *checker.Checker) bool {
	return slices.ContainsFunc(tsx.Parameters(method), func(parameter *ast.Node) bool {
		return receivesWholeValidatedBody(parameter, typeChecker)
	})
}

// receivesWholeValidatedBody: a validated body the handler also passes on or spreads. A handler that only reads named
// fields never touches the undeclared ones.
func receivesWholeValidatedBody(parameter *ast.Node, typeChecker *checker.Checker) bool {
	body := tsx.Parent(parameter).Body()
	name := parameter.Name()
	if body == nil || !ast.IsIdentifier(name) || !isValidatedBodyParameter(parameter, typeChecker) {
		return false
	}
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(name, body, typeChecker), func(reference *ast.Node) bool {
		use := sharedmisc.OutermostExpression(reference)
		owner := tsx.Parent(use)
		fieldRead := (ast.IsPropertyAccessExpression(owner) || ast.IsElementAccessExpression(owner)) && owner.Expression() == use
		return !fieldRead && !picksNamedFields(owner)
	})
}

// picksNamedFields: `const { name, email } = dto`, with no rest element.
func picksNamedFields(declaration *ast.Node) bool {
	return ast.IsVariableDeclaration(declaration) && ast.IsObjectBindingPattern(declaration.Name()) &&
		!slices.ContainsFunc(declaration.Name().Elements(), func(element *ast.Node) bool {
			return element.AsBindingElement().DotDotDotToken != nil
		})
}

// isValidatedBodyParameter: `@Body() dto: CreateThingDto`, whole body, whose class has class-validator decorators.
func isValidatedBodyParameter(parameter *ast.Node, typeChecker *checker.Checker) bool {
	isBody := slices.ContainsFunc(parameter.Decorators(), func(decorator *ast.Node) bool {
		expression := unwrap(decorator.Expression())
		if !ast.IsCallExpression(expression) || nodeText(expression.Expression()) != "Body" {
			return false
		}
		first := astkit.Argument(expression, 0)
		return first == nil || !ast.IsStringLiteralLike(first)
	})
	declared := tsx.DeclaredType(parameter)
	if !isBody || declared == nil || !ast.IsTypeReferenceNode(declared) {
		return false
	}
	class := classOf(declared.AsTypeReferenceNode().TypeName, typeChecker)
	return class != nil && hasVisibleValidator(class, typeChecker, dtoInheritanceDepth)
}

// hasVisibleValidator is isValidatedClass without its benefit of the doubt: a base class that cannot be read, such as
// one built from a Zod schema, does not prove class-validator.
func hasVisibleValidator(class *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if hasValidationDecorator(class, typeChecker) {
		return true
	}
	base := ast.GetExtendsHeritageClauseElement(class)
	if base == nil || depth == 0 {
		return false
	}
	parent := classOf(baseClassExpression(tsx.Unreparse(base.Expression())), typeChecker)
	return parent != nil && hasVisibleValidator(parent, typeChecker, depth-1)
}

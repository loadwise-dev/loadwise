package datastoresevidence

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	sessionStoreRuleID  = "session-memory-store"
	expressSession      = "express-session"
	fastifySession      = "@fastify/session"
	sessionStoreMessage = "This session middleware uses an in-process store, so sessions live in process memory: the default store leaks memory, loses every session on restart and cannot share sessions across instances. Pass a shared store such as connect-redis or connect-pg-simple."
)

// Every reported call reaches its package through this file's own imports, so a file that names none of these needs no
// symbol lookups.
var (
	sessionStoreNames = []string{expressSession, fastifySession, adonisSession, "createMemorySessionStorage"}
	namesSessionStore = rule.NewKey[bool]("datastores.names-session-store")
)

func stringLiteralText(specifier *ast.Node) string {
	if ast.IsStringLiteral(specifier) {
		return specifier.Text()
	}
	return ""
}

func requiredModule(initializer *ast.Node) string {
	if initializer == nil {
		return ""
	}
	call := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return ""
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "require" {
		return ""
	}
	arguments := tsx.Arguments(call)
	if len(arguments) > 0 {
		argument := tsx.Unreparse(arguments[0])
		if ast.IsStringLiteralLike(argument) {
			return argument.Text()
		}
	}
	return ""
}

func moduleOfDeclaration(declaration *ast.Node) string {
	switch declaration.Kind {
	case ast.KindImportClause:
		return stringLiteralText(tsx.Parent(declaration).ModuleSpecifier())
	case ast.KindImportSpecifier:
		return stringLiteralText(tsx.Parent(tsx.Parent(tsx.Parent(declaration))).ModuleSpecifier())
	case ast.KindNamespaceImport:
		return stringLiteralText(tsx.Parent(tsx.Parent(declaration)).ModuleSpecifier())
	case ast.KindVariableDeclaration:
		return requiredModule(tsx.Unreparse(declaration.Initializer()))
	case ast.KindImportEqualsDeclaration:
		reference := declaration.AsImportEqualsDeclaration().ModuleReference
		if ast.IsExternalModuleReference(reference) {
			return stringLiteralText(reference.AsExternalModuleReference().Expression)
		}
	}
	return ""
}

// The module a plain identifier was imported or required from, found syntactically so it works
// without type packages.
func importedModuleOf(identifier *ast.Node, context *rule.Context) string {
	if !ast.IsIdentifier(identifier) {
		return ""
	}
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return ""
	}
	return moduleOfDeclaration(symbol.Declarations[0])
}

func isExportedDeclaration(declaration *ast.Node) bool {
	statement := tsx.Parent(tsx.Parent(declaration))
	return ast.IsVariableStatement(statement) && ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0
}

// A shorthand property `{ opts }` resolves to the property symbol, so look up the value it reads.
func referencedSymbol(identifier *ast.Node, context *rule.Context) *ast.Symbol {
	parent := tsx.Parent(identifier)
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
		return context.Checker.GetShorthandAssignmentValueSymbol(parent)
	}
	return context.Checker.GetSymbolAtLocation(identifier)
}

// Any reference besides the middleware argument, or exporting the object, could write
// `options.store` or hand the object to code that does, so the initializer no longer proves what
// the middleware receives.
func hasOtherReferences(reference, declaration *ast.Node, context *rule.Context) bool {
	if isExportedDeclaration(declaration) {
		return true
	}
	symbol := context.Checker.GetSymbolAtLocation(reference)
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(reference).AsNode()).Get(reference.Text())
	return slices.ContainsFunc(references, func(node *ast.Node) bool {
		return node != reference && node != declaration.Name() &&
			(ast.IsExportSpecifier(tsx.Parent(node)) || referencedSymbol(node, context) == symbol)
	})
}

func hasPrototypeProperty(object *ast.Node) bool {
	return slices.ContainsFunc(object.Properties(), func(property *ast.Node) bool {
		name := property.Name()
		return name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) && name.Text() == "__proto__"
	})
}

func resolveObjectLiteral(expression *ast.Node, context *rule.Context) *ast.Node {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(value)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	if tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	if hasOtherReferences(value, declaration, context) {
		return nil
	}
	initializer := ast.SkipOuterExpressions(tsx.Unreparse(declaration.Initializer()), ast.OEKAll)
	if ast.IsObjectLiteralExpression(initializer) {
		return initializer
	}
	return nil
}

// `Object.assign(session, ...)` or `Object.defineProperty(session, ...)` can replace a member in bulk.
func isBulkWriteTo(node *ast.Node, targets map[*ast.Symbol]bool, context *rule.Context) bool {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(node.Expression()), ast.OEKAll)
	objectWriters := []string{"assign", "defineProperty", "defineProperties"}
	if !ast.IsPropertyAccessExpression(callee) || !slices.Contains(objectWriters, callee.Name().Text()) {
		return false
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return false
	}
	written := ast.SkipOuterExpressions(tsx.Unreparse(arguments[0]), ast.OEKAll)
	return ast.IsIdentifier(written) && targets[context.Checker.GetSymbolAtLocation(written)]
}

// `const alias = session` makes `alias.MemoryStore = ...` rewrite the same export.
func withAliases(target *ast.Symbol, sourceFile *ast.Node, context *rule.Context) map[*ast.Symbol]bool {
	targets := make(map[*ast.Symbol]bool)
	if target == nil {
		return targets
	}
	targets[target] = true
	type aliasDeclaration struct {
		name, source *ast.Node
	}
	var declarations []aliasDeclaration
	relmisc.WalkNodes(sourceFile, func(node *ast.Node) bool {
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Initializer() != nil {
			declarations = append(declarations, aliasDeclaration{
				name: node.Name(), source: ast.SkipOuterExpressions(tsx.Unreparse(node.Initializer()), ast.OEKAll),
			})
		}
		return false
	}, nil)
	grew := true
	for grew {
		grew = false
		for _, declaration := range declarations {
			alias := context.Checker.GetSymbolAtLocation(declaration.name)
			if alias == nil || !ast.IsIdentifier(declaration.source) || targets[alias] {
				continue
			}
			if !targets[context.Checker.GetSymbolAtLocation(declaration.source)] {
				continue
			}
			targets[alias] = true
			grew = true
		}
	}
	return targets
}

// A write to `session.MemoryStore`, or to an alias of `session`, anywhere in the file, including
// inside a function that may run first, means the constructor no longer has to be the in-process
// store.
func isMemoryStoreRewritten(receiver *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(receiver) {
		return false
	}
	sourceFile := ast.GetSourceFileOfNode(receiver).AsNode()
	targets := withAliases(context.Checker.GetSymbolAtLocation(receiver), sourceFile, context)
	rewritten := false
	relmisc.WalkNodes(sourceFile, func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			rewritten = isBulkWriteTo(node, targets, context)
		} else if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			member, known := coresyntaxast.StaticMemberName(node)
			base := ast.SkipOuterExpressions(tsx.Unreparse(node.Expression()), ast.OEKAll)
			rewritten = (!known || member == "MemoryStore") && ast.IsIdentifier(base) &&
				targets[context.Checker.GetSymbolAtLocation(base)] && ast.IsAssignmentTarget(node)
		}
		return rewritten
	}, nil)
	return rewritten
}

// `(binding as any) = value` writes the binding through a type-only wrapper.
func outsideTypeWrappers(node *ast.Node) *ast.Node {
	outer := node
	for parent := tsx.Parent(outer); parent != nil; parent = tsx.Parent(outer) {
		if !ast.IsAsExpression(parent) && !ast.IsSatisfiesExpression(parent) && !ast.IsTypeAssertion(parent) {
			break
		}
		outer = parent
	}
	return outer
}

// An imported or destructured `MemoryStore` binding that the file assigns to anywhere, including
// inside a function, may no longer be the express-session class.
func isBindingReassigned(identifier *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(identifier) {
		return false
	}
	target := referencedSymbol(identifier, context)
	reassigned := false
	relmisc.WalkNodes(ast.GetSourceFileOfNode(identifier).AsNode(), func(node *ast.Node) bool {
		reassigned = ast.IsIdentifier(node) && node.Text() == identifier.Text() &&
			ast.IsAssignmentTarget(outsideTypeWrappers(node)) && referencedSymbol(node, context) == target
		return reassigned
	}, nil)
	return reassigned
}

// An explicit `new MemoryStore()` from express-session is the default in-process store.
func isExpressMemoryStore(value *ast.Node, context *rule.Context) bool {
	created := ast.SkipOuterExpressions(value, ast.OEKAll)
	if !ast.IsNewExpression(created) {
		return false
	}
	constructor := ast.SkipOuterExpressions(tsx.Unreparse(created.Expression()), ast.OEKAll)
	isMember := ast.IsPropertyAccessExpression(constructor)
	receiver := constructor
	if isMember {
		receiver = tsx.Unreparse(constructor.Expression())
	}
	binding := securitybindings.ImportedFrom(receiver, context.Checker)
	if binding == nil || binding.Module != expressSession || binding.Exported == nil {
		return false
	}
	if !isMember {
		return *binding.Exported == "MemoryStore" && !isBindingReassigned(constructor, context)
	}
	return constructor.Name().Text() == "MemoryStore" &&
		(*binding.Exported == "*" || *binding.Exported == "default") &&
		!isMemoryStoreRewritten(ast.SkipOuterExpressions(receiver, ast.OEKAll), context)
}

// Only a store that is statically absent, or an explicit MemoryStore, is certain to use memory; a
// spread whose source cannot be resolved may carry a store.
func hasNoStore(optionsArgument *ast.Node, context *rule.Context) bool {
	options := resolveObjectLiteral(optionsArgument, context)
	if options == nil {
		return false
	}
	// A literal `__proto__` can supply an inherited store that own-property analysis cannot see.
	if hasPrototypeProperty(options) {
		return false
	}
	// A getter runs when the middleware reads the option and can reassign `this.store`.
	if slices.ContainsFunc(options.Properties(), ast.IsGetAccessorDeclaration) {
		return false
	}
	if set, known := coresyntaxast.IsEffectivelySet(options, "store", context.Checker); known && !set {
		return true
	}
	store, unknown := coresyntaxast.EffectiveProperty(options, "store", nil, 0)
	if store == nil || unknown || !ast.IsPropertyAssignment(store) {
		return false
	}
	return isExpressMemoryStore(tsx.Unreparse(store.Initializer()), context)
}

func isExpressSession(node *ast.Node, context *rule.Context) bool {
	return importedModuleOf(ast.SkipOuterExpressions(tsx.Unreparse(node.Expression()), ast.OEKAll), context) == expressSession
}

func isFastifySessionRegistration(node *ast.Node, context *rule.Context) bool {
	callee := tsx.Unreparse(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "register" {
		return false
	}
	arguments := tsx.Arguments(node)
	return len(arguments) > 0 && importedModuleOf(ast.SkipOuterExpressions(tsx.Unreparse(arguments[0]), ast.OEKAll), context) == fastifySession
}

func SessionStoreCheck(context *rule.Context, node *ast.Node) {
	if !namesSessionStore.InFile(context, func() bool {
		return slices.ContainsFunc(sessionStoreNames, func(name string) bool { return strings.Contains(context.Text, name) })
	}) {
		return
	}
	checkFrameworkSessionStore(node, context)
	express := isExpressSession(node, context)
	if !express && !isFastifySessionRegistration(node, context) {
		return
	}
	// express-session takes its options first; a fastify plugin takes them second.
	optionsIndex := 0
	if !express {
		optionsIndex = 1
	}
	arguments := tsx.Arguments(node)
	// `session()` with no options is rejected by express-session at runtime; fastify needs a secret,
	// so skip both.
	if len(arguments) <= optionsIndex || !hasNoStore(tsx.Unreparse(arguments[optionsIndex]), context) {
		return
	}
	target := tsx.Unreparse(node.Expression())
	if !express {
		target = tsx.Unreparse(arguments[0])
	}
	var details *rule.Object
	if !seccore.CreateFileContext(context).IsTestSource() && !isNonProductionBranch(node) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.ProcessSessionStore)
	}
	context.Report(target, sessionStoreRuleID, sessionStoreMessage, "", details)
}

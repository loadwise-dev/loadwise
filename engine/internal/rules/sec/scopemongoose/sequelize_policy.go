// `sequelize-scope-unverified`: a static Sequelize model call on a model that `sequelizeScopes`
// protects must pin the configured attribute to the trusted authorization helper. A model with a
// `defaultScope`, or a call through `Model.scope(...)`, is trusted to carry the scope. Needs resolved
// sequelize types.
package scopemongoose

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const sequelizePolicyRuleId = "sequelize-scope-unverified"

var sequelizePackages = []string{"sequelize", "@sequelize/core", "sequelize-typescript"}

var sequelizeScopes = rule.NewKey[scopeTable]("scopemongoose.sequelize-scopes")

var optionCalls = jskit.SetOf("findAll", "findOne", "findAndCountAll", "count", "destroy", "restore", "findOrCreate")

// `Model.max('total', { where })`: the options follow the attribute or values.
var secondOptionCalls = jskit.SetOf("max", "min", "sum", "increment", "decrement", "update")
var sequelizeCreates = jskit.SetOf("create", "bulkCreate")

// sequelizeOperator is `[Op.and]` with `Op` imported from Sequelize.
func sequelizeOperator(name *ast.Node, typeChecker *checker.Checker) (string, bool) {
	node := plain(name)
	if !ast.IsPropertyAccessExpression(node) || !ast.IsIdentifier(expressionOf(node)) {
		return "", false
	}
	var binding *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(expressionOf(node)); symbol != nil && len(symbol.Declarations) > 0 {
		binding = symbol.Declarations[0]
	}
	if binding == nil || !ast.IsImportSpecifier(binding) {
		return "", false
	}
	imported := binding.PropertyName()
	if imported == nil {
		imported = binding.Name()
	}
	if imported.Text() != "Op" {
		return "", false
	}
	specifier := binding.Parent.Parent.Parent.ModuleSpecifier()
	if ast.IsStringLiteral(specifier) && someOf(sequelizePackages, func(candidate string) bool { return candidate == specifier.Text() }) {
		return "[Op." + node.Name().Text() + "]", true
	}
	return "", false
}

func sequelizeSyntax(field string) secmisc.FilterSyntax {
	return secmisc.FilterSyntax{
		FieldKeys:   jskit.NewSet(field),
		And:         "[Op.and]",
		Or:          "[Op.or]",
		Equals:      "[Op.eq]",
		ComputedKey: sequelizeOperator,
	}
}

// sequelizeModelTarget is a model target (mongoose_policy.go has its own). scoped means the model declares or is called
// through a project scope, which this check trusts.
type sequelizeModelTarget struct {
	name   string
	scoped bool
}

func definesDefaultScope(options *ast.Node, typeChecker *checker.Checker) bool {
	entries := secmisc.ObjectEntries(options, typeChecker, nil)
	return entries != nil && entries.Has("defaultScope")
}

// initializesClass reports whether an `init` receiver is the class itself: its name, or `this`/`super` in one of its
// static members.
func initializesClass(receiver *ast.Node, declaration *ast.Node) bool {
	if receiver.Kind == ast.KindThisKeyword || receiver.Kind == ast.KindSuperKeyword {
		member := ast.GetThisContainer(receiver, false, false)
		return member != nil && member.Parent == declaration &&
			(ast.IsClassStaticBlockDeclaration(member) || ast.HasSyntacticModifier(member, ast.ModifierFlagsStatic))
	}
	name := declaration.Name()
	return name != nil && ast.IsIdentifier(receiver) && receiver.Text() == name.Text()
}

// classHasDefaultScope is `Invoice.init(attributes, { defaultScope })` in the model's file, or `@DefaultScope(...)`.
func classHasDefaultScope(declaration *ast.Node, typeChecker *checker.Checker) bool {
	if someOf(perfanalysis.DecoratorsOf(declaration), func(decorator *ast.Node) bool {
		call := perfanalysis.DecoratorCall(decorator)
		return call != nil && call.Name == "DefaultScope"
	}) {
		return true
	}
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsCallExpression(node) &&
			ast.IsPropertyAccessExpression(expressionOf(node)) &&
			expressionOf(node).Name().Text() == "init" &&
			initializesClass(expressionOf(expressionOf(node)), declaration) &&
			definesDefaultScope(argumentAt(tsx.Arguments(node), 1), typeChecker) {
			found = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(ast.GetSourceFileOfNode(declaration).AsNode())
	return found
}

func sequelizePolicyModelTarget(receiver *ast.Node, typeChecker *checker.Checker) *sequelizeModelTarget {
	node := plain(receiver)
	// `Invoice.scope('tenant').findAll()` applies a project scope; `unscoped()` removes the default one.
	if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(expressionOf(node)) {
		step := expressionOf(node).Name().Text()
		var inner *sequelizeModelTarget
		if step == "scope" || step == "unscoped" {
			inner = sequelizePolicyModelTarget(expressionOf(expressionOf(node)), typeChecker)
		}
		// Sequelize also clears the default scope with scope() or scope(null).
		scoped := step == "scope" && someOf(tsx.Arguments(node), func(argument *ast.Node) bool {
			value := plain(argument)
			return value.Kind != ast.KindNullKeyword &&
				!(ast.IsIdentifier(value) && value.Text() == "undefined") &&
				!(ast.IsArrayLiteralExpression(value) && len(value.Elements()) == 0)
		})
		if inner == nil {
			return nil
		}
		return &sequelizeModelTarget{name: inner.name, scoped: scoped}
	}
	// `db.Invoice.findAll()` names the model by the member of a module that collects them.
	if ast.IsPropertyAccessExpression(node) {
		node = node.Name()
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	declaration := secmisc.ResolvedDeclaration(node, typeChecker)
	if declaration != nil && ast.IsClassDeclaration(declaration) && declaration.Name() != nil {
		return &sequelizeModelTarget{name: declaration.Name().Text(), scoped: classHasDefaultScope(declaration, typeChecker)}
	}
	// `const Invoice = sequelize.define('Invoice', attributes, options)`.
	var initializer *ast.Node
	if declaration != nil {
		initializer = plain(declaredValue(declaration, typeChecker))
	}
	if initializer != nil &&
		ast.IsCallExpression(initializer) &&
		ast.IsPropertyAccessExpression(expressionOf(initializer)) &&
		expressionOf(initializer).Name().Text() == "define" {
		arguments := tsx.Arguments(initializer)
		if name, _ := stringValue(argumentAt(arguments, 0)); name != "" {
			return &sequelizeModelTarget{name: name, scoped: definesDefaultScope(argumentAt(arguments, 2), typeChecker)}
		}
	}
	return nil
}

func sequelizePolicyMissingEvidence(operation string, args []*ast.Node, scope *scopePolicy, context *model.SecurityRuleContext) string {
	typeChecker := context.Checker
	if !context.StrictNullChecks() {
		return "Enable strictNullChecks to verify the scope value."
	}
	if operation == "findByPk" {
		return "A primary key lookup does not prove the scope. Use findOne with the key and the scoped attribute."
	}
	if sequelizeCreates[operation] {
		data := plain(argumentAt(args, 0))
		rows := []*ast.Node{data}
		if operation == "bulkCreate" && data != nil && ast.IsArrayLiteralExpression(data) {
			rows = data.Elements()
		}
		valid := operation == "create" || (data != nil && ast.IsArrayLiteralExpression(data))
		if !valid || len(rows) == 0 || !everyOf(rows, func(row *ast.Node) bool {
			return secmisc.ScopedDocument(row, scope.policy, typeChecker, true)
		}) {
			return "Each created row needs the scoped attribute set by the configured authorization function."
		}
		return ""
	}
	optionsArgument := argumentAt(args, 0)
	if secondOptionCalls[operation] {
		optionsArgument = argumentAt(args, 1)
	}
	options := secmisc.ObjectEntries(optionsArgument, typeChecker, nil)
	if options == nil {
		return "Use explicit query options so the scope can be checked."
	}
	if options.Has("include") {
		return "The query includes associations. Verify their scope separately."
	}
	where, _ := options.Get("where")
	if !secmisc.ScopedFilter(where, scope.policy, typeChecker, sequelizeSyntax(scope.Field)) {
		return "Constrain where." + scope.Field + " to the scalar returned by the configured authorization function."
	}
	defaults, _ := options.Get("defaults")
	if operation == "findOrCreate" && defaults != nil && !secmisc.ScopedDocument(defaults, scope.policy, typeChecker, false) {
		return "Verify the creation defaults preserve the authorized scope."
	}
	if operation == "update" && !secmisc.ScopedDocument(argumentAt(args, 0), scope.policy, typeChecker, false) {
		return "Verify the update preserves the authorized scope with explicit values."
	}
	return ""
}

func sequelizePolicyCheck(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, sequelizeScopes, "sequelizeScopes")
	operation := methodName(call)
	receiver := secmisc.ReceiverOf(call)
	if scopes == nil || operation == "" || receiver == nil || ast.IsOptionalChain(call) {
		return
	}
	if !(optionCalls[operation] || secondOptionCalls[operation] || sequelizeCreates[operation] || operation == "findByPk") {
		return
	}
	access := expressionOf(call)
	name := access
	if ast.IsPropertyAccessExpression(access) {
		name = access.Name()
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), name, context.Checker, sequelizePackages) {
		return
	}
	target := sequelizePolicyModelTarget(receiver, context.Checker)
	if target == nil || target.scoped || !scopes.hasOwn(target.name) {
		return
	}
	detail := sequelizePolicyMissingEvidence(operation, tsx.Arguments(call), scopes[target.name], context)
	if detail != "" {
		context.Report(name, sequelizePolicyRuleId, secmisc.ScopeMessage(target.name, detail), "", nil)
	}
}

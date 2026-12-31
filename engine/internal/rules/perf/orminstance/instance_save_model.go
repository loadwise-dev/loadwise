package orminstance

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func hasEffectiveProperty(object *ast.Node, key string) bool {
	property, unknown := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	return unknown || property != nil
}

func changesOption(options *ast.Node, key string, expected ast.Kind) bool {
	if options == nil {
		return false
	}
	if !ast.IsObjectLiteralExpression(options) {
		return true
	}
	property, unknown := coresyntaxast.EffectiveProperty(options, key, nil, 0)
	if unknown || (property != nil && !ast.IsPropertyAssignment(property)) {
		return true
	}
	return property != nil && sharedmisc.UnwrapExpression(property.Initializer()).Kind != expected
}

func sequelizeConstructor(receiver *ast.Node, context *rule.Context) *ast.Node {
	creation := receiver
	if !ast.IsNewExpression(receiver) {
		creation = perfanalysis.InitializerOf(receiver, context.Checker)
	}
	if creation != nil && ast.IsNewExpression(creation) &&
		perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(creation.Expression()), context.Checker, sequelizePackages) {
		return creation
	}
	return nil
}

func environmentUrl(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator != ast.KindQuestionQuestionToken && operator != ast.KindBarBarToken {
			return false
		}
		_, literal := perfanalysis.StringValue(sharedmisc.UnwrapExpression(binary.Right))
		return literal && environmentUrl(binary.Left, typeChecker)
	}
	if !ast.IsPropertyAccessExpression(value) && !ast.IsElementAccessExpression(value) {
		return false
	}
	environment := sharedmisc.UnwrapExpression(value.Expression())
	if !ast.IsPropertyAccessExpression(environment) && !ast.IsElementAccessExpression(environment) {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(environment)
	return name == "env" && coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(environment.Expression()), "process", typeChecker)
}

func isGlobalDefaultsPath(target, creation *ast.Node, typeChecker *checker.Checker) bool {
	var path []*string
	visited := make(map[*ast.Node]bool)
	receiver := constAliasRoot(target, typeChecker)
	for receiver != nil && (ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver)) {
		if visited[receiver] {
			return false
		}
		visited[receiver] = true
		var key *string
		if name, known := coresyntaxast.StaticMemberName(receiver); known {
			key = &name
		}
		path = append(path, key)
		receiver = constAliasRoot(receiver.Expression(), typeChecker)
	}
	slices.Reverse(path)
	if len(path) == 0 || path[0] == nil || *path[0] != "options" {
		return false
	}
	if len(path) > 1 && path[1] != nil && *path[1] != "define" && *path[1] != "hooks" {
		return false
	}
	return receiver == creation || (receiver != nil && perfanalysis.InitializerOf(receiver, typeChecker) == creation)
}

func writesGlobalDefaults(creation, initialization *ast.Node, context *rule.Context) bool {
	statement := tsx.FindAncestor(initialization, ast.IsStatement)
	if statement == nil {
		return false
	}
	block := tsx.Parent(statement)
	if block == nil || (!ast.IsBlock(block) && !ast.IsSourceFile(block)) {
		return false
	}
	initializationSource := ast.GetSourceFileOfNode(initialization)
	sources := sourcesWithSetup([]*ast.SourceFile{initializationSource, ast.GetSourceFileOfNode(creation)}, context.Checker)
	statements := tsx.Statements(block)
	end := slices.Index(statements, statement)
	if end < 0 {
		end = max(0, len(statements)-1)
	}
	earlierStatements := slices.Clone(statements[:end])
	for _, source := range sources {
		if source != initializationSource {
			earlierStatements = append(earlierStatements, tsx.Statements(source.AsNode())...)
		}
	}
	for _, earlier := range earlierStatements {
		if writesSequelizeSetup(earlier, creation, context) {
			return true
		}
		if !ast.IsExpressionStatement(earlier) {
			continue
		}
		call := sharedmisc.UnwrapExpression(earlier.Expression())
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
			continue
		}
		symbol := perfanalysis.ResolvedSymbol(tsx.Unreparse(call.Expression()), context.Checker)
		if symbol == nil {
			continue
		}
		definition := symbol.ValueDeclaration
		if definition == nil || !ast.IsFunctionDeclaration(definition) ||
			ast.GetSourceFileOfNode(definition) != ast.GetSourceFileOfNode(earlier) || definition.Body() == nil {
			continue
		}
		for _, member := range tsx.Statements(definition.Body()) {
			if writesSequelizeSetup(member, creation, context) {
				return true
			}
		}
	}
	return false
}

func writesSequelizeSetup(statement, creation *ast.Node, context *rule.Context) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	expression := sharedmisc.UnwrapExpression(statement.Expression())
	if ast.IsCallExpression(expression) {
		return passesSequelizeOwner(expression, creation, context) || reflectivelyWritesDefaults(expression, creation, context.Checker)
	}
	return ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		isGlobalDefaultsPath(expression.AsBinaryExpression().Left, creation, context.Checker)
}

func passesSequelizeOwner(call, creation *ast.Node, context *rule.Context) bool {
	receiver := sharedmisc.UnwrapExpression(call.Expression())
	// The package initializer consumes { sequelize } as its expected connection option.
	if receiver != nil && (ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver)) {
		if name, _ := coresyntaxast.StaticMemberName(receiver); name == "init" &&
			perfanalysis.DeclaredInPackage(context.FS(), receiver, context.Checker, sequelizePackages) {
			return false
		}
	}
	for _, argument := range tsx.Arguments(call) {
		if configurationArgumentHasOwner(argument, context.Checker, func(value *ast.Node) bool {
			return value == creation || perfanalysis.InitializerOf(value, context.Checker) == creation
		}) {
			return true
		}
	}
	return false
}

func reflectivelyWritesDefaults(call, creation *ast.Node, typeChecker *checker.Checker) bool {
	target := astkit.Argument(call, 0)
	if target == nil || !isGlobalDefaultsPath(target, creation, typeChecker) {
		return false
	}
	method := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(method) && !ast.IsElementAccessExpression(method) {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(method)
	owner := tsx.Unreparse(method.Expression())
	return ((name == "assign" || name == "defineProperty" || name == "defineProperties") &&
		coresyntaxast.IsUnshadowedGlobal(owner, "Object", typeChecker)) ||
		((name == "set" || name == "defineProperty") && coresyntaxast.IsUnshadowedGlobal(owner, "Reflect", typeChecker))
}

func hasOpaqueOrGlobalDefaults(receiver, initialization *ast.Node, context *rule.Context) bool {
	creation := sequelizeConstructor(receiver, context)
	if creation == nil || writesGlobalDefaults(creation, initialization, context) {
		return true
	}
	arguments := tsx.Arguments(creation)
	// The older three-argument constructor takes database, username and password.
	if len(arguments) == 0 || len(arguments) == 3 {
		return false
	}
	options := sharedmisc.UnwrapExpression(arguments[len(arguments)-1])
	if _, literal := perfanalysis.StringValue(options); options == nil || literal {
		return false
	}
	optionType := context.Checker.GetTypeAtLocation(options)
	if optionType.Flags()&checker.TypeFlagsStringLike != 0 || environmentUrl(options, context.Checker) {
		return false
	}
	if !ast.IsObjectLiteralExpression(options) || hasEffectiveProperty(options, "hooks") {
		return true
	}
	defaults, unknown := coresyntaxast.EffectiveProperty(options, "define", nil, 0)
	if unknown || (defaults != nil && !ast.IsPropertyAssignment(defaults)) {
		return true
	}
	if defaults == nil {
		return false
	}
	value := sharedmisc.UnwrapExpression(defaults.Initializer())
	if !ast.IsObjectLiteralExpression(value) {
		return true
	}
	for _, key := range []string{"defaultScope", "getterMethods", "hooks", "paranoid", "setterMethods", "timestamps", "validate", "version"} {
		if hasEffectiveProperty(value, key) {
			return true
		}
	}
	return false
}

func spreadAttributes(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	spread := localDefinition(expression, typeChecker)
	if spread != nil && ast.IsObjectLiteralExpression(spread) {
		return spread
	}
	return nil
}

func hasOpaqueSequelizeValidation(attributes *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	if visited == nil {
		visited = make(map[*ast.Node]bool)
	}
	if visited[attributes] {
		return true
	}
	visited[attributes] = true
	defer delete(visited, attributes)
	for _, property := range attributes.Properties() {
		if ast.IsSpreadAssignment(property) {
			spread := spreadAttributes(property.Expression(), typeChecker)
			if spread == nil || hasOpaqueSequelizeValidation(spread, typeChecker, visited) {
				return true
			}
			continue
		}
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		value := sharedmisc.UnwrapExpression(property.Initializer())
		if ast.IsObjectLiteralExpression(value) && hasEffectiveProperty(value, "validate") {
			return true
		}
	}
	return false
}

func evaluatedImport(statement *ast.Node, typeChecker *checker.Checker) bool {
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil {
		return true
	}
	if clause.IsTypeOnly() {
		return false
	}
	var names []*ast.Node
	if clause.Name() != nil {
		names = append(names, clause.Name())
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings != nil && ast.IsNamedImports(bindings) {
		for _, element := range bindings.Elements() {
			if !element.IsTypeOnly() {
				names = append(names, element.Name())
			}
		}
	} else if bindings != nil && bindings.Name() != nil {
		names = append(names, bindings.Name())
	}
	known := make(map[*ast.Symbol]bool)
	texts := make(map[string]bool)
	for _, name := range names {
		texts[name.Text()] = true
		if symbol := perfanalysis.ResolvedSymbol(name, typeChecker); symbol != nil {
			known[symbol] = true
		}
	}
	var runtimeReference func(*ast.Node) bool
	runtimeReference = func(node *ast.Node) bool {
		if ast.IsTypeNode(node) || ast.IsImportDeclaration(node) {
			return false
		}
		if ast.IsIdentifier(node) && texts[node.Text()] && known[perfanalysis.ResolvedSymbol(node, typeChecker)] {
			return true
		}
		return tsx.ForEachChildUntil(node, runtimeReference)
	}
	return tsx.ForEachChildUntil(ast.GetSourceFileOfNode(statement).AsNode(), runtimeReference)
}

func sourcesWithSetup(roots []*ast.SourceFile, typeChecker *checker.Checker) []*ast.SourceFile {
	seen := make(map[*ast.SourceFile]bool)
	var sources []*ast.SourceFile
	for _, root := range roots {
		if !seen[root] {
			sources = append(sources, root)
			seen[root] = true
		}
	}
	// The JavaScript set iterator also visits sources added during iteration.
	for index := 0; index < len(sources); index++ {
		for _, statement := range tsx.Statements(sources[index].AsNode()) {
			if !ast.IsImportDeclaration(statement) {
				continue
			}
			symbol := typeChecker.GetSymbolAtLocation(statement.AsImportDeclaration().ModuleSpecifier)
			if symbol == nil || len(symbol.Declarations) == 0 || !ast.IsSourceFile(symbol.Declarations[0]) {
				continue
			}
			imported := symbol.Declarations[0].AsSourceFile()
			if !imported.IsDeclarationFile && !seen[imported] && evaluatedImport(statement, typeChecker) {
				sources = append(sources, imported)
				seen[imported] = true
			}
		}
	}
	return sources
}

func localDefinition(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(argument)
	if value == nil || !ast.IsIdentifier(value) {
		return value
	}
	symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
	initializer := sharedmisc.ConstInitializer(value, typeChecker)
	if initializer == nil || !ast.IsObjectLiteralExpression(initializer) || symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value) || declaration.Pos() >= value.Pos() {
		return nil
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) || ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return nil
	}
	var otherReference func(*ast.Node) bool
	otherReference = func(node *ast.Node) bool {
		if node != value && node != declaration.Name() && ast.IsIdentifier(node) &&
			node.Text() == value.Text() && perfanalysis.ResolvedSymbol(node, typeChecker) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(node, otherReference)
	}
	if !otherReference(ast.GetSourceFileOfNode(value).AsNode()) {
		return initializer
	}
	return nil
}

type sequelizeModelDefinition struct {
	attributes, options *ast.Node
}

func sequelizeDefinition(model *ast.Node, context *rule.Context) *sequelizeModelDefinition {
	typeChecker := context.Checker
	declaration := perfanalysis.InitializerOf(model, typeChecker)
	if declaration == nil {
		return nil
	}
	if !ast.IsClassDeclaration(declaration) {
		if !ast.IsCallExpression(declaration) {
			return nil
		}
		callee := tsx.Unreparse(declaration.Expression())
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "define" ||
			!perfanalysis.DeclaredInPackage(context.FS(), callee, typeChecker, sequelizePackages) ||
			hasOpaqueOrGlobalDefaults(tsx.Unreparse(callee.Expression()), declaration, context) {
			return nil
		}
		attributes := localDefinition(astkit.Argument(declaration, 1), typeChecker)
		options := sharedmisc.UnwrapExpression(astkit.Argument(declaration, 2))
		if attributes != nil && ast.IsObjectLiteralExpression(attributes) {
			return &sequelizeModelDefinition{attributes: attributes, options: options}
		}
		return nil
	}
	if len(perfanalysis.DecoratorsOf(declaration)) > 0 {
		return nil
	}
	var definition *sequelizeModelDefinition
	sources := sourcesWithSetup([]*ast.SourceFile{ast.GetSourceFileOfNode(declaration), ast.GetSourceFileOfNode(model)}, typeChecker)
	for _, source := range sources {
		for _, statement := range tsx.Statements(source.AsNode()) {
			if !ast.IsExpressionStatement(statement) {
				continue
			}
			call := sharedmisc.UnwrapExpression(statement.Expression())
			if !ast.IsCallExpression(call) {
				continue
			}
			callee := tsx.Unreparse(call.Expression())
			if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "init" ||
				perfanalysis.InitializerOf(tsx.Unreparse(callee.Expression()), typeChecker) != declaration {
				continue
			}
			attributes := localDefinition(astkit.Argument(call, 0), typeChecker)
			options := sharedmisc.UnwrapExpression(astkit.Argument(call, 1))
			var owner *ast.Node
			var unknown bool
			if options != nil && ast.IsObjectLiteralExpression(options) {
				owner, unknown = coresyntaxast.EffectiveProperty(options, "sequelize", nil, 0)
			}
			instance := configurationPropertyValue(owner, typeChecker)
			if definition != nil || ((owner != nil || unknown) && (instance == nil || hasOpaqueOrGlobalDefaults(instance, call, context))) ||
				!perfanalysis.DeclaredInPackage(context.FS(), callee, typeChecker, sequelizePackages) ||
				attributes == nil || !ast.IsObjectLiteralExpression(attributes) {
				return nil
			}
			definition = &sequelizeModelDefinition{attributes: attributes, options: options}
		}
	}
	return definition
}

func isPlainMongooseAttribute(attribute *ast.Node, typeChecker *checker.Checker) bool {
	if attribute == nil {
		return false
	}
	value := attribute
	if ast.IsObjectLiteralExpression(attribute) {
		property, unknown := coresyntaxast.EffectiveProperty(attribute, "type", nil, 0)
		if unknown || (property != nil && !ast.IsPropertyAssignment(property)) {
			return false
		}
		if property != nil {
			value = sharedmisc.UnwrapExpression(property.Initializer())
		}
	}
	if value == nil || !ast.IsIdentifier(value) {
		return false
	}
	switch value.Text() {
	case "String", "Number", "Boolean", "Date":
		return coresyntaxast.IsUnshadowedGlobal(value, value.Text(), typeChecker)
	}
	return false
}

func hasSinglePrimaryKey(attributes *ast.Node, typeChecker *checker.Checker) bool {
	primaryKeys := 0
	for _, property := range attributes.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		attribute := sharedmisc.UnwrapExpression(property.Initializer())
		if attribute == nil {
			return false
		}
		if !ast.IsObjectLiteralExpression(attribute) {
			if attributeKind(attribute, typeChecker) == "" {
				return false
			}
			continue
		}
		primaryKey, unknown := coresyntaxast.EffectiveProperty(attribute, "primaryKey", nil, 0)
		if unknown || (primaryKey != nil && !ast.IsPropertyAssignment(primaryKey)) {
			return false
		}
		if primaryKey == nil {
			continue
		}
		kind := sharedmisc.UnwrapExpression(primaryKey.Initializer()).Kind
		if kind == ast.KindFalseKeyword {
			continue
		}
		if kind != ast.KindTrueKeyword || primaryKeys > 0 {
			return false
		}
		primaryKeys++
	}
	return primaryKeys == 1
}

func mongoosePlugin(callee *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		if name, _ := coresyntaxast.StaticMemberName(callee); name != "plugin" {
			return false
		}
		owner := tsx.Unreparse(callee.Expression())
		binding := coresyntaxast.ResolveImportedBinding(owner, typeChecker, nil)
		return (binding != nil && binding.Module == "mongoose") ||
			perfanalysis.TypeFromPackage(typeChecker.GetTypeAtLocation(owner), []string{"mongoose"}, []string{"Connection", "Mongoose"})
	}
	binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, nil)
	return binding != nil && binding.Module == "mongoose" && binding.Exported != nil && *binding.Exported == "plugin"
}

var globalPlugins = rule.NewKey[bool]("R-perf-orm-instance.globalPlugins")
var pluginPattern = jsre.MustCompile(`\bplugin\b`, "")

// registersMongoosePlugin reports whether the call is mongoose.plugin, directly, through call or apply, or through an
// alias or a bound copy of it.
func registersMongoosePlugin(call *ast.Node, typeChecker *checker.Checker) bool {
	invocation := sharedmisc.UnwrapExpression(call.Expression())
	callee := invocation
	if ast.IsPropertyAccessExpression(invocation) || ast.IsElementAccessExpression(invocation) {
		if method, _ := coresyntaxast.StaticMemberName(invocation); method == "call" || method == "apply" {
			callee = sharedmisc.UnwrapExpression(invocation.Expression())
		}
	}
	if mongoosePlugin(callee, typeChecker) {
		return true
	}
	var alias *ast.Node
	if ast.IsIdentifier(callee) {
		alias = sharedmisc.ConstInitializer(callee, typeChecker)
	}
	if alias != nil && mongoosePlugin(alias, typeChecker) {
		return true
	}
	if alias == nil || !ast.IsCallExpression(alias) {
		return false
	}
	bind := sharedmisc.UnwrapExpression(alias.Expression())
	if !ast.IsPropertyAccessExpression(bind) && !ast.IsElementAccessExpression(bind) {
		return false
	}
	name, _ := coresyntaxast.StaticMemberName(bind)
	return name == "bind" && mongoosePlugin(sharedmisc.UnwrapExpression(bind.Expression()), typeChecker)
}

func hasGlobalMongoosePlugins(context *rule.Context) bool {
	return globalPlugins.InProgram(context.Program, func() bool {
		typeChecker := context.Checker
		var register func(*ast.Node) bool
		register = func(node *ast.Node) bool {
			if ast.IsCallExpression(node) && registersMongoosePlugin(node, typeChecker) {
				return true
			}
			return tsx.ForEachChildUntil(node, register)
		}
		for _, file := range context.Program.TS.SourceFiles() {
			if !file.IsDeclarationFile && pluginPattern.Test(file.Text()) && register(file.AsNode()) {
				return true
			}
		}
		return false
	})
}

// A field descriptor can be declared outside the schema, including in another file.
func referencedDescriptor(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if typeChecker == nil {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(node) {
		return sharedmisc.ConstInitializer(node.Name(), typeChecker)
	}
	var value *ast.Node
	if ast.IsPropertyAssignment(node) {
		value = sharedmisc.UnwrapExpression(node.Initializer())
	} else if tsx.Parent(node) != nil && ast.IsArrayLiteralExpression(tsx.Parent(node)) {
		value = sharedmisc.UnwrapExpression(node)
	}
	if value == nil || (!ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value)) {
		return nil
	}
	return perfanalysis.InitializerOf(value, typeChecker)
}

func hasDocumentValidation(fields *ast.Node, typeChecker *checker.Checker) bool {
	visited := make(map[*ast.Node]bool)
	var findRequired func(*ast.Node) bool
	findRequired = func(node *ast.Node) bool {
		if referenced := referencedDescriptor(node, typeChecker); referenced != nil &&
			(ast.IsObjectLiteralExpression(referenced) || ast.IsArrayLiteralExpression(referenced) || ast.IsNewExpression(referenced)) {
			if visited[referenced] {
				return false
			}
			visited[referenced] = true
			return findRequired(referenced)
		}
		if ast.IsSpreadAssignment(node) {
			spread := spreadAttributes(node.Expression(), typeChecker)
			if spread == nil || visited[spread] {
				return true
			}
			visited[spread] = true
			found := tsx.ForEachChildUntil(spread, findRequired)
			delete(visited, spread)
			return found
		}
		if node != fields && ast.IsObjectLiteralExpression(node) {
			if changesOption(node, "required", ast.KindFalseKeyword) {
				return true
			}
			for _, key := range []string{"enum", "match", "min", "max", "minlength", "maxlength", "minLength", "maxLength", "validate"} {
				if hasEffectiveProperty(node, key) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, findRequired)
	}
	return findRequired(fields)
}

var modelVirtuals = rule.NewKey[map[*ast.Node]map[string]bool]("R-perf-orm-instance.modelVirtuals")

type mongooseModelDefinition struct {
	fields            *ast.Node
	timestampsEnabled bool
	virtuals          map[string]bool
}

func mongooseFields(schema *ast.Node, context *rule.Context) *mongooseModelDefinition {
	fields := schema
	timestampsEnabled := false
	if ast.IsNewExpression(schema) {
		constructor := tsx.Unreparse(schema.Expression())
		binding := coresyntaxast.ResolveImportedBinding(constructor, context.Checker, nil)
		importedSchema := binding != nil && binding.Module == "mongoose" && binding.Exported != nil && *binding.Exported == "Schema"
		memberSchema := false
		if ast.IsPropertyAccessExpression(constructor) || ast.IsElementAccessExpression(constructor) {
			name, _ := coresyntaxast.StaticMemberName(constructor)
			memberSchema = name == "Schema" && perfanalysis.DeclaredInPackage(context.FS(), constructor, context.Checker, []string{"mongoose"})
		}
		if !importedSchema && !memberSchema {
			return nil
		}
		options := sharedmisc.UnwrapExpression(astkit.Argument(schema, 1))
		if changesOption(options, "optimisticConcurrency", ast.KindFalseKeyword) ||
			changesOption(options, "validateBeforeSave", ast.KindTrueKeyword) ||
			(options != nil && ast.IsObjectLiteralExpression(options) &&
				(hasEffectiveProperty(options, "shardKey") || hasEffectiveProperty(options, "statics"))) {
			return nil
		}
		timestampsEnabled = changesOption(options, "timestamps", ast.KindFalseKeyword)
		fields = localDefinition(astkit.Argument(schema, 0), context.Checker)
		if fields == nil {
			return nil
		}
	}
	if !ast.IsObjectLiteralExpression(fields) {
		return nil
	}
	return &mongooseModelDefinition{fields: fields, timestampsEnabled: timestampsEnabled}
}

func changesModelSchema(call *ast.Node, isModel, isSchema func(*ast.Node) bool, virtuals map[string]bool) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	expression := tsx.Unreparse(callee.Expression())
	name, _ := coresyntaxast.StaticMemberName(callee)
	if name == "discriminator" && isModel(expression) {
		return true
	}
	if name == "virtual" && isSchema(expression) {
		field, known := perfanalysis.StringValue(astkit.Argument(call, 0))
		if !known {
			return true
		}
		virtuals[field] = true
	}
	switch name {
	case "plugin", "add", "remove", "set", "pre", "post", "loadClass", "method", "static", "path":
		if isSchema(expression) {
			return true
		}
	}
	switch name {
	case "set", "get", "validate", "required":
		if ast.IsCallExpression(expression) {
			path := tsx.Unreparse(expression.Expression())
			if ast.IsPropertyAccessExpression(path) || ast.IsElementAccessExpression(path) {
				method, _ := coresyntaxast.StaticMemberName(path)
				return method == "path" && isSchema(tsx.Unreparse(path.Expression()))
			}
		}
	}
	return false
}

var schemaUsePattern = jsre.MustCompile(`\b(?:schema|virtual|plugin|add|remove|set|pre|post|loadClass|options|methods?|statics?)\b`, "")

func mongooseDefinition(model *ast.Node, context *rule.Context) *mongooseModelDefinition {
	typeChecker := context.Checker
	declaration := perfanalysis.InitializerOf(model, typeChecker)
	if declaration == nil || !ast.IsCallExpression(declaration) ||
		!perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(declaration.Expression()), typeChecker, []string{"mongoose"}) ||
		hasGlobalMongoosePlugins(context) {
		return nil
	}
	argument := sharedmisc.UnwrapExpression(astkit.Argument(declaration, 1))
	schema := argument
	if argument != nil && ast.IsIdentifier(argument) {
		schema = perfanalysis.InitializerOf(argument, typeChecker)
	}
	if schema == nil {
		return nil
	}
	definition := mongooseFields(schema, context)
	if definition == nil {
		return nil
	}
	cached := modelVirtuals.InProgram(context.Program, func() map[*ast.Node]map[string]bool {
		return make(map[*ast.Node]map[string]bool)
	})
	if previous, known := cached[declaration]; known {
		if previous == nil {
			return nil
		}
		definition.virtuals = previous
		return definition
	}
	if hasDocumentValidation(definition.fields, typeChecker) {
		cached[declaration] = nil
		return nil
	}
	virtuals := make(map[string]bool)
	var schemaName, modelName string
	if ast.IsIdentifier(argument) {
		schemaName = argument.Text()
	}
	if ast.IsIdentifier(model) {
		modelName = model.Text()
	}
	isModel := func(expression *ast.Node) bool {
		return perfanalysis.InitializerOf(expression, typeChecker) == declaration
	}
	isSchema := func(expression *ast.Node) bool {
		return expression == schema || perfanalysis.InitializerOf(expression, typeChecker) == schema ||
			(ast.IsPropertyAccessExpression(expression) && expression.Name().Text() == "schema" && isModel(tsx.Unreparse(expression.Expression())))
	}
	// A plugin or helper can register paths the literal schema does not describe.
	var opaqueSchemaUse func(*ast.Node) bool
	opaqueSchemaUse = func(node *ast.Node) bool {
		if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			name, _ := coresyntaxast.StaticMemberName(node)
			if (name == "options" || name == "methods" || name == "statics") && isSchema(tsx.Unreparse(node.Expression())) {
				return true
			}
		}
		if ast.IsCallExpression(node) && node != declaration {
			if changesModelSchema(node, isModel, isSchema, virtuals) {
				return true
			}
			isOwner := func(value *ast.Node) bool {
				return isSchema(value) || (ast.IsIdentifier(value) && isModel(value))
			}
			for _, value := range tsx.Arguments(node) {
				if configurationArgumentHasOwner(value, typeChecker, isOwner) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, opaqueSchemaUse)
	}
	for _, file := range context.Program.TS.SourceFiles() {
		if file.IsDeclarationFile {
			continue
		}
		refersToSchema := (schemaName != "" && strings.Contains(file.Text(), schemaName)) ||
			(modelName != "" && strings.Contains(file.Text(), modelName))
		if !refersToSchema && !schemaUsePattern.Test(file.Text()) {
			continue
		}
		if opaqueSchemaUse(file.AsNode()) {
			cached[declaration] = nil
			return nil
		}
	}
	cached[declaration] = virtuals
	definition.virtuals = virtuals
	return definition
}

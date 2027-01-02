// sequelize-missing-raw: a Sequelize read whose model instances are only returned or serialized,
// where raw: true would skip building them. Modeled on mongoose-missing-lean.
package requestnode2

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	sequelizeRawRuleID          = "sequelize-missing-raw"
	sequelizeRawMaxOptionsDepth = 8
	getterOption                = "get"
	modelBase                   = "Model"
	sequelizeTypescript         = "sequelize-typescript"
	tableDecorator              = "Table"
	defaultImport               = "default"
	namespaceImport             = "*"
	require                     = "require"
	initMethod                  = "init"
	defineMethod                = "define"
	// define(modelName, attributes, options): the definition starts at the attributes.
	defineAttributesIndex = 1
)

func sequelizePackages() []string {
	return []string{"sequelize", sequelizeTypescript, "@sequelize/core"}
}

// The index of the options argument for each read method.
func readOptionsIndex(method string) (int, bool) {
	switch method {
	case "findAll", "findOne", "findAndCountAll":
		return 0, true
	case "findByPk":
		return 1, true
	}
	return 0, false
}

// True only when the options are known and name none of raw, plain or include. Spreads of unknown
// objects, non-literal options and mutated option objects are unknown.
func lacksShapeOptions(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if expression == nil {
		return true
	}
	if depth >= sequelizeRawMaxOptionsDepth {
		return false
	}
	// Any raw or plain value is a deliberate choice, and raw would flatten include rows into dotted
	// keys, so a read that sets any of these is left alone.
	shapeOptions := []string{"raw", "plain", "include"}
	options := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(options) {
		literal := sharedmisc.ConstInitializer(options, typeChecker)
		if literal == nil || !ast.IsObjectLiteralExpression(literal) ||
			requestnode.MayWriteLimit(literal, options, shapeOptions, shapeOptions, typeChecker) {
			return false
		}
		options = literal
	}
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) {
			if !lacksShapeOptions(tsx.Unreparse(property.Expression()), typeChecker, depth+1) {
				return false
			}
			continue
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known || slices.Contains(shapeOptions, name) {
			return false
		}
	}
	return true
}

func isGetterDefinition(node *ast.Node) bool {
	if ast.IsGetAccessorDeclaration(node) {
		return ast.IsClassLike(tsx.Parent(node))
	}
	// attribute.get = getter or attribute['get'] = getter adds a getter to an attribute definition
	// after it is declared.
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		assignment := tsx.Parent(node)
		name, _ := coresyntaxast.StaticMemberName(node)
		return name == getterOption && ast.IsBinaryExpression(assignment) &&
			assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken && tsx.Unreparse(assignment.AsBinaryExpression().Left) == node
	}
	if !ast.IsMethodDeclaration(node) && !ast.IsPropertyAssignment(node) && !ast.IsShorthandPropertyAssignment(node) {
		return false
	}
	name, _ := coresyntaxast.StaticPropertyName(node.Name(), nil)
	return ast.IsObjectLiteralExpression(tsx.Parent(node)) && name == getterOption
}

// One walk per file per run: every read in a file, and every read of a model, checks the same files.
var customizationsByFile = rule.NewKey[map[*ast.SourceFile][]*ast.Node](unitID + ".customizationsByFile")

// toJSON() {}, DataTypes.VIRTUAL, their quoted forms such as { 'toJSON': ... }, and getters.
func outputCustomizations(sourceFile *ast.SourceFile, context *rule.Context) []*ast.Node {
	cache := customizationsByFile.InProgram(context.Program, func() map[*ast.SourceFile][]*ast.Node { return make(map[*ast.SourceFile][]*ast.Node) })
	if known, ok := cache[sourceFile]; ok {
		return known
	}
	// Getters, virtual attributes and a custom toJSON exist only on model instances, and a default
	// scope can add includes that raw rows would flatten, so raw rows would change the output.
	instanceOutputNames := []string{"VIRTUAL", "toJSON", "getterMethods", "defaultScope", "DefaultScope"}
	var found []*ast.Node
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ((ast.IsIdentifier(node) || ast.IsStringLiteral(node)) && slices.Contains(instanceOutputNames, node.Text())) || isGetterDefinition(node) {
			found = append(found, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	cache[sourceFile] = found
	return found
}

// The class an Other.init(...) call defines, or undefined for any other call.
func initializedClass(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if name, known := coresyntaxast.StaticMemberName(callee); !known || name != initMethod {
		return nil
	}
	declarations := perfanalysis.SymbolDeclarations(tsx.Unreparse(callee.Expression()), typeChecker)
	if len(declarations) == 1 && ast.IsClassDeclaration(declarations[0]) {
		return declarations[0]
	}
	return nil
}

// The variable a sequelize.define(...) call initializes, or undefined for any other call.
func definedVariable(call *ast.Node) *ast.Node {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if name, known := coresyntaxast.StaticMemberName(callee); !known || name != defineMethod {
		return nil
	}
	value := call
	for isExpressionWrapper(tsx.Parent(value)) {
		value = tsx.Parent(value)
	}
	declaration := tsx.Parent(value)
	if ast.IsVariableDeclaration(declaration) && tsx.Unreparse(declaration.Initializer()) == value {
		return declaration
	}
	return nil
}

func isLocalConstant(declaration *ast.Node) bool {
	parent := tsx.Parent(declaration)
	statement := tsx.Parent(parent)
	if parent.Flags&ast.NodeFlagsConst == 0 || !ast.IsVariableStatement(statement) {
		return false
	}
	if !ast.IsIdentifier(declaration.Name()) || ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return false
	}
	scope := tsx.Parent(statement)
	if !ast.IsSourceFile(scope) {
		return true
	}
	name := declaration.Name().Text()
	if !ast.IsExternalModule(scope.AsSourceFile()) {
		return false
	}
	for _, entry := range tsx.Statements(scope) {
		if !ast.IsExportDeclaration(entry) || entry.ModuleSpecifier() != nil {
			continue
		}
		clause := entry.AsExportDeclaration().ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, specifier := range clause.AsNamedExports().Elements.Nodes {
			if specifier.PropertyNameOrName().Text() == name {
				return false
			}
		}
	}
	return true
}

// A local const used only as a model-definition argument gives the customization one owner.
func usedByOtherModel(declaration, model *ast.Node, context *rule.Context) bool {
	if !isLocalConstant(declaration) {
		return false
	}
	typeChecker := context.Checker
	references := slices.Clone(requestnode.BindingUses(declaration, typeChecker))
	for _, shorthand := range requestwebhook.ShorthandUses(declaration, typeChecker) {
		references = append(references, shorthand.Name())
	}
	if len(references) != 1 {
		return false
	}
	argument := references[0]
	for {
		parent := tsx.Parent(argument)
		if isExpressionWrapper(parent) {
			argument = parent
		} else if tsx.Parent(parent) != nil && ast.IsObjectLiteralExpression(tsx.Parent(parent)) &&
			((ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == argument) ||
				(ast.IsSpreadAssignment(parent) && tsx.Unreparse(parent.Expression()) == argument) ||
				(ast.IsShorthandPropertyAssignment(parent) && parent.Name() == argument)) {
			argument = tsx.Parent(parent)
		} else {
			break
		}
	}
	call := tsx.Parent(argument)
	if !ast.IsCallExpression(call) || !slices.ContainsFunc(tsx.Arguments(call), func(value *ast.Node) bool { return tsx.Unreparse(value) == argument }) {
		return false
	}
	owner := initializedClass(call, typeChecker)
	if owner != nil && ast.IsClassDeclaration(owner) {
		if owner == model || !extendsSequelizeModel(owner, typeChecker) {
			return false
		}
		for _, member := range owner.Members() {
			if name, _ := coresyntaxast.StaticPropertyName(member.Name(), nil); name == initMethod && ast.CanHaveModifiers(member) && ast.HasSyntacticModifier(member, ast.ModifierFlagsStatic) {
				return false
			}
		}
		return true
	}
	defined := definedVariable(call)
	return defined != nil && defined != model && perfanalysis.DeclaredInPackage(context.FS(), sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression())), typeChecker, sequelizePackages())
}

// A customization that belongs to another model leaves the queried one alone: a member of another class,
// or part of another model's init or define arguments. Code inside a function body could patch any
// model, so it always counts.
func belongsToOtherModel(customization, model *ast.Node, context *rule.Context) bool {
	child := customization
	for parent := tsx.Parent(child); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) && tsx.Unreparse(parent.Body()) == child {
			return false
		}
		if ast.IsClassLike(parent) {
			return parent != model
		}
		if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == child {
			return usedByOtherModel(parent, model, context)
		}
		if ast.IsCallExpression(parent) && slices.ContainsFunc(tsx.Arguments(parent), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == child }) {
			owner := initializedClass(parent, context.Checker)
			if owner == nil {
				owner = definedVariable(parent)
			}
			if owner != nil {
				return owner != model
			}
		}
	}
	return false
}

func customizesInstanceOutput(sourceFile *ast.SourceFile, model *ast.Node, context *rule.Context) bool {
	for _, node := range outputCustomizations(sourceFile, context) {
		if !belongsToOtherModel(node, model, context) {
			return true
		}
	}
	return false
}

// The object literal an attributes or options argument names, or undefined when it is built in a
// way the rule cannot read (a parameter, a call, a spread).
func inspectableObject(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		if initializer := sharedmisc.ConstInitializer(value, typeChecker); initializer != nil {
			value = initializer
		}
	}
	if !ast.IsObjectLiteralExpression(value) || slices.ContainsFunc(value.Properties(), ast.IsSpreadAssignment) {
		return nil
	}
	return value
}

// An attribute definition the scan can read: a Sequelize data type (DataTypes.STRING(50)), an object
// literal without spreads, a literal, a conditional between readable values, or a const holding one of
// those. A parameter, another binding, a member of a project object or a call to a project helper could
// carry a getter the scan cannot see.
func isReadableAttributeValue(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsObjectLiteralExpression(value) {
		return !slices.ContainsFunc(value.Properties(), ast.IsSpreadAssignment)
	}
	if ast.IsCallExpression(value) || ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		return isSequelizeRooted(value, typeChecker)
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return depth < sequelizeRawMaxOptionsDepth && isReadableAttributeValue(tsx.Unreparse(conditional.WhenTrue), typeChecker, depth+1) &&
			isReadableAttributeValue(tsx.Unreparse(conditional.WhenFalse), typeChecker, depth+1)
	}
	if !ast.IsIdentifier(value) {
		return ast.IsLiteralExpression(value)
	}
	declarations := perfanalysis.SymbolDeclarations(value, typeChecker)
	if depth >= sequelizeRawMaxOptionsDepth || len(declarations) != 1 {
		return false
	}
	declaration := declarations[0]
	return ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 &&
		isReadableAttributeValue(tsx.Unreparse(declaration.Initializer()), typeChecker, depth+1)
}

// DataTypes.STRING or Sequelize.DataTypes.STRING: the chain starts at a Sequelize import.
func isSequelizeRooted(expression *ast.Node, typeChecker *checker.Checker) bool {
	root := sharedmisc.UnwrapExpression(expression)
	for ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root) || ast.IsCallExpression(root) {
		root = sharedmisc.UnwrapExpression(tsx.Unreparse(root.Expression()))
	}
	imported := importedBinding(root, typeChecker)
	return imported != nil && slices.Contains(sequelizePackages(), imported.module)
}

func hasReadableAttributes(attributes *ast.Node, typeChecker *checker.Checker) bool {
	for _, property := range attributes.Properties() {
		if ast.IsShorthandPropertyAssignment(property) && !isReadableAttributeValue(property.Name(), typeChecker, 0) {
			return false
		}
		if ast.IsPropertyAssignment(property) && !isReadableAttributeValue(tsx.Unreparse(property.Initializer()), typeChecker, 0) {
			return false
		}
	}
	return true
}

func hasInspectableArguments(call *ast.Node, firstIndex int, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) <= firstIndex {
		return false
	}
	definitionArguments := arguments[firstIndex:]
	attributes := inspectableObject(tsx.Unreparse(definitionArguments[0]), typeChecker)
	if attributes == nil || !hasReadableAttributes(attributes, typeChecker) {
		return false
	}
	for _, argument := range definitionArguments {
		if inspectableObject(tsx.Unreparse(argument), typeChecker) == nil {
			return false
		}
	}
	return true
}

// The x in require('x').
func requiredModule(expression *ast.Node) (string, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil || !ast.IsCallExpression(value) || len(tsx.Arguments(value)) != 1 {
		return "", false
	}
	callee := tsx.Unreparse(value.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != require {
		return "", false
	}
	specifier := astkit.Argument(value, 0)
	if !ast.IsStringLiteral(specifier) {
		return "", false
	}
	return specifier.Text(), true
}

type sequelizeBinding struct {
	module string
	name   string
}

// The package an identifier is imported or required from and the name it takes there (default and
// * for default and namespace imports), including const { Model } = require('sequelize').
func importedBinding(identifier *ast.Node, typeChecker *checker.Checker) *sequelizeBinding {
	if !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if ast.IsBindingElement(declaration) {
		pattern := tsx.Parent(declaration)
		if !ast.IsObjectBindingPattern(pattern) {
			return nil
		}
		module, ok := requiredModule(tsx.Unreparse(tsx.Parent(pattern).Initializer()))
		name := declaration.PropertyNameOrName()
		if !ok || name == nil || !ast.IsIdentifier(name) {
			return nil
		}
		return &sequelizeBinding{module: module, name: name.Text()}
	}
	var importDeclaration *ast.Node
	var name string
	switch declaration.Kind {
	case ast.KindImportSpecifier:
		importDeclaration = tsx.Parent(tsx.Parent(tsx.Parent(declaration)))
		name = declaration.PropertyNameOrName().Text()
	case ast.KindNamespaceImport:
		importDeclaration = tsx.Parent(tsx.Parent(declaration))
		name = namespaceImport
	case ast.KindImportClause:
		importDeclaration = tsx.Parent(declaration)
		name = defaultImport
	default:
		return nil
	}
	if !ast.IsImportDeclaration(importDeclaration) || !ast.IsStringLiteral(importDeclaration.ModuleSpecifier()) {
		return nil
	}
	return &sequelizeBinding{module: importDeclaration.ModuleSpecifier().Text(), name: name}
}

// extends Model or extends Sequelize.Model straight from a Sequelize package: an intermediate base
// could add getters or toJSON.
func extendsSequelizeModel(declaration *ast.Node, typeChecker *checker.Checker) bool {
	heritage := ast.GetClassExtendsHeritageElement(declaration)
	if heritage == nil {
		return false
	}
	base := tsx.Unreparse(heritage.Expression())
	if base == nil {
		return false
	}
	if ast.IsPropertyAccessExpression(base) {
		namespace := importedBinding(tsx.Unreparse(base.Expression()), typeChecker)
		return base.Name().Text() == modelBase && namespace != nil && slices.Contains(sequelizePackages(), namespace.module) &&
			(namespace.name == namespaceImport || namespace.name == defaultImport)
	}
	imported := importedBinding(base, typeChecker)
	return imported != nil && slices.Contains(sequelizePackages(), imported.module) && imported.name == modelBase
}

// sequelize-typescript's @Table, which declares the attributes as decorated class members.
func hasTableDecorator(declaration *ast.Node, typeChecker *checker.Checker) bool {
	for _, decorator := range declaration.Decorators() {
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(decorator.Expression()))
		if ast.IsCallExpression(callee) {
			callee = tsx.Unreparse(callee.Expression())
		}
		imported := importedBinding(callee, typeChecker)
		if imported != nil && imported.module == sequelizeTypescript && imported.name == tableDecorator {
			return true
		}
	}
	return false
}

// modelDefinitions is what the reads of a program have found out about their models, so that each read of one model does
// not search the file again.
type modelDefinitions struct {
	initCalls map[*ast.SourceFile]map[*ast.Node][]*ast.Node
	classes   map[*ast.Node][]*ast.Node
}

var modelDefinitionsKey = rule.NewKey[*modelDefinitions]("requestnode2.model-definitions")

func modelDefinitionsOf(typeChecker *checker.Checker) *modelDefinitions {
	return modelDefinitionsKey.InChecker(typeChecker, func() *modelDefinitions {
		return &modelDefinitions{initCalls: map[*ast.SourceFile]map[*ast.Node][]*ast.Node{}, classes: map[*ast.Node][]*ast.Node{}}
	})
}

// User.init(attributes, options) calls in the class's own file.
func initCalls(declaration *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	files := modelDefinitionsOf(typeChecker).initCalls
	file := ast.GetSourceFileOfNode(declaration)
	if files[file] == nil {
		files[file] = initCallsByDeclaration(file, typeChecker)
	}
	return files[file][declaration]
}

func initCallsByDeclaration(file *ast.SourceFile, typeChecker *checker.Checker) map[*ast.Node][]*ast.Node {
	calls := map[*ast.Node][]*ast.Node{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
		if name, known := coresyntaxast.StaticMemberName(callee); !known || name != initMethod {
			return
		}
		receiver := tsx.Unreparse(callee.Expression())
		if !ast.IsIdentifier(receiver) {
			return
		}
		for _, declaration := range perfanalysis.SymbolDeclarations(receiver, typeChecker) {
			calls[declaration] = append(calls[declaration], node)
		}
	})
	return calls
}

func classDefinition(declaration *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	classes := modelDefinitionsOf(typeChecker).classes
	definition, known := classes[declaration]
	if !known {
		definition = readClassDefinition(declaration, typeChecker)
		classes[declaration] = definition
	}
	return definition
}

func readClassDefinition(declaration *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	if !extendsSequelizeModel(declaration, typeChecker) {
		return nil
	}
	if hasTableDecorator(declaration, typeChecker) {
		return []*ast.Node{declaration}
	}
	calls := initCalls(declaration, typeChecker)
	if len(calls) == 0 {
		return nil
	}
	for _, call := range calls {
		if !hasInspectableArguments(call, 0, typeChecker) {
			return nil
		}
	}
	return append([]*ast.Node{declaration}, calls...)
}

// sequelize.define('User', attributes, options) with attributes and options the rule can read.
func defineDefinition(declaration *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if value == nil || !ast.IsCallExpression(value) {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
	if name, known := coresyntaxast.StaticMemberName(callee); !known || name != defineMethod {
		return nil
	}
	if !hasInspectableArguments(value, defineAttributesIndex, typeChecker) {
		return nil
	}
	return []*ast.Node{declaration}
}

// The nodes that together define the receiver's model, or undefined when part of the definition is
// out of view: a base class between it and Model, a missing or unreadable init, or an unknown receiver.
func modelDefinition(receiver *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	declarations := perfanalysis.SymbolDeclarations(receiver, typeChecker)
	if len(declarations) != 1 {
		return nil
	}
	declaration := declarations[0]
	if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if ast.IsClassDeclaration(declaration) {
		return classDefinition(declaration, typeChecker)
	}
	if ast.IsVariableDeclaration(declaration) {
		return defineDefinition(declaration, typeChecker)
	}
	return nil
}

func flagIsAbsentOrFalse(object *ast.Node, key string) bool {
	property, unknown := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	if unknown {
		return false
	}
	return property == nil || (ast.IsPropertyAssignment(property) && sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer())).Kind == ast.KindFalseKeyword)
}

// Plain Sequelize definitions gain a default id when there is no custom primary key or opt-out.
func hasDefaultId(attributes, options *ast.Node, typeChecker *checker.Checker) bool {
	if options != nil {
		config := inspectableObject(options, typeChecker)
		if config == nil || !flagIsAbsentOrFalse(config, "noPrimaryKey") {
			return false
		}
	}
	for _, property := range attributes.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		if ast.IsObjectLiteralExpression(value) {
			if !flagIsAbsentOrFalse(value, "primaryKey") {
				return false
			}
		} else if !ast.IsLiteralExpression(value) && !isSequelizeRooted(value, typeChecker) {
			return false
		}
	}
	return true
}

func isDeclaredAttribute(call *ast.Node, index int, field string, typeChecker *checker.Checker) bool {
	argument := astkit.Argument(call, index)
	if argument == nil {
		return false
	}
	attributes := inspectableObject(argument, typeChecker)
	if attributes == nil {
		return false
	}
	for _, property := range attributes.Properties() {
		if ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) {
			if name, known := coresyntaxast.StaticPropertyName(property.Name(), nil); known && name == field {
				return true
			}
		}
	}
	return field == "id" && hasDefaultId(attributes, astkit.Argument(call, index+1), typeChecker)
}

func isModelAttribute(definition []*ast.Node, field string, typeChecker *checker.Checker) bool {
	model, initializers := definition[0], definition[1:]
	if ast.IsVariableDeclaration(model) {
		call := sharedmisc.UnwrapExpression(tsx.Unreparse(model.Initializer()))
		return call != nil && ast.IsCallExpression(call) && isDeclaredAttribute(call, defineAttributesIndex, field, typeChecker)
	}
	if ast.IsClassDeclaration(model) {
		for _, member := range model.Members() {
			if name, known := coresyntaxast.StaticPropertyName(member.Name(), nil); known && name == field &&
				(ast.IsMethodDeclaration(member) || (ast.IsPropertyDeclaration(member) && member.Initializer() != nil)) {
				return false
			}
		}
	}
	for _, initializer := range initializers {
		if !ast.IsCallExpression(initializer) || !isDeclaredAttribute(initializer, 0, field, typeChecker) {
			return false
		}
	}
	return len(initializers) > 0
}

// Scans the read's file and the project files that define its model, following identifiers in the
// model's init or define arguments to the attribute definitions.
func modelCustomizesOutput(definition []*ast.Node, sourceFile *ast.SourceFile, context *rule.Context) bool {
	model := definition[0]
	if customizesInstanceOutput(sourceFile, model, context) {
		return true
	}
	// Every referenced declaration is followed, even in a file already scanned, so a same-file
	// const attributes = { name: imported } still reaches the imported definition's file.
	followAll := make(map[*ast.SourceFile]bool)
	visited := make(map[*ast.Node]bool)
	queue := slices.Clone(definition)
	for len(queue) > 0 {
		declaration := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if declaration == nil || visited[declaration] {
			continue
		}
		visited[declaration] = true
		file := ast.GetSourceFileOfNode(declaration)
		if file.IsDeclarationFile {
			continue
		}
		if customizesInstanceOutput(file, model, context) {
			return true
		}
		var followed *ast.Node
		if ast.IsVariableDeclaration(declaration) {
			followed = tsx.Unreparse(declaration.Initializer())
		} else if ast.IsCallExpression(declaration) {
			followed = declaration
		}
		if followed == nil {
			continue
		}
		requestwebhook.QueueReferencedDeclarations(followed, context.Checker, followAll, &queue)
	}
	return false
}

// Parentheses and TypeScript-only wrappers such as as User[], satisfies and !.
func isExpressionWrapper(node *ast.Node) bool {
	return node != nil && (ast.IsParenthesizedExpression(node) || ast.IsAsExpression(node) || ast.IsSatisfiesExpression(node) ||
		ast.IsNonNullExpression(node) || ast.IsTypeAssertion(node))
}

// A wrapped key such as ['findByPk' as const] has no symbol of its own.
// Resolve the property on the receiver to keep local overrides out.
func sequelizeReadMember(callee *ast.Node, member coresyntaxast.MemberAccessResult, context *rule.Context) bool {
	if !ast.IsElementAccessExpression(callee) {
		return perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, sequelizePackages())
	}
	if context.Checker == nil {
		return false
	}
	receiver := context.Checker.GetTypeAtLocation(member.Receiver)
	property := context.Checker.GetPropertyOfType(receiver, member.Name)
	if property == nil || len(property.Declarations) == 0 {
		return false
	}
	for _, declaration := range property.Declarations {
		name, ok := perfanalysis.PackageOf(declaration)
		if !ok || !slices.Contains(sequelizePackages(), name) {
			return false
		}
	}
	return true
}

func expressParameter(parameter *ast.Node, name string, typeChecker *checker.Checker) bool {
	annotation := tsx.DeclaredType(parameter)
	if annotation == nil || annotation.Kind != ast.KindTypeReference {
		return false
	}
	binding := importedBinding(annotation.AsTypeReferenceNode().TypeName, typeChecker)
	return binding != nil && binding.module == "express" && binding.name == name
}

// Destructuring can remove the request name used by the handler classifier.
// Require a direct JSON response on the actual Express parameter, since a
// helper with the same signature could return instances to its caller.
func sendsExpressResult(outer *ast.Node, typeChecker *checker.Checker) bool {
	handler := tsx.FindAncestor(tsx.Parent(outer), requestsources.IsFunctionLikeDeclaration)
	if handler == nil {
		return false
	}
	parameters := tsx.Parameters(handler)
	if len(parameters) < 2 || !expressParameter(parameters[0], "Request", typeChecker) ||
		!expressParameter(parameters[1], "Response", typeChecker) || !ast.IsIdentifier(parameters[1].Name()) {
		return false
	}
	value := outer
	if declaration := requestwebhook.InitializedVariable(outer); declaration != nil {
		if !ast.IsIdentifier(declaration.Name()) || !coresyntaxast.IsImmutableVariable(declaration) {
			return false
		}
		uses := coresyntaxast.ReferencesOf(declaration.Name(), handler.Body(), typeChecker)
		if len(uses) != 1 {
			return false
		}
		value = uses[0]
	}
	send := tsx.FindAncestor(tsx.Parent(value), ast.IsCallExpression)
	if send == nil || !isSerializedExpression(value) {
		return false
	}
	callee := tsx.Unreparse(send.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "json" || !ast.IsIdentifier(callee.Expression()) {
		return false
	}
	response := typeChecker.GetSymbolAtLocation(parameters[1].Name())
	return response != nil && response == typeChecker.GetSymbolAtLocation(callee.Expression())
}

func checkSequelizeMissingRaw(call *ast.Node, sourceFile *ast.SourceFile, context *rule.Context) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	member, ok := coresyntaxast.MemberAccess(callee)
	if !ok {
		return
	}
	optionsIndex, known := readOptionsIndex(member.Name)
	if !known {
		return
	}
	typeChecker := context.Checker
	if !sequelizeReadMember(callee, member, context) {
		return
	}
	if !lacksShapeOptions(astkit.Argument(call, optionsIndex), typeChecker, 0) {
		return
	}
	outer := call
	for parent := tsx.Parent(outer); parent != nil && (ast.IsAwaitExpression(parent) || isExpressionWrapper(parent)); parent = tsx.Parent(outer) {
		outer = parent
	}
	var definition []*ast.Node
	isAttribute := func(field string) bool {
		if definition == nil {
			definition = modelDefinition(member.Receiver, typeChecker)
		}
		return definition != nil && isModelAttribute(definition, field, typeChecker)
	}
	if !requestwebhook.ReadReachesOutput(outer, member.Name, requestwebhook.ProjectionEvidence{Checker: typeChecker, IsAttribute: isAttribute}, 0, nil) {
		return
	}
	if definition == nil {
		definition = modelDefinition(member.Receiver, typeChecker)
	}
	if definition == nil || modelCustomizesOutput(definition, sourceFile, context) {
		return
	}
	// Outside a request handler a caller may still use the returned instances.
	var details *rule.Object
	if requestsources.EnclosingRequestHandler(call) != nil || sendsExpressResult(outer, typeChecker) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.UnneededInstances)
	} else if context.Scan.ProofOnly(sequelizeRawRuleID) {
		return
	}
	context.Report(call, sequelizeRawRuleID, "Sequelize read query is returned or serialized without raw: true, paying full model instance construction overhead.", "", details)
}

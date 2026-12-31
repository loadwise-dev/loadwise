// mass-assignment: the whole request body is written to the database.
package exposureprototype

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// MassAssignmentNamespace holds the mass assignment checks. Every file of this package has its own table, so the name
// carries the file stem. Registered in register.go.
var MassAssignmentNamespace model.SecurityCheckModule

const massAssignmentRuleId = "mass-assignment"
const massAssignmentMessage = "The whole request body is written to the database, so a caller can set fields you did not intend (role, ownerId, price). Copy the allowed fields explicitly or validate with a schema that strips unknown keys."

var prismaWriteMethods = map[string]bool{"create": true, "update": true, "upsert": true, "createMany": true, "createManyAndReturn": true, "updateMany": true}
var prismaDataProperties = map[string][]string{"upsert": {"create", "update"}}

// Argument position of the written data per method.
var typeormDataIndex = map[string]int{"save": 0, "insert": 0, "create": 0, "upsert": 0, "update": 1, "merge": 1}
var mongooseDataIndex = map[string]int{
	"create":            0,
	"insertMany":        0,
	"set":               0,
	"findByIdAndUpdate": 1,
	"findOneAndUpdate":  1,
	"update":            1,
	"updateOne":         1,
	"updateMany":        1,
	"replaceOne":        1,
}

// Mongoose reads the keys of an update without operators as `$set`.
var mongooseUpdateMethods = map[string]bool{"findByIdAndUpdate": true, "findOneAndUpdate": true, "update": true, "updateOne": true, "updateMany": true}
var sequelizeDataIndex = map[string]int{"create": 0, "update": 0, "bulkCreate": 0}

// `update(values, options)` and `bulkCreate(rows, options)` take the allowed columns in
// `options.fields`.
var sequelizeOptionsIndex = map[string]int{"create": 1, "update": 1, "bulkCreate": 1}
var sequelizeModules = map[string]bool{"sequelize": true, "sequelize-typescript": true}

const dtoInheritanceDepth = 4

func libraryDataMethod(method string) bool {
	_, isTypeorm := typeormDataIndex[method]
	_, isMongoose := mongooseDataIndex[method]
	_, isSequelize := sequelizeDataIndex[method]
	return isTypeorm || isMongoose || isSequelize
}

func dataAt(call *ast.Node, index int) []*ast.Node {
	argument := astkit.Argument(call, index)
	if argument == nil {
		return []*ast.Node{}
	}
	return []*ast.Node{argument}
}

// `prisma.user.create({ data })`: the call shape is specific enough to need no types.
func prismaData(call *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	method, ok := secexposure.MethodName(call)
	if !ok || method == "" || !prismaWriteMethods[method] {
		return []*ast.Node{}
	}
	callee := unwrap(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return []*ast.Node{}
	}
	receiver := unwrap(callee.Expression())
	if !ast.IsPropertyAccessExpression(receiver) {
		return []*ast.Node{}
	}
	options := secexposure.ObjectLiteralOf(astkit.Argument(call, 0), context.Checker)
	if options == nil {
		return []*ast.Node{}
	}
	names, hasNames := prismaDataProperties[method]
	if !hasNames {
		names = []string{"data"}
	}
	values := []*ast.Node{}
	for _, name := range names {
		if found := secexposure.LiteralsFindProperty(options, name); found != nil && found.Value != nil {
			values = append(values, found.Value)
		}
	}
	return values
}

func sequelizeData(call *ast.Node, method string) []*ast.Node {
	options := unwrap(astkit.Argument(call, sequelizeOptionsIndex[method]))
	if options != nil && ast.IsObjectLiteralExpression(options) && secexposure.LiteralsFindProperty(options, "fields") != nil {
		return []*ast.Node{}
	}
	return dataAt(call, sequelizeDataIndex[method])
}

// A Mongoose update document literal is written as `$set` itself; the field operators in it
// (`$set: data`, `$inc: data`) write their values too.
func mongooseData(call *ast.Node, method string, context *model.SecurityRuleContext) []*ast.Node {
	data := dataAt(call, mongooseDataIndex[method])
	var update *ast.Node
	if mongooseUpdateMethods[method] {
		update = secexposure.ObjectLiteralOf(astkit.Argument(call, 1), context.Checker)
	}
	if update == nil {
		return data
	}
	spreads := map[*ast.Node]bool{}
	for _, property := range update.Properties() {
		if ast.IsSpreadAssignment(property) {
			spreads[property.Expression()] = true
		}
	}
	result := append([]*ast.Node{}, data...)
	for _, written := range exposuremass.UpdateDocumentData(update) {
		if !spreads[written] {
			result = append(result, written)
		}
	}
	return result
}

func libraryData(call *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	method, ok := secexposure.MethodName(call)
	if !ok || !libraryDataMethod(method) {
		return []*ast.Node{}
	}
	info := context.LibraryCall(call)
	if info == nil {
		return []*ast.Node{}
	}
	if index, has := typeormDataIndex[method]; info.Module != nil && *info.Module == "typeorm" && has {
		return dataAt(call, index)
	}
	if _, has := mongooseDataIndex[method]; info.Module != nil && *info.Module == "mongoose" && has {
		return mongooseData(call, method, context)
	}
	if _, has := sequelizeDataIndex[method]; info.Module != nil && sequelizeModules[*info.Module] && has {
		return sequelizeData(call, method)
	}
	return []*ast.Node{}
}

func isMongooseDocument(expression *ast.Node, typeChecker *checker.Checker) bool {
	typeOfExpression := typeChecker.GetTypeAtLocation(expression)
	members := []*checker.Type{typeOfExpression}
	if typeOfExpression.Flags()&checker.TypeFlagsIntersection != 0 && typeOfExpression.Types() != nil {
		members = typeOfExpression.Types()
	}
	for _, member := range members {
		if perfanalysis.TypeFromPackage(member, []string{"mongoose"}, []string{"Document", "Model"}) {
			return true
		}
	}
	return false
}

// isGlobalObject: `Object` is the built-in unless a value of that name is declared in source. A project that extends the
// global `interface Object` declares only a type, so the built-in stays in place.
func isGlobalObject(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) || node.Text() != "Object" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return true
	}
	if symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return false
	}
	return symbol.ValueDeclaration == nil || ast.GetSourceFileOfNode(symbol.ValueDeclaration).IsDeclarationFile
}

// `Object.assign(document, request)` on a Mongoose document.
func assignedData(call *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	callee := unwrap(call.Expression())
	isAssign := false
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "assign" {
		receiver := tsx.Unreparse(callee.Expression())
		isAssign = isGlobalObject(receiver, context.Checker)
	}
	arguments := tsx.Arguments(call)
	if !isAssign || len(arguments) < 2 || !isMongooseDocument(tsx.Unreparse(arguments[0]), context.Checker) {
		return []*ast.Node{}
	}
	result := make([]*ast.Node, 0, len(arguments)-1)
	for _, argument := range arguments[1:] {
		result = append(result, tsx.Unreparse(argument))
	}
	return result
}

func hasValidationDecorator(declaration *ast.Node, typeChecker *checker.Checker) bool {
	for _, member := range declaration.Members() {
		if !ast.CanHaveDecorators(member) {
			continue
		}
		for _, decorator := range member.Decorators() {
			callee := tsx.Unreparse(decorator.Expression())
			if ast.IsCallExpression(callee) {
				callee = tsx.Unreparse(callee.Expression())
			}
			if !ast.IsIdentifier(callee) {
				continue
			}
			if binding := securitybindings.ImportedFrom(callee, typeChecker); binding != nil && binding.Module == "class-validator" {
				return true
			}
		}
	}
	return false
}

// classOf returns the class declaration an expression names, nil where the TS returns undefined.
func classOf(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	node := unwrap(expression)
	var symbol *ast.Symbol
	if node != nil && ast.IsIdentifier(node) {
		symbol = typeChecker.GetSymbolAtLocation(node)
	}
	resolved := symbol
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		resolved = typeChecker.GetAliasedSymbol(symbol)
	}
	if resolved == nil {
		return nil
	}
	for _, declaration := range resolved.Declarations {
		if ast.IsClassDeclaration(declaration) {
			return declaration
		}
	}
	return nil
}

// `extends PartialType(CreateDto)` inherits the validators of CreateDto.
func baseClassExpression(heritageExpression *ast.Node) *ast.Node {
	expression := unwrap(heritageExpression)
	if ast.IsCallExpression(expression) {
		return astkit.Argument(expression, 0)
	}
	return expression
}

// A class whose properties carry class-validator decorators, directly or through its base class. A
// base class that cannot be resolved counts as validated, because without it the DTO cannot be
// judged.
func isValidatedClass(declaration *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if hasValidationDecorator(declaration, typeChecker) {
		return true
	}
	base := ast.GetExtendsHeritageClauseElement(declaration)
	if base == nil {
		return false
	}
	var baseDeclaration *ast.Node
	if depth > 0 {
		baseDeclaration = classOf(baseClassExpression(tsx.Unreparse(base.Expression())), typeChecker)
	}
	if baseDeclaration != nil {
		return isValidatedClass(baseDeclaration, typeChecker, depth-1)
	}
	return true
}

// A NestJS `@Body() dto: CreateDto` whose class validates its properties;
// `nest-validation-without-whitelist` covers what such a DTO lets through, so it is not reported
// twice.
func isValidatedDto(traced *model.Trace, typeChecker *checker.Checker) bool {
	if !ast.IsParameterDeclaration(traced.SourceNode) {
		return false
	}
	typeNode := tsx.DeclaredType(traced.SourceNode)
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
		return false
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	name := typeName
	if !ast.IsIdentifier(typeName) {
		name = typeName.AsQualifiedName().Right
	}
	declaration := classOf(name, typeChecker)
	return declaration != nil && isValidatedClass(declaration, typeChecker, dtoInheritanceDepth)
}

// tRPC `input` was parsed by the procedure's schema.
func isSchemaInput(traced *model.Trace) bool {
	return traced.Label == "tRPC" ||
		tsx.FindAncestor(traced.SourceNode, func(node *ast.Node) bool {
			return ast.IsFunctionLike(node) && taintpath.IsTrpcResolver(node)
		}) != nil
}

func massAssignmentCheckData(expression *ast.Node, context *model.SecurityRuleContext) {
	traced := context.Taint.Trace(expression, model.SinkKindMassAssignment, nil)
	if traced == nil || !traced.Whole || isSchemaInput(traced) {
		return
	}
	if isValidatedDto(traced, context.Checker) {
		return
	}
	var reason *string
	if traced.Hops < 2 {
		confirmation := "Confirm that request validation or middleware limits writable fields."
		reason = &confirmation
	}
	exposuremass.ReportTraced(context, model.TracedReport{Node: expression, RuleID: massAssignmentRuleId, Message: massAssignmentMessage, Trace: traced, ContextualReason: reason})
}

func massAssignmentCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	written := []*ast.Node{}
	written = append(written, prismaData(call, context)...)
	written = append(written, libraryData(call, context)...)
	written = append(written, exposuremass.LibraryWrites(call, context)...)
	written = append(written, assignedData(call, context)...)
	for _, expression := range written {
		massAssignmentCheckData(expression, context)
	}
}

// `new User(request.body)` on a Mongoose model.
func massAssignmentCheckNew(node *ast.Node, context *model.SecurityRuleContext) {
	argument := astkit.Argument(node, 0)
	if argument != nil && isPackageType(context, tsx.Unreparse(node.Expression()), []string{"mongoose"}, []string{"Model"}) {
		massAssignmentCheckData(argument, context)
	}
}

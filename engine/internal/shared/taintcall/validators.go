// Runtime validation that narrows request data: class-validator DTOs behind NestJS's
// ValidationPipe, and schemas bound to known validation packages. Everything is read from project syntax and
// import bindings, never from package types, so a project without node_modules gets the same
// sanitizers.
package taintcall

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Nest parameter decorators whose value ValidationPipe validates against the parameter's class.
var validatedDecorators = membershipOf([]string{"Body", "Query", "Param", "Args", "MessageBody"})

// class-validator decorators that leave only digits, hex, a UUID, a boolean, a date or a listed
// value.
var closedValidators = membershipOf([]string{
	"IsInt",
	"IsNumber",
	"IsNumberString",
	"IsPositive",
	"IsNegative",
	"IsDivisibleBy",
	"IsUUID",
	"IsEnum",
	"IsBoolean",
	"IsBooleanString",
	"IsDate",
	"IsMongoId",
	"IsHexadecimal",
})

// Letters and digits only: no syntax for any sink, but a word such as `constructor` can still be a
// property key.
var wordValidators = membershipOf([]string{"IsAlpha", "IsAlphanumeric"})

// An e-mail address has no markup or path characters but may hold quotes, so it only protects these
// sinks.
var emailSafeSinks = map[model.SinkKind]bool{model.SinkKindHTML: true, model.SinkKindProtoKey: true, model.SinkKindNosql: true}

// MaxSchemaDepth bounds schema and base-class chains.
const MaxSchemaDepth = 12

// validatorStrength is what one class-validator decorator makes safe; 'conditional' marks `@ValidateIf`, which can skip
// validation. "" is the TS undefined.
type validatorStrength string

const (
	strengthAll         validatorStrength = "all"
	strengthWords       validatorStrength = "words"
	strengthEmail       validatorStrength = "email"
	strengthConditional validatorStrength = "conditional"
)

// LocalDeclaration is the declaration an identifier refers to, through imports of project files; nil when undefined.
func LocalDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// isIdentifierCall: a decorator or schema call written as `name(...)`.
func isIdentifierCall(expression *ast.Node) bool {
	return ast.IsCallExpression(expression) && ast.IsIdentifier(tsx.Unreparse(expression.Expression()))
}

// decoratorCall is nil when undefined.
func decoratorCall(decorator *ast.Node) *ast.Node {
	expression := decorator.Expression()
	if isIdentifierCall(expression) {
		return expression
	}
	return nil
}

// calleeName is `call.expression.text` of an IdentifierCall.
func calleeName(call *ast.Node) string {
	return tsx.Unreparse(call.Expression()).Text()
}

func mentionsValidationPipe(node *ast.Node) bool {
	return strings.Contains(tsx.Text(ast.GetSourceFileOfNode(node), node), "ValidationPipe")
}

// `app.useGlobalPipes(new ValidationPipe())` or `{ provide: APP_PIPE, useClass: ValidationPipe }`
// anywhere in the project's own files.
func hasGlobalValidationPipe(program *compiler.Program) bool {
	for _, sourceFile := range program.GetSourceFiles() {
		if sourceFile.IsDeclarationFile || program.IsSourceFileFromExternalLibrary(sourceFile) {
			continue
		}
		if !strings.Contains(sourceFile.Text(), "ValidationPipe") {
			continue
		}
		var visit func(node *ast.Node) bool
		visit = func(node *ast.Node) bool {
			if ast.IsCallExpression(node) &&
				ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) &&
				tsx.Unreparse(node.Expression()).Name().Text() == "useGlobalPipes" &&
				slices.ContainsFunc(tsx.Arguments(node), mentionsValidationPipe) {
				return true
			}
			if ast.IsObjectLiteralExpression(node) &&
				slices.ContainsFunc(node.Properties(), func(property *ast.Node) bool {
					return ast.IsPropertyAssignment(property) &&
						tsx.Text(sourceFile, property.Name()) == "provide" &&
						tsx.Text(sourceFile, property.Initializer()) == "APP_PIPE"
				}) &&
				mentionsValidationPipe(node) {
				return true
			}
			return tsx.ForEachChildUntil(node, visit)
		}
		if visit(sourceFile.AsNode()) {
			return true
		}
	}
	return false
}

var globalPipesKey = rule.NewKey[bool]("taintcall.globalPipes")

func usesPipesWithValidation(declaration *ast.Node) bool {
	if !ast.CanHaveDecorators(declaration) {
		return false
	}
	for _, decorator := range declaration.Decorators() {
		call := decoratorCall(decorator)
		if call != nil && calleeName(call) == "UsePipes" && slices.ContainsFunc(tsx.Arguments(call), mentionsValidationPipe) {
			return true
		}
	}
	return false
}

// ValidationPipe runs for this parameter: globally, on its controller or method, or in its own
// decorator.
func validationPipeEnabled(parameter *ast.Node, decorator *ast.Node, program *compiler.Program) bool {
	if slices.ContainsFunc(tsx.Arguments(decorator), mentionsValidationPipe) {
		return true
	}
	method := tsx.Parent(parameter)
	if usesPipesWithValidation(method) || (tsx.Parent(method) != nil && usesPipesWithValidation(tsx.Parent(method))) {
		return true
	}
	return globalPipesKey.InProgram(rule.ProgramOf(program), func() bool { return hasGlobalValidationPipe(program) })
}

// validatedDecorator is nil when undefined.
func validatedDecorator(parameter *ast.Node, typeChecker *checker.Checker) *ast.Node {
	for _, decorator := range parameter.Decorators() {
		call := decoratorCall(decorator)
		if call == nil {
			continue
		}
		binding := securitybindings.ImportedFrom(tsx.Unreparse(call.Expression()), typeChecker)
		if binding != nil &&
			strings.HasPrefix(binding.Module, "@nestjs/") &&
			binding.Exported != nil &&
			validatedDecorators[*binding.Exported] {
			return call
		}
	}
	return nil
}

// validatorsClassOf finds the class of a node (the accessors have their own).
func validatorsClassOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if node == nil || !ast.IsIdentifier(node) {
		return nil
	}
	declaration := LocalDeclaration(node, typeChecker)
	if declaration != nil && ast.IsClassLike(declaration) {
		return declaration
	}
	return nil
}

// The property declaration, searching base classes and Nest mapped types such as
// `PartialType(CreateDto)`. depth is the TypeScript parameter defaulting to 0.
func findProperty(classDeclaration *ast.Node, name string, typeChecker *checker.Checker, depth int) *ast.Node {
	if classDeclaration == nil || depth > MaxSchemaDepth {
		return nil
	}
	for _, member := range classDeclaration.Members() {
		if !ast.IsPropertyDeclaration(member) {
			continue
		}
		if property, ok := coresyntaxast.StaticPropertyName(member.Name(), nil); ok && property == name {
			return member
		}
	}
	if clauses := classDeclaration.ClassLikeData().HeritageClauses; clauses != nil {
		for _, clause := range clauses.Nodes {
			heritage := clause.AsHeritageClause()
			if heritage.Token != ast.KindExtendsKeyword {
				continue
			}
			var base *ast.Node
			if len(heritage.Types.Nodes) > 0 {
				base = heritage.Types.Nodes[0].Expression()
			}
			target := base
			if base != nil && ast.IsCallExpression(base) {
				target = argumentAt(tsx.Arguments(base), 0)
			}
			if found := findProperty(validatorsClassOf(target, typeChecker), name, typeChecker, depth+1); found != nil {
				return found
			}
		}
	}
	return nil
}

// What one class-validator decorator makes safe: 'all', 'words', 'email', or "" for nothing.
func strengthOf(call *ast.Node, typeChecker *checker.Checker, sinkKind model.SinkKind) validatorStrength {
	binding := securitybindings.ImportedFrom(tsx.Unreparse(call.Expression()), typeChecker)
	if binding == nil || binding.Module != "class-validator" {
		return ""
	}
	if binding.Exported == nil {
		return ""
	}
	name := *binding.Exported
	if name == "IsIn" {
		if literalList(call) {
			return strengthAll
		}
		return ""
	}
	if closedValidators[name] {
		return strengthAll
	}
	if wordValidators[name] {
		return strengthWords
	}
	if name == "Matches" {
		if pattern := argumentAt(tsx.Arguments(call), 0); pattern != nil && taintpath.ClosesForSink(pattern, sinkKind, typeChecker) {
			return strengthWords
		}
		return ""
	}
	if name == "IsEmail" {
		return strengthEmail
	}
	if name == "ValidateIf" {
		return strengthConditional
	}
	return ""
}

func strengthAllows(strength validatorStrength, sinkKind model.SinkKind) bool {
	if strength == strengthAll {
		return true
	}
	if strength == strengthWords {
		return sinkKind != model.SinkKindProtoKey
	}
	return strength == strengthEmail && emailSafeSinks[sinkKind]
}

// ValidatedField reports that `dto.field` of a Nest `@Body() dto: SomeDto` parameter is safe for sinkKind: ValidationPipe is
// enabled and the field carries a validator that rules out injected text for that sink.
// `@ValidateIf` can skip validation.
func ValidatedField(parameter *ast.Node, name string, sinkKind model.SinkKind, program *compiler.Program, typeChecker *checker.Checker) bool {
	decorator := validatedDecorator(parameter, typeChecker)
	declaredType := tsx.DeclaredType(parameter)
	if decorator == nil || declaredType == nil || !ast.IsTypeReferenceNode(declaredType) {
		return false
	}
	property := findProperty(validatorsClassOf(declaredType.AsTypeReferenceNode().TypeName, typeChecker), name, typeChecker, 0)
	if property == nil {
		return false
	}
	var strengths []validatorStrength
	for _, propertyDecorator := range property.Decorators() {
		if call := decoratorCall(propertyDecorator); call != nil {
			strengths = append(strengths, strengthOf(call, typeChecker, sinkKind))
		}
	}
	if slices.Contains(strengths, strengthConditional) {
		return false
	}
	if !slices.ContainsFunc(strengths, func(strength validatorStrength) bool { return strengthAllows(strength, sinkKind) }) {
		return false
	}
	return validationPipeEnabled(parameter, decorator, program)
}

// Schema libraries
// ---------------------------------------------------------------------------------------------

var schemaModules = membershipOf([]string{"zod", "joi", "yup", "valibot"})

// Constructors whose result can still hold any client text.
var openBases = membershipOf([]string{"string", "any", "unknown", "mixed", "record", "map", "alternatives"})

// Constructors whose result is a number, boolean, date or one of a fixed set of values.
var closedBases = membershipOf([]string{
	"number",
	"bigint",
	"boolean",
	"bool",
	"date",
	"enum",
	"enum_",
	"nativeEnum",
	"literal",
	"picklist",
	"uuid",
})

// String refinements that leave a closed alphabet.
var closedRefinements = membershipOf([]string{
	"uuid",
	"guid",
	"cuid",
	"cuid2",
	"ulid",
	"int",
	"integer",
	"alphanum",
	"hex",
	"nanoid",
	"valid",
	"oneOf",
	"equals",
})
var patternRefinements = membershipOf([]string{"regex", "matches", "pattern"})

// Modifiers that keep the schema's output alphabet.
var numericConstraints = membershipOf([]string{
	"positive",
	"negative",
	"nonpositive",
	"nonnegative",
	"multipleOf",
	"step",
	"gt",
	"gte",
	"lt",
	"lte",
	"finite",
	"safe",
})
var neutralModifiers = membershipOf([]string{
	"min",
	"max",
	"length",
	"nonempty",
	"trim",
	"toLowerCase",
	"toUpperCase",
	"lowercase",
	"uppercase",
	"optional",
	"nullable",
	"nullish",
	"default",
	"describe",
	"email",
	"url",
	"startsWith",
	"endsWith",
	"includes",
	"required",
	"notRequired",
	"defined",
	"strict",
	"label",
	"meta",
	"openapi",
	"refine",
	"superRefine",
	"catch",
	"brand",
	"readonly",
	"passthrough",
	"strip",
	"partial",
	"deepPartial",
	"pick",
	"omit",
	"allow",
	"empty",
	"messages",
	"message",
	"unknown",
	"options",
	"prefs",
	"noUnknown",
	"array",
})

// schemaLibrary is "" for the TS undefined.
func schemaLibrary(identifier *ast.Node, typeChecker *checker.Checker) string {
	binding := securitybindings.ImportedFrom(identifier, typeChecker)
	if binding == nil {
		return ""
	}
	name, _, _ := strings.Cut(binding.Module, "/")
	if schemaModules[name] {
		return name
	}
	return ""
}

// The schema expression a name refers to: the initializer of a `const`, through imports of project
// files. nil when undefined.
func schemaExpression(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := skipOuterExpressions(node)
	for depth := 0; current != nil && ast.IsIdentifier(current) && depth < MaxSchemaDepth; depth++ {
		if schemaLibrary(current, typeChecker) != "" {
			return current
		}
		declaration := LocalDeclaration(current, typeChecker)
		var initializer *ast.Node
		if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
			initializer = declaration.Initializer()
		}
		current = skipOuterExpressions(initializer)
	}
	return current
}

// The library of the chain's root identifier (`z` in `z.string().uuid()`); "" for the TS undefined.
func chainLibrary(node *ast.Node, typeChecker *checker.Checker) string {
	current := schemaExpression(node, typeChecker)
	for depth := 0; current != nil && depth < MaxSchemaDepth; depth++ {
		if ast.IsIdentifier(current) {
			return schemaLibrary(current, typeChecker)
		}
		if ast.IsCallExpression(current) {
			current = skipOuterExpressions(current.Expression())
		} else if ast.IsPropertyAccessExpression(current) {
			current = schemaExpression(current.Expression(), typeChecker)
		} else {
			return ""
		}
	}
	return ""
}

func literalList(call *ast.Node) bool {
	list := skipOuterExpressions(argumentAt(tsx.Arguments(call), 0))
	return list != nil && ast.IsArrayLiteralExpression(list) && len(list.Elements()) > 0 && allLiteralValues(list.Elements())
}

func literalArguments(call *ast.Node) bool {
	values := tsx.Arguments(call)
	if len(values) == 1 {
		if list := skipOuterExpressions(values[0]); ast.IsArrayLiteralExpression(list) {
			values = list.Elements()
		}
	}
	return len(values) > 0 && allLiteralValues(values)
}

// allLiteralValues is `values.every(isLiteralValue)`.
func allLiteralValues(values []*ast.Node) bool {
	for _, value := range values {
		if !isLiteralValue(value) {
			return false
		}
	}
	return true
}

func isLiteralValue(value *ast.Node) bool {
	value = skipOuterExpressions(value)
	if ast.IsPrefixUnaryExpression(value) {
		unary := value.AsPrefixUnaryExpression()
		return unary.Operator == ast.KindMinusToken && ast.IsNumericLiteral(skipOuterExpressions(unary.Operand))
	}
	return ast.IsStringLiteralLike(value) ||
		ast.IsNumericLiteral(value) ||
		value.Kind == ast.KindNullKeyword ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword
}

// ObjectFields returns the fields of an object-literal schema in insertion order; nil when undefined.
func ObjectFields(literal *ast.Node, typeChecker *checker.Checker) *jskit.Map[string, *ast.Node] {
	if literal == nil {
		return nil
	}
	value := schemaExpression(literal, typeChecker)
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	fields := jskit.NewMap[string, *ast.Node]()
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		node := property.Name()
		if ast.IsPropertyAssignment(property) {
			node = property.Initializer()
		}
		name, hasName := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !hasName {
			return nil
		}
		fields.Set(name, node)
	}
	return fields
}

const superstructModule = "superstruct"

// superstructExport is "" for the TS undefined.
func superstructExport(call *ast.Node, callee *ast.Node, typeChecker *checker.Checker) string {
	if !secexposure.FileMentions(ast.GetSourceFileOfNode(callee), []string{superstructModule}) {
		return ""
	}
	var member *ast.Node
	if ast.IsPropertyAccessExpression(callee) {
		member = callee
	}
	receiver := callee
	if member != nil {
		receiver = skipOuterExpressions(member.Expression())
	}
	binding := securitybindings.ImportedFrom(receiver, typeChecker)
	if binding == nil || binding.Module != superstructModule || (member != nil && (binding.Exported == nil || *binding.Exported != "*")) {
		return ""
	}
	// A project alias can resolve this specifier to a local helper. Let its actual return flow decide.
	if signature := typeChecker.GetResolvedSignature(call); signature != nil {
		if declaration := signature.Declaration(); declaration != nil && queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
			return ""
		}
	}
	if member != nil {
		return member.Name().Text()
	}
	if binding.Exported != nil {
		return *binding.Exported
	}
	return ""
}

func closedShape() *model.SchemaShape { return &model.SchemaShape{Kind: "closed"} }

func openShape() *model.SchemaShape { return &model.SchemaShape{Kind: "open"} }

func superstructShape(name string, call *ast.Node, typeChecker *checker.Checker) *model.SchemaShape {
	arguments := tsx.Arguments(call)
	if (name == "number" || name == "integer") && len(arguments) == 0 {
		return closedShape()
	}
	if name == "enums" && len(arguments) == 1 {
		values := skipOuterExpressions(arguments[0])
		if ast.IsArrayLiteralExpression(values) && literalArguments(call) {
			return closedShape()
		}
	}
	if name == "object" || name == "type" {
		fields := ObjectFields(argumentAt(arguments, 0), typeChecker)
		if fields != nil {
			return &model.SchemaShape{Kind: "object", Fields: fields, KeepsUnknownFields: name == "type"}
		}
	}
	return nil
}

// A pattern closes the value when it leaves out `sinkKind`'s syntax (see sink-alphabets). sinkKind "" is undefined.
func closedRefinement(name string, call *ast.Node, typeChecker *checker.Checker, sinkKind model.SinkKind) bool {
	if sinkKind == model.SinkKindProtoKey && name == "alphanum" {
		return false
	}
	arguments := tsx.Arguments(call)
	pattern, options := argumentAt(arguments, 0), argumentAt(arguments, 1)
	if patternRefinements[name] {
		return pattern != nil && taintpath.KeepsMatchMeaning(options, typeChecker) && taintpath.ClosesForSink(pattern, sinkKind, typeChecker)
	}
	if name == "valid" || name == "oneOf" || name == "equals" {
		return literalArguments(call)
	}
	return closedRefinements[name]
}

func baseShape(name string, call *ast.Node, typeChecker *checker.Checker, depth int, sinkKind model.SinkKind) *model.SchemaShape {
	if openBases[name] {
		return openShape()
	}
	if (name == "enum" || name == "enum_" || name == "picklist") && !literalList(call) {
		return openShape()
	}
	if name == "literal" && !literalArguments(call) {
		return openShape()
	}
	if closedBases[name] {
		return closedShape()
	}
	arguments := tsx.Arguments(call)
	if name == "object" || name == "strictObject" || name == "looseObject" {
		var fields *jskit.Map[string, *ast.Node]
		if len(arguments) > 0 {
			fields = ObjectFields(arguments[0], typeChecker)
		} else {
			fields = jskit.NewMap[string, *ast.Node]()
		}
		if fields == nil {
			return nil
		}
		return &model.SchemaShape{
			Kind:               "object",
			Fields:             fields,
			KeepsUnknownFields: name == "looseObject" || chainLibrary(call, typeChecker) == "yup",
		}
	}
	if name == "array" {
		first := argumentAt(arguments, 0)
		if first == nil {
			return nil
		}
		element := schemaShapeAt(first, typeChecker, depth+1, sinkKind)
		if element == nil {
			return nil
		}
		if element.Kind == "closed" {
			return element
		}
		return openShape()
	}
	if name == "union" {
		var members []*ast.Node
		if first := skipOuterExpressions(argumentAt(arguments, 0)); first != nil && ast.IsArrayLiteralExpression(first) {
			members = first.Elements()
		}
		shapes := make([]*model.SchemaShape, len(members))
		for index, member := range members {
			shapes[index] = schemaShapeAt(member, typeChecker, depth+1, sinkKind)
		}
		if len(shapes) == 0 || slices.Contains(shapes, nil) {
			return nil
		}
		for _, shape := range shapes {
			if shape.Kind != "closed" {
				return openShape()
			}
		}
		return closedShape()
	}
	if name == "pipe" {
		return pipeShape(call, typeChecker, depth, sinkKind)
	}
	return nil
}

// A later transform can widen the output again after a validator has narrowed it.
func pipeShape(call *ast.Node, typeChecker *checker.Checker, depth int, sinkKind model.SinkKind) *model.SchemaShape {
	arguments := tsx.Arguments(call)
	var shape *model.SchemaShape
	if len(arguments) > 0 {
		shape = schemaShapeAt(arguments[0], typeChecker, depth+1, sinkKind)
	}
	for _, action := range sliceFrom(arguments, 1) {
		actionCall := skipOuterExpressions(action)
		method := ""
		if ast.IsCallExpression(actionCall) {
			method = valibotMethod(actionCall, typeChecker)
		}
		if method == "" {
			shape = nil
			continue
		}
		if closedRefinement(method, actionCall, typeChecker, sinkKind) {
			shape = closedShape()
		} else if method == "transform" || method == "transformAsync" || method == "rawTransform" || method == "rawTransformAsync" {
			shape = openShape()
		}
	}
	return shape
}

var joiOutputMethods = membershipOf([]string{"strip", "raw", "result"})
var joiConversionMethods = membershipOf([]string{"strict", "prefs", "preferences", "options"})

type schemaSetting struct {
	name string
	// argument is nil when undefined.
	argument *ast.Node
}

func lastSchemaSetting(node *ast.Node, methods map[string]bool, typeChecker *checker.Checker) *schemaSetting {
	current := schemaExpression(node, typeChecker)
	for depth := 0; current != nil && ast.IsCallExpression(current) && depth < MaxSchemaDepth; depth++ {
		callee := skipOuterExpressions(current.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return nil
		}
		name := callee.Name().Text()
		if methods[name] {
			return &schemaSetting{name: name, argument: skipOuterExpressions(argumentAt(tsx.Arguments(current), 0))}
		}
		current = schemaExpression(callee.Expression(), typeChecker)
	}
	return nil
}

// SchemaShape returns the shape of a schema node, or nil when the schema is not understood. sinkKind is nil when
// undefined; depth is the TypeScript parameter defaulting to 0.
func SchemaShape(node *ast.Node, typeChecker *checker.Checker, depth int, sinkKind *model.SinkKind) *model.SchemaShape {
	var kind model.SinkKind
	if sinkKind != nil {
		kind = *sinkKind
	}
	return schemaShapeAt(node, typeChecker, depth, kind)
}

// schemaShapeAt is SchemaShape with the sink kind "" for undefined.
//
// These Joi methods share one output flag. Raw input satisfies a closed scalar constraint only
// when conversion was disabled; it can otherwise differ from the validated value.
func schemaShapeAt(node *ast.Node, typeChecker *checker.Checker, depth int, sinkKind model.SinkKind) *model.SchemaShape {
	shape := schemaValueShape(node, typeChecker, depth, sinkKind)
	if chainLibrary(node, typeChecker) != "joi" {
		return shape
	}
	setting := lastSchemaSetting(node, joiOutputMethods, typeChecker)
	if setting == nil {
		return shape
	}
	name, argument := setting.name, setting.argument
	if name == "result" && argument != nil && ast.IsStringLiteralLike(argument) && argument.Text() == "strip" {
		return closedShape()
	}
	if name != "result" && argument != nil && argument.Kind == ast.KindFalseKeyword {
		return shape
	}
	if name == "strip" {
		if argument == nil || argument.Kind == ast.KindTrueKeyword {
			return closedShape()
		}
		return shape
	}
	conversion := lastSchemaSetting(node, joiConversionMethods, typeChecker)
	if shape != nil && shape.Kind == "closed" &&
		conversion != nil && conversion.name == "strict" &&
		(conversion.argument == nil || conversion.argument.Kind == ast.KindTrueKeyword) {
		return shape
	}
	return openShape()
}

// { kind: 'open' }, { kind: 'closed' }, { kind: 'object', fields }, or nil when the schema is
// not understood. A recognized parser then propagates the input conservatively.
func schemaValueShape(node *ast.Node, typeChecker *checker.Checker, depth int, sinkKind model.SinkKind) *model.SchemaShape {
	if depth > MaxSchemaDepth {
		return nil
	}
	expression := schemaExpression(node, typeChecker)
	if expression == nil || !ast.IsCallExpression(expression) {
		return nil
	}
	callee := skipOuterExpressions(expression.Expression())
	if structFactory := superstructExport(expression, callee, typeChecker); structFactory != "" {
		return superstructShape(structFactory, expression, typeChecker)
	}
	if ast.IsIdentifier(callee) {
		if method := valibotMethod(expression, typeChecker); method != "" {
			return baseShape(method, expression, typeChecker, depth, sinkKind)
		}
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	name := callee.Name().Text()
	receiver := skipOuterExpressions(callee.Expression())
	// `z.string()`, `Joi.number()`, `z.coerce.number()`
	root := receiver
	if ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "coerce" {
		root = receiver.Expression()
	}
	if ast.IsIdentifier(root) && schemaLibrary(root, typeChecker) != "" {
		return baseShape(name, expression, typeChecker, depth, sinkKind)
	}
	shape := schemaValueShape(receiver, typeChecker, depth+1, sinkKind)
	if shape == nil {
		if chainLibrary(receiver, typeChecker) != "" && closedRefinement(name, expression, typeChecker, sinkKind) {
			return closedShape()
		}
		return nil
	}
	return refinedShape(shape, callee, expression, typeChecker, sinkKind)
}

func refinedShape(shape *model.SchemaShape, callee *ast.Node, expression *ast.Node, typeChecker *checker.Checker, sinkKind model.SinkKind) *model.SchemaShape {
	name := callee.Name().Text()
	receiver := skipOuterExpressions(callee.Expression())
	arguments := tsx.Arguments(expression)
	// Joi checks allowed references before its ordinary refinements. A sibling value admitted this
	// way keeps its provenance even when the base and the following numeric rules look closed.
	if shape.Kind == "dynamic-allowlist" {
		return shape
	}
	if (name == "catch" || name == "default") && !literalArguments(expression) {
		return &model.SchemaShape{Kind: "open", Fallback: argumentAt(arguments, 0)}
	}
	if (name == "raw" || name == "result" || name == "strip") && chainLibrary(receiver, typeChecker) == "joi" {
		return shape
	}
	if name == "allow" && chainLibrary(receiver, typeChecker) == "joi" && !literalArguments(expression) {
		return &model.SchemaShape{Kind: "dynamic-allowlist"}
	}
	if shape.Kind == "closed" && numericConstraints[name] {
		return shape
	}
	if shape.Kind == "object" && name == "unknown" && chainLibrary(receiver, typeChecker) == "joi" {
		argument := skipOuterExpressions(argumentAt(arguments, 0))
		widened := *shape
		widened.KeepsUnknownFields = argument == nil || argument.Kind != ast.KindFalseKeyword
		return &widened
	}
	if shape.Kind == "object" && name == "passthrough" {
		widened := *shape
		widened.KeepsUnknownFields = true
		return &widened
	}
	if shape.Kind == "object" && (name == "strict" || name == "strip") && chainLibrary(receiver, typeChecker) == "zod" {
		narrowed := *shape
		narrowed.KeepsUnknownFields = false
		return &narrowed
	}
	if closedRefinement(name, expression, typeChecker, sinkKind) {
		return closedShape()
	}
	if shape.Kind == "object" && (name == "extend" || name == "keys" || name == "shape") {
		added := ObjectFields(argumentAt(arguments, 0), typeChecker)
		if added == nil {
			return nil
		}
		merged := jskit.NewMap[string, *ast.Node]()
		if shape.Fields != nil {
			shape.Fields.Each(func(key string, value *ast.Node) { merged.Set(key, value) })
		}
		added.Each(func(key string, value *ast.Node) { merged.Set(key, value) })
		extended := *shape
		extended.Fields = merged
		return &extended
	}
	if neutralModifiers[name] || patternRefinements[name] {
		return shape
	}
	return nil
}

// valibotMethod is "" for the TS undefined.
func valibotMethod(call *ast.Node, typeChecker *checker.Checker) string {
	callee := skipOuterExpressions(call.Expression())
	if ast.IsIdentifier(callee) {
		binding := securitybindings.ImportedFrom(callee, typeChecker)
		if binding != nil && binding.Module == "valibot" && binding.Exported != nil {
			return *binding.Exported
		}
	}
	if ast.IsPropertyAccessExpression(callee) && chainLibrary(call, typeChecker) == "valibot" {
		return callee.Name().Text()
	}
	return ""
}

func valibotCall(call *ast.Node, method string) *model.SchemaCall {
	arguments := tsx.Arguments(call)
	if method == "parse" || method == "parseAsync" {
		return &model.SchemaCall{Schema: argumentAt(arguments, 0), Input: argumentAt(arguments, 1)}
	}
	if method == "safeParse" || method == "safeParseAsync" {
		return &model.SchemaCall{Schema: argumentAt(arguments, 0), Input: argumentAt(arguments, 1), Wrapper: "output"}
	}
	return nil
}

// SchemaCall recognizes `schema.parse(input)` and friends: { input, schema, wrapper } where `wrapper` names the result
// field that holds the parsed value (`safeParse(...).data`, joi's `validate(...).value`, valibot's
// `safeParse(...).output`); nil when the call is not one.
func SchemaCall(call *ast.Node, typeChecker *checker.Checker) *model.SchemaCall {
	callee := skipOuterExpressions(call.Expression())
	arguments := tsx.Arguments(call)
	structMethod := superstructExport(call, callee, typeChecker)
	if structMethod == "create" || structMethod == "mask" {
		return &model.SchemaCall{Input: argumentAt(arguments, 0), Schema: argumentAt(arguments, 1)}
	}
	if ast.IsIdentifier(callee) {
		return valibotCall(call, valibotMethod(call, typeChecker))
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	receiver := skipOuterExpressions(callee.Expression())
	// valibot and joi take the schema as an argument: `v.parse(schema, input)`, `Joi.attempt(input,
	// schema)`.
	if ast.IsIdentifier(receiver) {
		library := schemaLibrary(receiver, typeChecker)
		if library == "valibot" {
			return valibotCall(call, method)
		}
		if library == "joi" && method == "attempt" {
			return &model.SchemaCall{Schema: argumentAt(arguments, 1), Input: argumentAt(arguments, 0)}
		}
		if library != "" {
			return nil
		}
	}
	library := chainLibrary(receiver, typeChecker)
	if library == "" {
		return nil
	}
	input := argumentAt(arguments, 0)
	if method == "parse" || method == "parseAsync" || method == "validateSync" || method == "validateAsync" {
		return &model.SchemaCall{Schema: receiver, Input: input}
	}
	if method == "safeParse" || method == "safeParseAsync" {
		return &model.SchemaCall{Schema: receiver, Input: input, Wrapper: "data"}
	}
	if method == "validate" {
		wrapper := ""
		if library == "joi" {
			wrapper = "value"
		}
		return &model.SchemaCall{Schema: receiver, Input: input, Wrapper: wrapper}
	}
	return nil
}

// password-hash-in-response: a request handler sends a record read from the ORM without a field
// selection, and the record's type still holds a password or hash field. The read may sit one hop
// away, in a constructor-injected service method that returns it whole.
package exposureprototype

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/request"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// PasswordResponseNamespace holds the password response checks. Every file of this package has its own table, so the
// name carries the file stem. Registered in register.go.
var PasswordResponseNamespace model.SecurityCheckModule

const passwordResponseRuleId = "password-hash-in-response"

var passwordField = jsre.MustCompile(`^(?:password|passwordHash|hashedPassword|password_hash|hash)$`, "i")
var ormReadMethods = map[string]bool{
	"findUnique":        true,
	"findUniqueOrThrow": true,
	"findFirst":         true,
	"findFirstOrThrow":  true,
	"findMany":          true,
	"create":            true,
	"update":            true,
	"findOne":           true,
	"findOneBy":         true,
	"findOneOrFail":     true,
	"findOneByOrFail":   true,
	"save":              true,
	"findById":          true,
	"findByPk":          true,
}
var ormModules = map[string]bool{"@prisma/client": true, "typeorm": true, "mongoose": true, "sequelize": true, "sequelize-typescript": true}

// Prisma clients are usually local instances (`prisma.user`, `this.prisma.user`), so their shape
// names them.
var prismaReceiver = jsre.MustCompile(`\bprisma\w*\.\w+$`, "i")

// Any of these in the options narrows the columns read, so the result is judged clean.
var selectionOptions = []string{"select", "omit", "attributes", "projection"}

// Mongoose and Sequelize take a projection or options object second; it may drop the field.
var projectionMethods = map[string]bool{"findOne": true, "findById": true, "findByPk": true}

// Query-builder steps that keep the whole document: `User.findById(id).lean().exec()`.
var passThroughChainMethods = map[string]bool{"exec": true, "lean": true, "populate": true, "orFail": true}

// /^(?:res|response|reply|ctx|c|NextResponse|Response)$/ has no wildcards, so a set is the same test.
var responseReceiver = map[string]bool{"res": true, "response": true, "reply": true, "ctx": true, "c": true, "NextResponse": true, "Response": true}
var responseMethods = map[string]bool{"json": true, "send": true, "jsonp": true}

const maxAliasDepth = 3

var hiddenFieldDecorators = map[string]bool{"Exclude": true}

func describe(field string) string {
	return "A user record read without a field selection is sent in the response with its `" + field + "` field, so the password hash reaches the client. Return only safe fields: select the fields you need or omit the password hash."
}

// literalMember is literalMemberValue reduced to what the chained `&&` of the TS reads: nil for both undefined and null.
func literalMember(receiver *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	value, _ := secexposure.LiteralMemberValue(receiver, name, typeChecker)
	return value
}

// defaultScopeExcludes reports whether a Sequelize `define` call's default scope leaves the field out.
func defaultScopeExcludes(define *ast.Node, field string, typeChecker *checker.Checker) bool {
	options := astkit.Argument(define, 2)
	var scope, attributes, excluded *ast.Node
	if options != nil {
		scope = literalMember(options, "defaultScope", typeChecker)
	}
	if scope != nil {
		attributes = literalMember(scope, "attributes", typeChecker)
	}
	if attributes != nil {
		excluded = literalMember(attributes, "exclude", typeChecker)
	}
	if excluded == nil || !ast.IsArrayLiteralExpression(excluded) {
		return false
	}
	for _, item := range excluded.Elements() {
		if ast.IsStringLiteralLike(item) && item.Text() == field {
			return true
		}
	}
	return false
}

func modelHidesField(read *ast.Node, field string, context *model.SecurityRuleContext) bool {
	callee := unwrap(read.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(tsx.Unreparse(callee.Expression())) {
		return false
	}
	typeChecker := context.Checker
	modelDeclaration := sharedmisc.ConstInitializer(tsx.Unreparse(callee.Expression()), typeChecker)
	if modelDeclaration == nil || !ast.IsCallExpression(modelDeclaration) {
		return false
	}
	library := context.LibraryCall(modelDeclaration)
	libraryModule := ""
	if library != nil && library.Module != nil {
		libraryModule = *library.Module
	}
	if library != nil && library.Module != nil && libraryModule == "sequelize" {
		if method, ok := secexposure.MethodName(modelDeclaration); ok && method == "define" {
			return defaultScopeExcludes(modelDeclaration, field, typeChecker)
		}
	}
	if library == nil || library.Module == nil || libraryModule != "mongoose" {
		return false
	}
	libraryMember := library.Method
	if libraryMember == nil {
		libraryMember = library.Exported
	}
	if libraryMember == nil || *libraryMember != "model" {
		return false
	}
	argument := unwrap(astkit.Argument(modelDeclaration, 1))
	schema := argument
	if argument != nil && ast.IsIdentifier(argument) {
		schema = sharedmisc.ConstInitializer(argument, typeChecker)
	}
	if schema == nil || !ast.IsNewExpression(schema) {
		return false
	}
	constructor := coresyntaxast.ImportedMember(tsx.Unreparse(schema.Expression()), typeChecker)
	if constructor == nil || constructor.Module != "mongoose" || constructor.Exported == nil || *constructor.Exported != "Schema" {
		return false
	}
	fields := astkit.Argument(schema, 0)
	var options *ast.Node
	if fields != nil {
		options = literalMember(fields, field, typeChecker)
	}
	if options == nil {
		return false
	}
	selected := literalMember(options, "select", typeChecker)
	return selected != nil && selected.Kind == ast.KindFalseKeyword
}

func isOrmCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := unwrap(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	if prismaReceiver.Test(nodeText(unwrap(callee.Expression()))) {
		return true
	}
	info := context.LibraryCall(call)
	return info != nil && info.Module != nil && ormModules[*info.Module]
}

func selectsFields(call *ast.Node, context *model.SecurityRuleContext) bool {
	method, ok := secexposure.MethodName(call)
	if ok && projectionMethods[method] && len(tsx.Arguments(call)) > 1 {
		return true
	}
	options := secexposure.ObjectLiteralOf(astkit.Argument(call, 0), context.Checker)
	if options == nil {
		return false
	}
	for _, name := range selectionOptions {
		if secexposure.LiteralsFindProperty(options, name) != nil {
			return true
		}
	}
	return false
}

// decoratorName; ok is false where the TS returns undefined.
func decoratorName(decorator *ast.Node) (name string, ok bool) {
	callee := tsx.Unreparse(decorator.Expression())
	if ast.IsCallExpression(callee) {
		callee = tsx.Unreparse(callee.Expression())
	}
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	return "", false
}

// `@Column({ select: false })`, `@Prop({ select: false })` or class-transformer `@Exclude()` on the
// field.
func isHiddenByDecorator(decorator *ast.Node) bool {
	if name, ok := decoratorName(decorator); ok && hiddenFieldDecorators[name] {
		return true
	}
	expression := tsx.Unreparse(decorator.Expression())
	var options *ast.Node
	if ast.IsCallExpression(expression) {
		options = unwrap(astkit.Argument(expression, 0))
	}
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	selected := secexposure.LiteralsFindProperty(options, "select")
	return selected != nil && selected.Value.Kind == ast.KindFalseKeyword
}

func isHiddenField(symbol *ast.Symbol) bool {
	for _, declaration := range symbol.Declarations {
		if !ast.CanHaveDecorators(declaration) {
			continue
		}
		for _, decorator := range declaration.Decorators() {
			if isHiddenByDecorator(decorator) {
				return true
			}
		}
	}
	return false
}

var nodeModulesFolder = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")

// A `toJSON` written in the project decides what the record serializes to.
func hasOwnToJson(recordType *checker.Type, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetPropertyOfType(recordType, "toJSON")
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		file := ast.GetSourceFileOfNode(declaration)
		if !file.IsDeclarationFile && !nodeModulesFolder.Test(file.FileName()) {
			return true
		}
	}
	return false
}

func recordTypes(typeOfRecords *checker.Type, typeChecker *checker.Checker) []*checker.Type {
	awaited := typeChecker.LoadwiseGetAwaitedType(typeOfRecords)
	if awaited == nil {
		awaited = typeOfRecords
	}
	awaited = typeChecker.GetNonNullableType(awaited)
	element := awaited
	if typeChecker.IsArrayType(awaited) {
		element = typeChecker.GetTypeArguments(awaited)[0]
	}
	if element.IsUnion() && element.Types() != nil {
		return element.Types()
	}
	return []*checker.Type{element}
}

// The password-like field the read result exposes; ok is false where the TS returns undefined.
func exposedPasswordField(call *ast.Node, typeChecker *checker.Checker) (name string, ok bool) {
	for _, record := range recordTypes(typeChecker.GetTypeAtLocation(call), typeChecker) {
		if record.Flags()&checker.TypeFlagsAny != 0 || hasOwnToJson(record, typeChecker) {
			continue
		}
		for _, property := range typeChecker.GetPropertiesOfType(record) {
			if !passwordField.Test(property.Name) {
				continue
			}
			if !isHiddenField(property) {
				return property.Name, true
			}
			break
		}
	}
	return "", false
}

func passwordResponseIsResponseCall(call *ast.Node) bool {
	callee := unwrap(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !responseMethods[callee.Name().Text()] {
		return false
	}
	receiver := unwrap(callee.Expression())
	for ast.IsCallExpression(receiver) {
		inner := unwrap(receiver.Expression())
		if !ast.IsPropertyAccessExpression(inner) {
			break
		}
		receiver = unwrap(inner.Expression())
	}
	return ast.IsIdentifier(receiver) && responseReceiver[receiver.Text()]
}

// `{ ...user, password: undefined }` overrides the field it spreads in.
func overridesPassword(literal *ast.Node) bool {
	for _, property := range literal.Properties() {
		name := property.Name()
		if name == nil {
			continue
		}
		text, _ := secexposure.NameText(name)
		if passwordField.Test(text) {
			return true
		}
	}
	return false
}

func isPassThroughChain(access *ast.Node) bool {
	call := tsx.Parent(access)
	return ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == access && passThroughChainMethods[access.Name().Text()]
}

// `delete user.password`, `user.password = undefined` or `user = sanitize(user)` before the
// response.
func isStrippingUse(use *ast.Node) bool {
	outer := outermostWrapper(use)
	parent := tsx.Parent(outer)
	if ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == outer {
		return true
	}
	if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != outer || !passwordField.Test(parent.Name().Text()) {
		return false
	}
	holder := tsx.Parent(parent)
	return ast.IsDeleteExpression(holder) || (ast.IsBinaryExpression(holder) && tsx.Unreparse(holder.AsBinaryExpression().Left) == parent)
}

// `(user as any)` or `user!` around a use.
func outermostWrapper(node *ast.Node) *ast.Node {
	outer := node
	for {
		parent := tsx.Parent(outer)
		if !ast.IsParenthesizedExpression(parent) && !ast.IsAsExpression(parent) && !ast.IsNonNullExpression(parent) {
			return outer
		}
		outer = parent
	}
}

// `{ user }` names the property, so the variable it reads comes from the shorthand lookup.
func referencedSymbol(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(identifier)
	if ast.IsShorthandPropertyAssignment(parent) {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

func usesOf(name *ast.Node, handler *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(name)
	found := []*ast.Node{}
	body := securitybindings.BodyOf(handler)
	if body == nil {
		return found
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node != name && referencedSymbol(node, typeChecker) == symbol {
			found = append(found, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return found
}

func aliasReachesResponse(name *ast.Node, handler *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if !ast.IsIdentifier(name) || depth >= maxAliasDepth {
		return false
	}
	uses := usesOf(name, handler, typeChecker)
	for _, use := range uses {
		if isStrippingUse(use) {
			return false
		}
	}
	for _, use := range uses {
		if reachesResponse(use, handler, typeChecker, depth+1) {
			return true
		}
	}
	return false
}

// True when a project function returns its `argIndex` parameter whole, possibly wrapped, without
// stripping the password (`res.json(envelope(user))`). Declared or library functions are treated as
// mappers.
func helperPreservesValue(call *ast.Node, argIndex int, typeChecker *checker.Checker) bool {
	if argIndex < 0 {
		return false
	}
	signature := typeChecker.GetResolvedSignature(call)
	var fn *ast.Node
	if signature != nil {
		fn = signature.Declaration()
	}
	if fn == nil || !ast.IsFunctionLike(fn) || securitybindings.BodyOf(fn) == nil || ast.GetSourceFileOfNode(fn).IsDeclarationFile {
		return false
	}
	parameters := tsx.Parameters(fn)
	if argIndex >= len(parameters) || !ast.IsIdentifier(parameters[argIndex].Name()) {
		return false
	}
	uses := usesOf(parameters[argIndex].Name(), fn, typeChecker)
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		if isStrippingUse(use) {
			return false
		}
	}
	for _, use := range uses {
		if usePreservesValue(use, fn) {
			return true
		}
	}
	return false
}

func usePreservesValue(use *ast.Node, fn *ast.Node) bool {
	for current, parent := use, tsx.Parent(use); parent != nil && parent != fn; current, parent = parent, tsx.Parent(parent) {
		if ast.IsReturnStatement(parent) {
			return tsx.FindAncestor(parent, ast.IsFunctionLike) == fn
		}
		if ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == current {
			return parent == fn
		}
		if ast.IsObjectLiteralExpression(parent) && overridesPassword(parent) {
			return false
		}
		if !isTransparent(parent, current) {
			return false
		}
	}
	return false
}

// A recognized response call sends the row, a wrapping helper carries it upward, and a mapper
// stops tracing it. Framework wrappers still have to reach the actual response. decided is false where the TS returns
// undefined.
func responseThroughCall(call *ast.Node, value *ast.Node, typeChecker *checker.Checker, depth int, handler *ast.Node) (result bool, decided bool) {
	argumentIndex := -1
	for index, argument := range astkit.Arguments(call) {
		if argument == value {
			argumentIndex = index
			break
		}
	}
	if argumentIndex < 0 {
		return false, true
	}
	if request.IsFrameworkResponseCall(call) {
		if argumentIndex == 0 {
			return false, false
		}
		return false, true
	}
	// A sender that runs inside a closure the handler never invokes does not send this value.
	direct := handler != nil && ast.IsFunctionLike(handler) && tsx.FindAncestor(call, ast.IsFunctionLike) == handler
	if request.IsH3SendCall(call, value) {
		return direct, true
	}
	if passwordResponseIsResponseCall(call) || (direct && requestsources.IsFunctionLikeDeclaration(handler) && request.IsAdonisResponseCall(call, handler)) {
		return true, true
	}
	if depth < maxAliasDepth && helperPreservesValue(call, argumentIndex, typeChecker) {
		return false, false
	}
	return false, true
}

// True when `value` is sent whole: returned from the handler or passed to `res.json`, possibly
// wrapped in an object or array or stored in a local first. Field reads, method calls and calls to
// mappers or DTOs stop the walk; a project helper that returns the value whole is followed one call
// deep.
func reachesResponse(value *ast.Node, handler *ast.Node, typeChecker *checker.Checker, depth int) bool {
	var frameworkHandler *ast.Node
	if requestsources.IsFunctionLikeDeclaration(handler) {
		frameworkHandler = handler
	}
	sendsReturnValue := frameworkHandler == nil || request.FrameworkHandlerKind(frameworkHandler) != request.FrameworkHandlerKindKoa
	next := value
	for tsx.Parent(next) != nil {
		current := next
		parent := tsx.Parent(current)
		next = parent
		if ast.IsReturnStatement(parent) {
			return sendsReturnValue && tsx.FindAncestor(parent, ast.IsFunctionLike) == handler
		}
		if ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == current {
			return sendsReturnValue && parent == handler
		}
		if frameworkHandler != nil && ast.IsBinaryExpression(parent) &&
			request.IsKoaBodyWrite(parent, current, frameworkHandler) &&
			tsx.FindAncestor(parent, ast.IsFunctionLike) == frameworkHandler {
			return true
		}
		if ast.IsCallExpression(parent) {
			if tracked, decided := responseThroughCall(parent, current, typeChecker, depth, handler); decided {
				return tracked
			}
			continue
		}
		if ast.IsVariableDeclaration(parent) {
			return tsx.Unreparse(parent.Initializer()) == current && aliasReachesResponse(parent.Name(), handler, typeChecker, depth)
		}
		if ast.IsPropertyAccessExpression(parent) {
			if tsx.Unreparse(parent.Expression()) != current || !isPassThroughChain(parent) {
				return false
			}
			next = tsx.Parent(parent)
			continue
		}
		if ast.IsObjectLiteralExpression(parent) && overridesPassword(parent) {
			return false
		}
		if !isTransparent(parent, current) {
			return false
		}
	}
	return false
}

func isTransparent(parent *ast.Node, current *ast.Node) bool {
	return ast.IsAwaitExpression(parent) ||
		ast.IsParenthesizedExpression(parent) ||
		ast.IsAsExpression(parent) ||
		ast.IsNonNullExpression(parent) ||
		ast.IsSatisfiesExpression(parent) ||
		ast.IsObjectLiteralExpression(parent) ||
		ast.IsArrayLiteralExpression(parent) ||
		ast.IsSpreadElement(parent) ||
		ast.IsSpreadAssignment(parent) ||
		ast.IsShorthandPropertyAssignment(parent) ||
		(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == current) ||
		(ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition != current)
}

func isUnselectedOrmRead(call *ast.Node, context *model.SecurityRuleContext) bool {
	method, ok := secexposure.MethodName(call)
	return ok && ormReadMethods[method] && isOrmCall(call, context) && !selectsFields(call, context)
}

// `this.users.findOne(id)` where `users` is a constructor parameter property, as Nest injects
// services.
func isInjectedMemberCall(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := unwrap(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	member := unwrap(callee.Expression())
	if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()).Kind != ast.KindThisKeyword {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(member.Name())
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil && ast.IsParameterPropertyDeclaration(declaration, declaration.Parent)
}

// The ORM read the injected project method returns whole, followed one hop into the service, or
// nil.
func serviceReturnedRead(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	signature := context.Checker.GetResolvedSignature(call)
	var method *ast.Node
	if signature != nil {
		method = signature.Declaration()
	}
	if method == nil || !ast.IsMethodDeclaration(method) || method.Body() == nil || ast.GetSourceFileOfNode(method).IsDeclarationFile {
		return nil
	}
	var found *ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found != nil {
			return
		}
		if ast.IsCallExpression(node) && isUnselectedOrmRead(node, context) && reachesResponse(node, method, context.Checker, 0) {
			if _, exposed := exposedPasswordField(node, context.Checker); exposed {
				found = node
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(method.Body())
	return found
}

func passwordResponseCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	isDirectRead := isUnselectedOrmRead(call, context)
	if !isDirectRead && !isInjectedMemberCall(call, context.Checker) {
		return
	}
	handler := requestsources.EnclosingRequestHandler(call)
	if handler == nil || !reachesResponse(call, handler, context.Checker, 0) {
		return
	}
	read := call
	if !isDirectRead {
		read = serviceReturnedRead(call, context)
	}
	if read == nil {
		return
	}
	field, exposed := exposedPasswordField(read, context.Checker)
	if !exposed || modelHidesField(read, field, context) {
		return
	}
	context.Report(call, passwordResponseRuleId, describe(field), "", nil)
}

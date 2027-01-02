// plaintext-password-storage: a request-supplied password is written to the database without being
// hashed. Only writes are judged; a bare password column proves nothing because the hash may be
// applied in a service.
package authcryptoplaintext

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const plaintextPasswordRuleId = "plaintext-password-storage"
const traceSinkKind = model.SinkKindHTML

var passwordKeys = map[string]bool{"password": true, "passwd": true, "pwd": true, "userpassword": true, "userpasswd": true, "user_password": true}

var passwordSpellings = []string{"passw", "Passw", "PASSW", "pwd", "Pwd", "PWD"}

// A value named like one of these words is already a digest or ciphertext.
var hashedWords = map[string]bool{"hash": true, "hashed": true, "digest": true, "encrypted": true, "crypt": true, "cipher": true, "bcrypt": true, "argon": true, "salted": true}
var ormWriteMethods = map[string]bool{
	"create":            true,
	"createMany":        true,
	"bulkCreate":        true,
	"insert":            true,
	"insertOne":         true,
	"insertMany":        true,
	"update":            true,
	"updateOne":         true,
	"updateMany":        true,
	"upsert":            true,
	"save":              true,
	"values":            true,
	"set":               true,
	"findOneAndUpdate":  true,
	"findByIdAndUpdate": true,
	"merge":             true,
}

// Properties that wrap the written columns: Prisma `data`/`create`/`update`, Mongo `$set`, Drizzle
// `set`.
var wrapperProperties = map[string]bool{"data": true, "create": true, "update": true, "$set": true, "set": true, "values": true, "defaults": true}
var sqlRunMethods = map[string]bool{"query": true, "execute": true, "run": true, "exec": true, "raw": true, "unsafe": true, "prepare": true, "all": true, "get": true}
var sqlWritesPassword = jsre.MustCompilePredicate(`\b(?:insert\s+into|update)\b[\s\S]*\b(?:password|passwd|pwd)\b`, `\b(?:insert\s+into|update)\b(?:(?!\b(?:insert\s+into|update)\b)[\s\S])*\b(?:password|passwd|pwd)\b`, "i")

const maxWrapperDepth = 3

var hashFunction = jsre.MustCompile(`^(?:hash(?:Sync|Password)?|scrypt(?:Sync)?|pbkdf2(?:Sync)?)$`, "i")
var hookOperations = map[string][]string{
	"beforeinsert":     {"create", "insert", "save"},
	"beforecreate":     {"create"},
	"beforesave":       {"create", "save"},
	"beforeupdate":     {"update", "save"},
	"beforevalidate":   {"create", "save"},
	"beforebulkcreate": {"bulkCreate"},
}

// Value objects and message builders also have `create`; their receivers say so
// (`LoginCommand.create`).
var nonDatabaseReceiver = jsre.MustCompile(`(?:Command|Dto|Request|Response|Schema|Event|Builder|Factory|Payload|Input|Params|Props|Form|Mock)$`, "")

// hookCache is the `hookCache` WeakMap keyed by program.
var hookCache = rule.NewKey[map[string]bool]("authcryptoplaintext.hookCache")

const hashingAdvice = "Hash it with `bcrypt` or `argon2` before the write and store only the hash."
const untracedReason = "The value is a function parameter; confirm callers hash it before it reaches this write."
const secondHopReason = "Reached through two calls; confirm the intermediate functions hash the value."

// The names below stand for the TypeScript's `string | undefined` with "" for undefined: no check tells the two apart.

func isPasswordKey(name string) bool {
	return passwordKeys[jskit.ToLowerCase(name)]
}

func isHashedName(name string) bool {
	for _, word := range secexposure.NameWords(name) {
		if hashedWords[word] {
			return true
		}
	}
	return false
}

// memberCallee is `call.expression` of a call that IsMemberCall accepted: the property access.
func memberCallee(call *ast.Node) *ast.Node {
	return tsx.Unreparse(call.Expression())
}

// nodeText is `node.getText()`: the node's own source file.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// methodNameOf is `ts.isCallExpression(node) && methodName(node)`: "" for anything else.
func methodNameOf(node *ast.Node) (string, bool) {
	if !ast.IsCallExpression(node) {
		return "", false
	}
	return secexposure.MethodName(node)
}

// lastSegmentOrEmpty is `lastSegment(node)` with "" for undefined.
func lastSegmentOrEmpty(node *ast.Node) string {
	segment, _ := secexposure.LastSegment(node)
	return segment
}

func assignsPasswordHash(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindEqualsToken && isPasswordKey(lastSegmentOrEmpty(binary.Left)) {
			value := secexposure.UnwrapAwaited(binary.Right)
			return ast.IsCallExpression(value) && hashFunction.Test(lastSegmentOrEmpty(value.Expression()))
		}
	}
	return tsx.ForEachChildUntil(node, assignsPasswordHash)
}

var sequelizeModules = map[string]bool{"sequelize": true, "sequelize-typescript": true, "@sequelize/core": true}
var decoratorModules = map[string]bool{
	"typeorm":                           true,
	"@mikro-orm/core":                   true,
	"sequelize-typescript":              true,
	"@sequelize/core/decorators-legacy": true,
}

func isOrmRegistration(call *ast.Node, receiver *ast.Node, pre bool, context *model.SecurityRuleContext) bool {
	var registration *ast.Node
	if signature := context.Checker.GetResolvedSignature(call); signature != nil {
		registration = signature.Declaration()
	}
	if registration != nil {
		module := securitybindings.DeclaringModule(registration, context.Context)
		if pre {
			return module != nil && *module == "mongoose"
		}
		return module != nil && *module != "" && sequelizeModules[*module]
	}
	// With package types absent, require a schema constructor or model base from the ORM.
	if !ast.IsIdentifier(receiver) {
		return false
	}
	if pre {
		schema := sharedmisc.ConstInitializer(receiver, context.Checker)
		if schema == nil || (!ast.IsNewExpression(schema) && !ast.IsCallExpression(schema)) {
			return false
		}
		binding := coresyntaxast.ImportedMember(schema.Expression(), context.Checker)
		return binding != nil && binding.Module == "mongoose" && binding.Exported != nil && *binding.Exported == "Schema"
	}
	var modelClass *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(receiver); symbol != nil {
		modelClass = symbol.ValueDeclaration
	}
	if modelClass == nil || !ast.IsClassDeclaration(modelClass) {
		return false
	}
	var binding *modelBinding
	if base := ast.GetClassExtendsHeritageElement(modelClass); base != nil {
		binding = importedBinding(coresyntaxast.ImportedMember(base.Expression(), context.Checker))
	}
	return binding != nil && sequelizeModules[binding.module] && binding.exported == "Model"
}

// modelBinding is a ModuleBinding whose export is defined.
type modelBinding struct {
	module   string
	exported string
}

func importedBinding(binding *model.ModuleBinding) *modelBinding {
	if binding == nil {
		return nil
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	return &modelBinding{module: binding.Module, exported: exported}
}

// registeredHookResult is the TypeScript's `{ model, operations, body }`; modelName is "" for undefined.
type registeredHookResult struct {
	modelName  string
	operations []string
	body       *ast.Node
}

func registeredHook(node *ast.Node, context *model.SecurityRuleContext) *registeredHookResult {
	if ast.IsMethodDeclaration(node) && ast.IsClassDeclaration(node.Parent) && node.Body() != nil {
		operations := []string{}
		for _, decorator := range node.Decorators() {
			expression := decorator.Expression()
			callee := expression
			if ast.IsCallExpression(expression) {
				callee = expression.Expression()
			}
			binding := coresyntaxast.ImportedMember(callee, context.Checker)
			if binding == nil || binding.Exported == nil || *binding.Exported == "" || !decoratorModules[binding.Module] {
				continue
			}
			operations = append(operations, hookOperations[jskit.ToLowerCase(*binding.Exported)]...)
		}
		modelName := ""
		if className := node.Parent.Name(); className != nil {
			modelName = className.Text()
		}
		return &registeredHookResult{modelName: modelName, operations: operations, body: node.Body()}
	}
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
		return nil
	}
	callee := tsx.Unreparse(node.Expression())
	method := callee.Name().Text()
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return nil
	}
	event := tsx.Unreparse(arguments[0])
	callback := tsx.Unreparse(arguments[len(arguments)-1])
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil
	}
	name := method
	if method == "pre" && ast.IsStringLiteralLike(event) {
		name = "before" + event.Text()
	}
	operations, known := hookOperations[jskit.ToLowerCase(name)]
	receiver := callee.Expression()
	if known && isOrmRegistration(node, receiver, method == "pre", context) {
		return &registeredHookResult{modelName: lastSegmentOrEmpty(receiver), operations: operations, body: callback.Body()}
	}
	return nil
}

var modelKeySuffix = jsre.MustCompile(`(?:Entity|Schema|Model)$`, "i")

func modelKey(name string) string {
	return jskit.ToLowerCase(modelKeySuffix.Replace(name, func(match *jsre.Match) string { return "" }))
}

var preMethod = jsre.MustCompile(`\.pre\b`, "i")

// mayRegisterHook looks for `before` or `.pre` in any case, and leaves the expression for files with a `.pre`.
func mayRegisterHook(text string) bool {
	return secexposure.ContainsFold(text, "before") || (secexposure.ContainsFold(text, ".pre") && preMethod.Test(text))
}

// Only a hash written by this model's lifecycle callback can excuse a matching ORM write.
func hashingHooks(context *model.SecurityRuleContext) map[string]bool {
	return hookCache.InProgram(context.Program, func() map[string]bool {
		hooks := map[string]bool{}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			hook := registeredHook(node, context)
			if hook != nil && hook.modelName != "" && len(hook.operations) > 0 && assignsPasswordHash(hook.body) {
				for _, operation := range hook.operations {
					hooks[modelKey(hook.modelName)+"."+operation] = true
				}
			}
			tsx.ForEachChild(node, visit)
		}
		for _, source := range context.Program.TS.GetSourceFiles() {
			if queryloopsguard.IsProjectSource(source) && mayRegisterHook(source.Text()) {
				visit(source.AsNode())
			}
		}
		return hooks
	})
}

// Object literals a write call stores, looking through the wrappers ORMs put around the columns. depth is 0 for the
// first call.
func writtenObjects(expression *ast.Node, typeChecker *checker.Checker, depth int) []*ast.Node {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil || depth > maxWrapperDepth {
		return []*ast.Node{}
	}
	if ast.IsArrayLiteralExpression(node) {
		objects := []*ast.Node{}
		for _, element := range node.Elements() {
			objects = append(objects, writtenObjects(element, typeChecker, depth+1)...)
		}
		return objects
	}
	literal := secexposure.ObjectLiteralOf(node, typeChecker)
	if literal == nil {
		return []*ast.Node{}
	}
	objects := []*ast.Node{literal}
	for _, property := range literal.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		key, _ := secexposure.PropertyKeyName(property.Name())
		if wrapperProperties[key] {
			objects = append(objects, writtenObjects(property.Initializer(), typeChecker, depth+1)...)
		}
	}
	return objects
}

type passwordValue struct {
	key   string
	value *ast.Node
}

func passwordValues(literal *ast.Node) []passwordValue {
	values := []passwordValue{}
	for _, property := range literal.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			continue
		}
		key, hasKey := secexposure.PropertyKeyName(property.Name())
		if !hasKey || !isPasswordKey(key) {
			continue
		}
		found := secexposure.LiteralsFindProperty(literal, key)
		if found != nil && found.Value != nil && key != "" {
			values = append(values, passwordValue{key: key, value: found.Value})
		}
	}
	return values
}

type delegatedUpdateKind string

const (
	delegatedNone        delegatedUpdateKind = ""
	delegatedTransformed delegatedUpdateKind = "transformed"
	delegatedForwarded   delegatedUpdateKind = "forwarded"
)

func describeWrite(label string, delegated delegatedUpdateKind) string {
	if delegated == delegatedTransformed {
		return "A password from " + label + " reaches a project update method. Confirm the payload is hashed before storage."
	}
	if delegated == delegatedForwarded {
		return "A password from " + label + " is forwarded to updateMany without visible hashing. Verify that the bulk update hashes it before storage."
	}
	return "A plaintext password from " + label + " is stored without hashing, so a database leak exposes every user's password. " + hashingAdvice
}

// A value that reaches the write from the request is a finding; a bare password parameter is only
// contextual. hookless says nothing between this write and the database can hash the value.
func checkStoredValue(value *ast.Node, context *model.SecurityRuleContext, delegated delegatedUpdateKind, hookless func() bool, hashedByHook func() bool) {
	if isHashedName(lastSegmentOrEmpty(value)) || isHashedName(nodeText(value)) {
		return
	}
	traced := context.Taint.Trace(value, traceSinkKind, nil)
	if traced != nil {
		if hashedByHook() {
			return
		}
		message := describeWrite(traced.Label, delegated)
		reason := ""
		if traced.Hops >= 2 {
			reason = secondHopReason
		}
		details := rule.NewObject().Set("taint", traced)
		if reason == "" && delegated == delegatedNone && hookless() && !hashedOnTheWay(value, context.Checker) {
			details.Set("confidence", "confirmed").Set("confidenceReason", ruleproof.UnhashedPasswordWrite)
		}
		context.Report(value, plaintextPasswordRuleId, message, reason, details)
		return
	}
	if !context.Taint.IsUntracedParameter(value) || !isPasswordKey(lastSegmentOrEmpty(value)) || hashedByHook() {
		return
	}
	context.Report(value, plaintextPasswordRuleId, describeWrite("a function parameter", delegated), untracedReason, nil)
}

// hashesByParameter is the `hashesByParameter` WeakMap, kept with the program. The TypeScript also records the checker
// the answers came from; a program has one, so the check cannot differ.
var hashesByParameter = rule.NewKey[map[*ast.Node]map[string]bool]("authcryptoplaintext.hashesByParameter")

// `userService.create({ password })` where the project's own `create` hashes before its write; the
// write inside it is judged on its own.
func callsHashingProjectFunction(call *ast.Node, index int, key string, context *model.SecurityRuleContext) bool {
	var declaration *ast.Node
	if signature := context.Checker.GetResolvedSignature(call); signature != nil {
		declaration = signature.Declaration()
	}
	if declaration == nil || !ast.IsFunctionLike(declaration) || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return false
	}
	body := securitybindings.BodyOf(declaration)
	parameters := tsx.Parameters(declaration)
	if body == nil || index >= len(parameters) {
		return false
	}
	parameter := parameters[index].Name()
	if parameter == nil || !ast.IsIdentifier(parameter) {
		return false
	}
	byParameter := hashesByParameter.InProgram(context.Program, func() map[*ast.Node]map[string]bool {
		return map[*ast.Node]map[string]bool{}
	})
	fields, cached := byParameter[parameter]
	if !cached {
		fields = map[string]bool{}
		byParameter[parameter] = fields
	}
	if known, found := fields[key]; found {
		return known
	}
	hashed := onlyUsedForHashing(parameter, body, key, context.Checker)
	fields[key] = hashed
	return hashed
}

var hashingMethod = jsre.MustCompile(`^(?:hash\w*|scrypt|pbkdf2)$`, "i")

func onlyUsedForHashing(parameter *ast.Node, body *ast.Node, key string, typeChecker *checker.Checker) bool {
	hashed := false
	for _, reference := range coresyntaxast.ReferencesOf(parameter, body, typeChecker) {
		access := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(access) || !slotIs(access.Expression(), reference) {
			return false
		}
		if access.Name().Text() != key {
			continue
		}
		use := tsx.Parent(access)
		if !ast.IsCallExpression(use) {
			return false
		}
		arguments := tsx.Arguments(use)
		method, _ := secexposure.MethodName(use)
		if len(arguments) == 0 || !slotIs(arguments[0], access) || !hashingMethod.Test(method) {
			return false
		}
		hashed = true
	}
	return hashed
}

func checkOrmWrite(call *ast.Node, context *model.SecurityRuleContext, hashedByHook func() bool) {
	method, hasMethod := secexposure.MethodName(call)
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !hasMethod || method == "" || !ormWriteMethods[method] || !ast.IsPropertyAccessExpression(callee) {
		return
	}
	if nonDatabaseReceiver.Test(nodeText(callee.Expression())) {
		return
	}
	for index, argument := range tsx.Arguments(call) {
		checkWriteArgument(call, index, argument, context, hashedByHook)
	}
}

func hasHashingSetter(attributes *ast.Node, key string) bool {
	if attributes == nil || !ast.IsObjectLiteralExpression(attributes) {
		return false
	}
	column, _ := secexposure.EffectiveDataProperty(attributes, key)
	if column == nil || column.Value == nil || !ast.IsObjectLiteralExpression(column.Value) {
		return false
	}
	setter, unknown := coresyntaxast.EffectiveProperty(column.Value, "set", nil, 0)
	if setter == nil || unknown || !ast.IsMethodDeclaration(setter) {
		return false
	}
	var statements []*ast.Node
	if body := setter.Body(); body != nil {
		statements = tsx.Statements(body)
	}
	if len(statements) != 1 || !ast.IsExpressionStatement(statements[0]) {
		return false
	}
	write := statements[0].Expression()
	if !coresyntaxast.IsMemberCall(write) || tsx.Unreparse(memberCallee(write).Expression()).Kind != ast.KindThisKeyword {
		return false
	}
	if memberCallee(write).Name().Text() != "setDataValue" {
		return false
	}
	arguments := tsx.Arguments(write)
	if len(arguments) < 2 {
		return false
	}
	field, value := arguments[0], arguments[1]
	if !ast.IsStringLiteralLike(field) || field.Text() != key {
		return false
	}
	return ast.IsCallExpression(value) && hashFunction.Test(lastSegmentOrEmpty(value.Expression()))
}

// Follow the instance back to its class, even when the model was imported under an alias.
func updatesThroughSetter(call *ast.Node, key string, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if !coresyntaxast.IsMemberCall(call) || memberCallee(call).Name().Text() != "update" || len(arguments) != 1 {
		return false
	}
	receiver := tsx.Unreparse(memberCallee(call).Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	lookup := secexposure.UnwrapAwaited(sharedmisc.ConstInitializer(receiver, typeChecker))
	if lookup == nil || !coresyntaxast.IsMemberCall(lookup) || memberCallee(lookup).Name().Text() != "findByPk" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(memberCallee(lookup).Expression()))
	if symbol == nil {
		return false
	}
	if coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsClassDeclaration(declaration) || declaration.Name() == nil {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(declaration).AsNode(), typeChecker) {
		parent := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(parent) || parent.Name().Text() != "init" {
			continue
		}
		initCall := tsx.Parent(parent)
		if !ast.IsCallExpression(initCall) || !slotIs(initCall.Expression(), parent) {
			continue
		}
		initArguments := tsx.Arguments(initCall)
		var attributes *ast.Node
		if len(initArguments) > 0 {
			attributes = initArguments[0]
		}
		if hasHashingSetter(attributes, key) {
			return true
		}
	}
	return false
}

// transformsForwarded reports whether the payload of this `update` call is a call that was given a forwarded value.
func transformsForwarded(update *ast.Node, forwarded map[*ast.Node]bool, typeChecker *checker.Checker) bool {
	var payload *ast.Node
	if arguments := tsx.Arguments(update); len(arguments) > 0 {
		payload = secexposure.UnwrapAwaited(arguments[0])
	}
	source := payload
	if payload != nil && ast.IsIdentifier(payload) {
		source = secexposure.UnwrapAwaited(sharedmisc.ConstInitializer(payload, typeChecker))
	}
	if source == nil || !ast.IsCallExpression(source) {
		return false
	}
	for _, argument := range tsx.Arguments(source) {
		if forwarded[ast.SkipOuterExpressions(argument, ast.OEKAll)] {
			return true
		}
	}
	return false
}

func writesTransformedPayload(body *ast.Node, parameter *ast.Node, typeChecker *checker.Checker) bool {
	forwarded := map[*ast.Node]bool{}
	for _, reference := range coresyntaxast.ReferencesOf(parameter, body, typeChecker) {
		forwarded[reference] = true
	}
	transformed := false
	direct := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if method, _ := methodNameOf(node); method == "update" {
			if transformsForwarded(node, forwarded, typeChecker) {
				transformed = true
			} else {
				direct = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return transformed && !direct
}

// parameterNameAt is `declaration.parameters[index]?.name` when it is an identifier; nil otherwise.
func parameterNameAt(declaration *ast.Node, index int) *ast.Node {
	parameters := tsx.Parameters(declaration)
	if index >= len(parameters) {
		return nil
	}
	name := parameters[index].Name()
	if name == nil || !ast.IsIdentifier(name) {
		return nil
	}
	return name
}

// projectMethodOf is the method declaration with a body in project source that a call resolves to; nil otherwise.
func projectMethodOf(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	var method *ast.Node
	if signature := context.Checker.GetResolvedSignature(call); signature != nil {
		method = signature.Declaration()
	}
	if method == nil || !ast.IsMethodDeclaration(method) || method.Body() == nil || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(method)) {
		return nil
	}
	return method
}

// A thin project wrapper can forward the full patch to a bulk method that prepares
// the stored payload. The wrapper itself is not proof of what reaches the database.
func delegatedUpdate(call *ast.Node, index int, context *model.SecurityRuleContext) delegatedUpdateKind {
	if name, _ := secexposure.MethodName(call); name != "updateOne" {
		return delegatedNone
	}
	method := projectMethodOf(call, context)
	if method == nil {
		return delegatedNone
	}
	parameter := parameterNameAt(method, index)
	if parameter == nil {
		return delegatedNone
	}
	uses := coresyntaxast.ReferencesOf(parameter, method.Body(), context.Checker)
	if len(uses) != 1 {
		return delegatedNone
	}
	delegate := tsx.Parent(uses[0])
	if !coresyntaxast.IsMemberCall(delegate) || tsx.Unreparse(memberCallee(delegate).Expression()).Kind != ast.KindThisKeyword {
		return delegatedNone
	}
	delegateArguments := tsx.Arguments(delegate)
	if memberCallee(delegate).Name().Text() != "updateMany" || index >= len(delegateArguments) || !slotIs(delegateArguments[index], uses[0]) {
		return delegatedNone
	}
	bulk := projectMethodOf(delegate, context)
	if bulk == nil {
		return delegatedNone
	}
	fields := parameterNameAt(bulk, index)
	if fields == nil {
		return delegatedNone
	}
	if writesTransformedPayload(bulk.Body(), fields, context.Checker) {
		return delegatedTransformed
	}
	return delegatedForwarded
}

func checkWriteArgument(call *ast.Node, index int, argument *ast.Node, context *model.SecurityRuleContext, hashedByHook func() bool) {
	for _, literal := range writtenObjects(argument, context.Checker, 0) {
		for _, password := range passwordValues(literal) {
			isArgument := literal == sharedmisc.UnwrapExpression(argument)
			if isArgument && callsHashingProjectFunction(call, index, password.key, context) {
				continue
			}
			if isArgument && updatesThroughSetter(call, password.key, context.Checker) {
				continue
			}
			delegated := delegatedNone
			if isArgument {
				delegated = delegatedUpdate(call, index, context)
			}
			checkStoredValue(password.value, context, delegated, func() bool {
				return !describesConnection(literal) && writesWithoutHooks(call, index, context)
			}, hashedByHook)
		}
	}
}

// `user.password = req.body.password; await user.save()`: assignments to the saved document in the
// same function.
func checkAssignThenSave(call *ast.Node, context *model.SecurityRuleContext, hashedByHook func() bool) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if method, _ := secexposure.MethodName(call); method != "save" || !ast.IsPropertyAccessExpression(callee) {
		return
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		return
	}
	scope := coresyntaxast.EnclosingFunction(call)
	if scope == nil {
		scope = context.File.AsNode()
	}
	for _, reference := range coresyntaxast.ReferencesOf(receiver, scope, context.Checker) {
		access := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(access) || !slotIs(access.Expression(), reference) {
			continue
		}
		if !isPasswordKey(access.Name().Text()) {
			continue
		}
		assignment := tsx.Parent(access)
		if !ast.IsBinaryExpression(assignment) || !slotIs(assignment.AsBinaryExpression().Left, access) {
			continue
		}
		if assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			continue
		}
		// `save()` belongs to a model, whose hooks can hash the value.
		checkStoredValue(sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Right), context, delegatedNone, func() bool { return false }, hashedByHook)
	}
}

// sqlText returns the text of a string or template, with "?" for each substitution; ok is false for undefined.
func sqlText(expression *ast.Node) (text string, ok bool) {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil {
		return "", false
	}
	if ast.IsStringLiteralLike(node) {
		return node.Text(), true
	}
	if ast.IsTemplateExpression(node) {
		template := node.AsTemplateExpression()
		text = template.Head.Text()
		for _, span := range template.TemplateSpans.Nodes {
			text += "?" + span.AsTemplateSpan().Literal.Text()
		}
		return text, true
	}
	return "", false
}

// Raw `INSERT`/`UPDATE` on a password column: a bound parameter or interpolation named like the
// password.
func checkRawSql(call *ast.Node, context *model.SecurityRuleContext, hashedByHook func() bool) {
	method, hasMethod := secexposure.MethodName(call)
	arguments := tsx.Arguments(call)
	var firstArgument, secondArgument *ast.Node
	if len(arguments) > 0 {
		firstArgument = arguments[0]
	}
	if len(arguments) > 1 {
		secondArgument = arguments[1]
	}
	statement, _ := sqlText(firstArgument)
	if !hasMethod || method == "" || !sqlRunMethods[method] || !sqlWritesPassword.Test(statement) {
		return
	}
	first := sharedmisc.UnwrapExpression(firstArgument)
	values := []*ast.Node{}
	if ast.IsTemplateExpression(first) {
		for _, span := range first.AsTemplateExpression().TemplateSpans.Nodes {
			values = append(values, span.AsTemplateSpan().Expression)
		}
	}
	bound := sharedmisc.UnwrapExpression(secondArgument)
	if bound != nil && ast.IsArrayLiteralExpression(bound) {
		values = append(values, bound.Elements()...)
	}
	for _, value := range values {
		if isPasswordKey(lastSegmentOrEmpty(value)) {
			checkStoredValue(sharedmisc.UnwrapExpression(value), context, delegatedNone, func() bool { return storesAsGiven(statement) }, hashedByHook)
		}
	}
}

func CheckPlaintextPassword(node *ast.Node, context *model.SecurityRuleContext) {
	// The written column is named in this file; without it the search for hashing model hooks is not worth starting.
	if !ast.IsCallExpression(node) || !secexposure.FileMentions(context.File, passwordSpellings) {
		return
	}
	// The search reads every file of the program, so it waits for a write that would be reported.
	hashedByHook := func() bool {
		callee := sharedmisc.UnwrapExpression(node.Expression())
		if !ast.IsPropertyAccessExpression(callee) || !ormWriteMethods[callee.Name().Text()] {
			return false
		}
		modelName := lastSegmentOrEmpty(callee.Expression())
		return modelName != "" && hashingHooks(context)[modelKey(modelName)+"."+callee.Name().Text()]
	}
	checkOrmWrite(node, context, hashedByHook)
	checkAssignThenSave(node, context, hashedByHook)
	checkRawSql(node, context, hashedByHook)
}

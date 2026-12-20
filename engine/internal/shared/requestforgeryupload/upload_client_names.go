// Port of lib/security/request-forgery/upload-client-names.ts.
//
// upload-client-filename beyond multer: busboy, formidable, @fastify/multipart, h3, express-fileupload,
// Web `File` and AdonisJS uploads written to disk under the name the client sent.
package requestforgeryupload

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgerycollection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type nameField struct {
	field     string
	packages  []string
	typeNames []string
}

var fileUploadPackages = []string{"express-fileupload", "@types/express-fileupload"}

// Upload objects, recognised by their declaring package, and the property holding the client's
// file name. h3 2.x types its parts as an anonymous object (`__type`). The Web `File` comes from the
// DOM lib, @types/node or undici.
// Go-only: typescript-go names the anonymous type literal symbol ast.InternalSymbolNameType, not `__type`.
var typedNameFields = []nameField{
	{field: "filename", packages: []string{"busboy", "@types/busboy"}, typeNames: []string{"FileInfo"}},
	{field: "filename", packages: []string{"@fastify/multipart"}, typeNames: []string{"MultipartFile", "SavedMultipartFile"}},
	{field: "filename", packages: []string{"h3"}, typeNames: []string{"MultiPartData", ast.InternalSymbolNameType}},
	{field: "name", packages: fileUploadPackages, typeNames: []string{"UploadedFile"}},
	{field: "originalFilename", packages: []string{"formidable", "@types/formidable"}, typeNames: []string{"File", "Part"}},
	{field: "clientName", packages: []string{"@adonisjs/bodyparser"}, typeNames: []string{"MultipartFile"}},
	{field: "name", packages: []string{"typescript", "@types/node", "undici-types"}, typeNames: []string{"File"}},
}

// fileFields is `new Set(typedNameFields.map((entry) => entry.field))`; membership only.
var fileFields = map[string]bool{"filename": true, "name": true, "originalFilename": true, "clientName": true}
var fsModules = map[string]bool{"fs": true, "fs/promises": true, "fs-extra": true, "graceful-fs": true}

// The argument holding the destination path of each fs write; the Sync forms share the name.
var destinationIndex = map[string]int{
	"createWriteStream": 0,
	"writeFile":         0,
	"outputFile":        0,
	"rename":            1,
	"copyFile":          1,
	"copy":              1,
	"move":              1,
}
var pathJoiners = map[string]bool{"join": true, "resolve": true}
var listenerMethods = map[string]bool{"on": true, "once": true, "addListener": true}
var formidableFactories = map[string]bool{"default": true, "formidable": true, "IncomingForm": true, "Formidable": true}
var adonisMoves = map[string]bool{"move": true, "moveToDisk": true}

// separator is `/[/\\]$/` and anySeparator is `/[/\\]/`, spelled out: the `$` of the regular expression engine also
// accepts a final line feed, which JavaScript's does not.
func endsInSeparator(text string) bool {
	return strings.HasSuffix(text, "/") || strings.HasSuffix(text, `\`)
}

func hasAnySeparator(text string) bool {
	return strings.ContainsAny(text, `/\`)
}

// isFallbackOperator is `fallbackOperators.has(kind)`: `??` and `||`.
func isFallbackOperator(kind ast.Kind) bool {
	return kind == ast.KindQuestionQuestionToken || kind == ast.KindBarBarToken
}

// uploadClientNamesMaxDepth is maxDepth of upload-client-names.ts.
const uploadClientNamesMaxDepth = 4

// packageTypeChecks is context.isPackageType of the security rule context, created once per file.
var packageTypeChecks = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("requestforgeryupload.isPackageType")

// TODO(H-model): SecurityRuleContext has no IsPackageType member, so the checker is created here, once per file.
func isPackageType(context *model.SecurityRuleContext, node *ast.Node, packages []string, typeNames []string) bool {
	check := packageTypeChecks.InFile(context.Context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(node, packages, typeNames)
}

// libraryModule is `library?.module` with "" for undefined.
func libraryModule(library *model.LibraryCall) string {
	if library == nil || library.Module == nil {
		return ""
	}
	return *library.Module
}

// libraryMember is `library.method ?? library.exported ?? ”`.
func libraryMember(library *model.LibraryCall) string {
	if library.Method != nil {
		return *library.Method
	}
	if library.Exported != nil {
		return *library.Exported
	}
	return ""
}

// argumentAt is `call.arguments?.[index]`.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

func parameterIndex(parameter *ast.Node) int {
	return slices.Index(tsx.Parameters(tsx.Parent(parameter)), parameter)
}

// The call a callback is passed to as argument `index`, seen through parentheses.
func callTaking(callback *ast.Node, index int) *ast.Node {
	argument := callback
	for tsx.Parent(argument) != nil && ast.IsParenthesizedExpression(tsx.Parent(argument)) {
		argument = tsx.Parent(argument)
	}
	call := tsx.Parent(argument)
	if call != nil && ast.IsCallExpression(call) && argumentAt(call, index) == argument {
		return call
	}
	return nil
}

// The busboy release a `file` listener parameter belongs to: busboy 1.x passes an info object
// third, and the 0.x `new Busboy()` passes the file name itself. The listener may be written inline
// or declared apart and passed by name. "" is the TS undefined.
func busboyListenerVersion(parameter *ast.Node, context *model.SecurityRuleContext) string {
	if parameterIndex(parameter) != 2 {
		return ""
	}
	for _, use := range requestforgerycollection.CallbackUses(tsx.Parent(parameter), context.Checker) {
		if version := listenerVersion(callTaking(use, 1), context); version != "" {
			return version
		}
	}
	return ""
}

func listenerVersion(listen *ast.Node, context *model.SecurityRuleContext) string {
	if listen == nil {
		return ""
	}
	callee := securitybindings.StripExpression(tsx.Unreparse(listen.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || !listenerMethods[callee.Name().Text()] {
		return ""
	}
	event := securitybindings.StripExpression(argumentAt(listen, 0))
	if event == nil || !ast.IsStringLiteralLike(event) || event.Text() != "file" {
		return ""
	}
	receiver := securitybindings.StripExpression(tsx.Unreparse(callee.Expression()))
	if ast.IsIdentifier(receiver) {
		if declaration := secmisc.ConstantDeclaration(receiver, context.Checker); declaration != nil {
			receiver = securitybindings.StripExpression(tsx.Unreparse(declaration.Initializer()))
		} else {
			receiver = nil
		}
	}
	if receiver == nil || (!ast.IsCallExpression(receiver) && !ast.IsNewExpression(receiver)) {
		return ""
	}
	if libraryModule(context.LibraryCall(receiver)) != "busboy" {
		return ""
	}
	if ast.IsNewExpression(receiver) {
		return "name"
	}
	return "info"
}

// The `part` parameter of formidable's `filename(name, ext, part, form)` option, written inline or
// declared apart and passed by name.
func isFormidablePart(parameter *ast.Node, context *model.SecurityRuleContext) bool {
	if parameterIndex(parameter) != 2 {
		return false
	}
	return slices.ContainsFunc(requestforgerycollection.CallbackUses(tsx.Parent(parameter), context.Checker), func(use *ast.Node) bool {
		factory := formidableRenameFactory(use)
		return factory != nil && isFormidableFactory(factory, context)
	})
}

func formidableRenameFactory(use *ast.Node) *ast.Node {
	value := use
	for tsx.Parent(value) != nil && ast.IsParenthesizedExpression(tsx.Parent(value)) {
		value = tsx.Parent(value)
	}
	property := tsx.Parent(value)
	if ast.IsMethodDeclaration(use) {
		property = use
	}
	if property == nil ||
		(!ast.IsMethodDeclaration(property) &&
			!ast.IsPropertyAssignment(property) &&
			!ast.IsShorthandPropertyAssignment(property)) {
		return nil
	}
	if text, ok := secmisc.NameText(property.Name()); !ok || text != "filename" {
		return nil
	}
	options := tsx.Parent(property)
	var factory *ast.Node
	if options != nil && ast.IsObjectLiteralExpression(options) {
		factory = tsx.Parent(options)
	}
	if factory == nil || (!ast.IsCallExpression(factory) && !ast.IsNewExpression(factory)) {
		return nil
	}
	if argumentAt(factory, 0) == options {
		return factory
	}
	return nil
}

func isFormidableFactory(factory *ast.Node, context *model.SecurityRuleContext) bool {
	library := context.LibraryCall(factory)
	if libraryModule(library) != "formidable" {
		return false
	}
	return formidableFactories[libraryMember(library)] || (library.Exported != nil && *library.Exported == "*")
}

func declarationOf(identifier *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if symbol := context.Checker.GetSymbolAtLocation(identifier); symbol != nil {
		return symbol.ValueDeclaration
	}
	return nil
}

func isTypedNameContainer(container *ast.Node, field string, context *model.SecurityRuleContext) bool {
	return slices.ContainsFunc(typedNameFields, func(entry nameField) bool {
		return entry.field == field && isPackageType(context, container, entry.packages, entry.typeNames)
	})
}

// True when `container.field` holds the client's file name: an upload object typed by its package,
// busboy's listener info, or the `part` given to formidable's rename option.
func isNameContainer(container *ast.Node, field string, context *model.SecurityRuleContext) bool {
	if !fileFields[field] {
		return false
	}
	inner := securitybindings.StripExpression(container)
	var declaration *ast.Node
	if ast.IsIdentifier(inner) {
		declaration = declarationOf(inner, context)
	}
	if declaration != nil && ast.IsParameterDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) {
		if field == "filename" && busboyListenerVersion(declaration, context) == "info" {
			return true
		}
		if field == "originalFilename" && isFormidablePart(declaration, context) {
			return true
		}
	}
	return isTypedNameContainer(container, field, context)
}

// `{ filename }` taken from a name container, in a parameter or a const declaration.
func isNameBinding(element *ast.Node, context *model.SecurityRuleContext) bool {
	if element.AsBindingElement().DotDotDotToken != nil {
		return false
	}
	keyName := element.PropertyName()
	if keyName == nil {
		keyName = element.Name()
	}
	key, hasKey := secmisc.NameText(keyName)
	owner := element.Parent.Parent
	if !hasKey || key == "" || !ast.IsObjectBindingPattern(element.Parent) {
		return false
	}
	if ast.IsParameterDeclaration(owner) {
		if (key == "filename" && busboyListenerVersion(owner, context) == "info") ||
			(key == "originalFilename" && isFormidablePart(owner, context)) {
			return true
		}
		declared := tsx.DeclaredType(owner)
		if declared == nil {
			declared = owner.Name()
		}
		return isTypedNameContainer(declared, key, context)
	}
	if !ast.IsVariableDeclaration(owner) || owner.Initializer() == nil || !coresyntaxast.HasBitFlag(owner.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	return isNameContainer(tsx.Unreparse(owner.Initializer()), key, context)
}

// True when `expression` is the client's file name, possibly re-cased or with characters replaced.
func isClientName(expression *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	node := securitybindings.StripExpression(expression)
	if node == nil || depth > uploadClientNamesMaxDepth {
		return false
	}
	next := func(child *ast.Node) bool { return isClientName(child, context, depth+1) }
	if ast.IsPropertyAccessExpression(node) {
		return isNameContainer(tsx.Unreparse(node.Expression()), node.Name().Text(), context)
	}
	if ast.IsIdentifier(node) {
		declaration := declarationOf(node, context)
		if declaration == nil {
			return false
		}
		if ast.IsBindingElement(declaration) {
			return isNameBinding(declaration, context)
		}
		if ast.IsParameterDeclaration(declaration) {
			return busboyListenerVersion(declaration, context) == "name"
		}
		return next(requestforgerycollection.AliasInitializer(node, context.Checker))
	}
	if ast.IsCallExpression(node) {
		if name := requestforgerycollection.BasenameArgument(node, context); name != nil {
			return next(name)
		}
		callee := tsx.Unreparse(node.Expression())
		return ast.IsPropertyAccessExpression(callee) && authcryptoplaintext.PreservingMethods()[callee.Name().Text()] && next(tsx.Unreparse(callee.Expression()))
	}
	// `part.originalFilename ?? 'upload'`: the fallback only applies when the client sent no name.
	if ast.IsBinaryExpression(node) && isFallbackOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return next(node.AsBinaryExpression().Left)
	}
	named := requestforgerycollection.NameBeforeSuffix(node)
	return named != nil && next(named)
}

func endsWithSeparator(node *ast.Node) bool {
	value := securitybindings.StripExpression(node)
	if ast.IsStringLiteralLike(value) {
		return endsInSeparator(value.Text())
	}
	if ast.IsTemplateExpression(value) {
		spans := value.AsTemplateExpression().TemplateSpans.Nodes
		if len(spans) == 0 {
			return endsInSeparator("")
		}
		return endsInSeparator(spans[len(spans)-1].AsTemplateSpan().Literal.Text())
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		return endsWithSeparator(value.AsBinaryExpression().Right)
	}
	return false
}

// The last segment of a destination path: the whole value, the last `path.join` argument, or what
// follows the final separator of a template or concatenation.
func storedName(path *ast.Node, context *model.SecurityRuleContext, depth int) *ast.Node {
	node := securitybindings.StripExpression(path)
	if node == nil || depth > uploadClientNamesMaxDepth {
		return nil
	}
	if ast.IsIdentifier(node) {
		initializer := requestforgerycollection.AliasInitializer(node, context.Checker)
		if initializer == nil {
			return node
		}
		if stored := storedName(initializer, context, depth+1); stored != nil {
			return stored
		}
		return node
	}
	if ast.IsCallExpression(node) {
		library := context.LibraryCall(node)
		if libraryModule(library) != "path" || !pathJoiners[libraryMember(library)] {
			return node
		}
		arguments := node.Arguments()
		if len(arguments) == 0 {
			return nil
		}
		last := arguments[len(arguments)-1]
		if ast.IsSpreadElement(last) {
			return nil
		}
		return storedName(last, context, depth+1)
	}
	if ast.IsTemplateExpression(node) {
		return templateStoredName(node)
	}
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := node.AsBinaryExpression()
		if endsWithSeparator(binary.Left) {
			return binary.Right
		}
		if isConstantSuffix(binary.Right) {
			return storedName(binary.Left, context, depth+1)
		}
		return nil
	}
	return node
}

// The value after the final separator of a template. A constant suffix such as `.txt` after it keeps
// that value as the stored name.
func templateStoredName(node *ast.Node) *ast.Node {
	spans := node.AsTemplateExpression().TemplateSpans.Nodes
	if len(spans) == 0 {
		return nil
	}
	last := spans[len(spans)-1].AsTemplateSpan()
	if hasAnySeparator(last.Literal.Text()) {
		return nil
	}
	before := node.AsTemplateExpression().Head.Text()
	if len(spans) > 1 {
		before = spans[len(spans)-2].AsTemplateSpan().Literal.Text()
	}
	if len(spans) == 1 && before == "" {
		return last.Expression
	}
	if endsInSeparator(before) {
		return last.Expression
	}
	return nil
}

func isConstantSuffix(node *ast.Node) bool {
	suffix := securitybindings.StripExpression(node)
	return ast.IsStringLiteralLike(suffix) && !hasAnySeparator(suffix.Text())
}

// Local names of fs functions imported under another name: `import { writeFileSync as save }` or
// `const { writeFileSync: save } = require('fs')`.
var fsAliasCache = rule.NewKey[map[string]string]("requestforgeryupload.fsAliases")

func fsAliases(context *model.SecurityRuleContext) map[string]string {
	return fsAliasCache.InFile(context.Context, func() map[string]string {
		aliases := map[string]string{}
		for _, statement := range tsx.Statements(context.File.AsNode()) {
			if ast.IsImportDeclaration(statement) {
				addImportAliases(statement, aliases)
			}
			if !ast.IsVariableStatement(statement) {
				continue
			}
			for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				addRequireAliases(declaration, aliases)
			}
		}
		return aliases
	})
}

func isFsModule(specifier *ast.Node) bool {
	return specifier != nil && ast.IsStringLiteral(specifier) && fsModules[strings.TrimPrefix(specifier.Text(), "node:")]
}

// nameTextOrEmpty is `nameText(name) ?? ”`.
func nameTextOrEmpty(name *ast.Node) string {
	text, _ := secmisc.NameText(name)
	return text
}

func addImportAliases(statement *ast.Node, aliases map[string]string) {
	var bindings *ast.Node
	if clause := statement.ImportClause(); clause != nil {
		bindings = clause.AsImportClause().NamedBindings
	}
	if !isFsModule(statement.ModuleSpecifier()) || bindings == nil || !ast.IsNamedImports(bindings) {
		return
	}
	for _, element := range bindings.AsNamedImports().Elements.Nodes {
		if element.PropertyName() != nil {
			aliases[element.Name().Text()] = nameTextOrEmpty(element.PropertyName())
		}
	}
}

func addRequireAliases(declaration *ast.Node, aliases map[string]string) {
	required := securitybindings.StripExpression(tsx.Unreparse(declaration.Initializer()))
	if !ast.IsObjectBindingPattern(declaration.Name()) || required == nil || !ast.IsCallExpression(required) {
		return
	}
	callee := securitybindings.StripExpression(tsx.Unreparse(required.Expression()))
	if !ast.IsIdentifier(callee) || callee.Text() != "require" || !isFsModule(argumentAt(required, 0)) {
		return
	}
	for _, element := range declaration.Name().Elements() {
		if element.PropertyName() != nil && ast.IsIdentifier(element.Name()) {
			aliases[element.Name().Text()] = nameTextOrEmpty(element.PropertyName())
		}
	}
}

func fsDestination(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	calledName := ""
	if ast.IsIdentifier(callee) {
		if alias, known := fsAliases(context)[callee.Text()]; known {
			calledName = alias
		} else {
			calledName = callee.Text()
		}
	} else if ast.IsPropertyAccessExpression(callee) {
		calledName = callee.Name().Text()
	}
	if _, known := destinationIndex[strings.TrimSuffix(calledName, "Sync")]; !known {
		return nil
	}
	library := context.LibraryCall(call)
	if libraryModule(library) == "" || !fsModules[libraryModule(library)] {
		return nil
	}
	index, known := destinationIndex[strings.TrimSuffix(libraryMember(library), "Sync")]
	if !known {
		return nil
	}
	return argumentAt(call, index)
}

// `fs.createWriteStream(path.join(dir, info.filename))` and the other fs writes. A write path-traversal
// reports is left to it, so one write gets one finding; one it clears by a containment check still
// overwrites earlier uploads of the same name.
func checkClientNameWrite(call *ast.Node, context *model.SecurityRuleContext) {
	destination := fsDestination(call, context)
	if destination == nil || ast.IsSpreadElement(destination) {
		return
	}
	if !isClientName(storedName(destination, context, 0), context, 0) {
		return
	}
	if injectionrequestforgery.UncontainedPathTrace(call, context) != nil {
		return
	}
	context.Report(call, authcryptoplaintext.RuleId, authcryptoplaintext.UploadFilenameMessage, "", nil)
}

// express-fileupload `file.mv(path.join(dir, file.name))`.
func checkFileUploadMove(call *ast.Node, context *model.SecurityRuleContext) {
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "mv" {
		return
	}
	destination := argumentAt(call, 0)
	if destination == nil || ast.IsSpreadElement(destination) {
		return
	}
	if !isPackageType(context, tsx.Unreparse(callee.Expression()), fileUploadPackages, []string{"UploadedFile"}) {
		return
	}
	if isClientName(storedName(destination, context, 0), context, 0) {
		context.Report(call, authcryptoplaintext.RuleId, authcryptoplaintext.UploadFilenameMessage, "", nil)
	}
}

// Adonis `file.move(dir, { name: file.clientName })` and `file.moveToDisk(key, …)`.
func checkAdonisMove(call *ast.Node, context *model.SecurityRuleContext) {
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || !adonisMoves[callee.Name().Text()] {
		return
	}
	if !isPackageType(context, tsx.Unreparse(callee.Expression()), []string{"@adonisjs/bodyparser"}, []string{"MultipartFile"}) {
		return
	}
	named := slices.ContainsFunc(call.Arguments(), func(argument *ast.Node) bool {
		return isClientName(secmisc.PropertyValue(argument, "name"), context, 0)
	})
	keyed := callee.Name().Text() == "moveToDisk" && isClientName(storedName(argumentAt(call, 0), context, 0), context, 0)
	if named || keyed {
		context.Report(call, authcryptoplaintext.RuleId, authcryptoplaintext.UploadFilenameMessage, "", nil)
	}
}

// formidable `filename: (name, ext, part) => part.originalFilename` (or `name + ext`, which formidable
// splits from the client's name) decides the stored name.
func CheckFormidableRename(call *ast.Node, context *model.SecurityRuleContext) {
	options := securitybindings.StripExpression(argumentAt(call, 0))
	if options == nil || !ast.IsObjectLiteralExpression(options) || !isFormidableFactory(call, context) {
		return
	}
	for _, property := range options.Properties() {
		if text, ok := secmisc.NameText(property.Name()); !ok || text != "filename" {
			continue
		}
		candidate := property
		if ast.IsPropertyAssignment(property) {
			candidate = property.Initializer()
		}
		callback := requestforgerycollection.NamedCallback(candidate, context.Checker)
		if callback == nil {
			continue
		}
		for _, returned := range ReturnedValues(callback) {
			if isClientName(returned, context, 0) || joinsNameAndExtension(returned, callback, context) {
				context.Report(returned, authcryptoplaintext.RuleId, authcryptoplaintext.UploadFilenameMessage, "", nil)
			}
		}
	}
}

func ReturnedValues(callback *ast.Node) []*ast.Node {
	body := callback.Body()
	if body == nil {
		return []*ast.Node{}
	}
	if !ast.IsBlock(body) {
		return []*ast.Node{body}
	}
	values := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			values = append(values, tsx.Unreparse(node.Expression()))
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return values
}

func isParameterAt(node *ast.Node, callback *ast.Node, index int, context *model.SecurityRuleContext) bool {
	value := securitybindings.StripExpression(node)
	if !ast.IsIdentifier(value) {
		return false
	}
	// `callback.parameters[index]` is undefined past the last parameter, and an unresolved name has no declaration either.
	var parameter *ast.Node
	if parameters := tsx.Parameters(callback); index < len(parameters) {
		parameter = parameters[index]
	}
	return declarationOf(value, context) == parameter
}

// `name + ext` or `${name}${ext}` from formidable's first two rename arguments.
func joinsNameAndExtension(node *ast.Node, callback *ast.Node, context *model.SecurityRuleContext) bool {
	value := securitybindings.StripExpression(node)
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := value.AsBinaryExpression()
		return isParameterAt(binary.Left, callback, 0, context) && isParameterAt(binary.Right, callback, 1, context)
	}
	if !ast.IsTemplateExpression(value) || value.AsTemplateExpression().Head.Text() != "" || len(value.AsTemplateExpression().TemplateSpans.Nodes) != 2 {
		return false
	}
	spans := value.AsTemplateExpression().TemplateSpans.Nodes
	first, second := spans[0].AsTemplateSpan(), spans[1].AsTemplateSpan()
	return first.Literal.Text() == "" &&
		second.Literal.Text() == "" &&
		isParameterAt(first.Expression, callback, 0, context) &&
		isParameterAt(second.Expression, callback, 1, context)
}

func CheckUploadWrite(call *ast.Node, context *model.SecurityRuleContext) {
	checkClientNameWrite(call, context)
	checkFileUploadMove(call, context)
	checkAdonisMove(call, context)
	CheckFormidableRename(call, context)
}

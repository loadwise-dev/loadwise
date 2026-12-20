// Port of lib/performance/async/json-input-origin.ts.
package perfmisc

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// OutsideInputKind is what kind of outside data a value is: a file next to the code, a read file, a call, the
// environment, a request or a message. The empty string is TypeScript's undefined.
type OutsideInputKind string

const (
	OutsideInputLocalFile OutsideInputKind = "local-file"
	OutsideInputFile      OutsideInputKind = "file"
	OutsideInputCall      OutsideInputKind = "call"
	OutsideInputEnv       OutsideInputKind = "env"
	OutsideInputRequest   OutsideInputKind = "request"
	OutsideInputMessage   OutsideInputKind = "message"
)

var requestMembers = map[string]bool{"body": true, "query": true, "params": true, "headers": true, "cookies": true, "signedCookies": true}
var requestDecorators = map[string]bool{"Body": true, "Query": true, "Param": true, "Headers": true}
var requestObject = jsre.MustCompile(`^req(?:uest)?$`, "")
var messageRoot = jsre.MustCompile(`msg|message|event|record|job|payload|delivery|envelope`, "i")
var messageMembers = map[string]bool{"data": true, "value": true, "content": true, "body": true}

var READ_FILE = jsre.MustCompile(`^readFile(?:Sync)?$`, "")

var browserStorage = map[string]bool{"localStorage": true, "sessionStorage": true}

// STRING_CONVERSIONS is a Set in TypeScript; it is only tested for membership. Read-only.
var STRING_CONVERSIONS = map[string]bool{"toString": true, "trim": true, "String": true}

const MAX_ALIAS_DEPTH = 3

// PATH_BUILDERS is a Set in TypeScript; it is only tested for membership. Read-only.
var PATH_BUILDERS = map[string]bool{"join": true, "resolve": true, "normalize": true}

const urlWithBaseArguments = 2

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

func isStringLiteralLike(node *ast.Node) bool {
	return node.Kind == ast.KindStringLiteral || node.Kind == ast.KindNoSubstitutionTemplateLiteral
}

// getText is node.getText().
func getText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

func HasRequestDecorator(parameter *ast.Node) bool {
	modifiers := parameter.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		call := tsx.Unreparse(modifier.Expression())
		if !ast.IsCallExpression(call) {
			continue
		}
		callee := tsx.Unreparse(call.Expression())
		if ast.IsIdentifier(callee) && requestDecorators[callee.Text()] {
			return true
		}
	}
	return false
}

// IsImportMetaMember is `import.meta.dirname` or `import.meta.url`.
func IsImportMetaMember(node *ast.Node, member string) bool {
	if !ast.IsPropertyAccessExpression(node) || node.Name().Text() != member {
		return false
	}
	target := tsx.Unreparse(node.Expression())
	return ast.IsMetaProperty(target) && target.AsMetaProperty().KeywordToken == ast.KindImportKeyword
}

// isModuleRelativeUrl: `new URL('./data.json', import.meta.url)`: a fixed file beside the module.
func isModuleRelativeUrl(node *ast.Node) bool {
	if !ast.IsNewExpression(node) {
		return false
	}
	callee := tsx.Unreparse(node.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "URL" {
		return false
	}
	urlArguments := tsx.Arguments(node)
	if len(urlArguments) != urlWithBaseArguments {
		return false
	}
	return isStringLiteralLike(tsx.Unreparse(urlArguments[0])) && IsImportMetaMember(skipOuterExpressions(tsx.Unreparse(urlArguments[1])), "url")
}

// JsonInputScopeLookups are the scope lookups the caller supplies. LocalInitializer returns nil for undefined.
type JsonInputScopeLookups struct {
	LocalInitializer  func(identifier *ast.Node) *ast.Node
	EnclosingFunction func(node *ast.Node) *ast.Node
}

// OutsideInput reports which kind of outside input `node` is, following string conversions and local aliases. The
// TypeScript defaults are depth = 0 and requireImmutableAlias = false.
type OutsideInput func(node *ast.Node, checker *checker.Checker, depth int, requireImmutableAlias bool) OutsideInputKind

var directoryListings = map[string]bool{"readdir": true, "readdirSync": true}

var environmentRead = jsre.MustCompile(`^process\.env(?:\.|\[)`, "")

// firstDeclaration is `checker.getSymbolAtLocation(node)?.declarations?.[0]`.
func firstDeclaration(typeChecker *checker.Checker, node *ast.Node) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// declaredParameter is `checker.getSymbolAtLocation(node)?.declarations?.find(ts.isParameter)`.
func declaredParameter(typeChecker *checker.Checker, node *ast.Node) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsParameterDeclaration(declaration) {
			return declaration
		}
	}
	return nil
}

func isConstDeclarationList(declaration *ast.Node) bool {
	return tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0
}

func CreateJsonInputOrigin(lookups JsonInputScopeLookups) OutsideInput {
	localInitializer := lookups.LocalInitializer
	enclosingFunction := lookups.EnclosingFunction

	declaringParameter := func(identifier *ast.Node) *ast.Node {
		for scope := enclosingFunction(identifier); scope != nil; scope = enclosingFunction(scope) {
			for _, item := range tsx.Parameters(scope) {
				if name, ok := requestsources.ParameterName(item); ok && name == identifier.Text() {
					return item
				}
			}
		}
		return nil
	}

	firstMember := func(access *ast.Node) (string, bool) {
		current := access
		for {
			next := tsx.Unreparse(current.Expression())
			if !ast.IsPropertyAccessExpression(next) && !ast.IsElementAccessExpression(next) {
				break
			}
			current = next
		}
		if ast.IsPropertyAccessExpression(current) {
			return current.Name().Text(), true
		}
		return "", false
	}

	isRequestRead := func(value *ast.Node, typeChecker *checker.Checker) bool {
		root := requestsql.ChainRoot(value)
		if !ast.IsIdentifier(root) {
			return false
		}
		parameter := declaredParameter(typeChecker, root)
		if parameter == nil {
			return false
		}
		if HasRequestDecorator(parameter) {
			return true
		}
		if !ast.IsPropertyAccessExpression(value) && !ast.IsElementAccessExpression(value) {
			return false
		}
		member, found := firstMember(value)
		return requestObject.Test(root.Text()) && found && requestMembers[member]
	}

	isMessagePayload := func(value *ast.Node) bool {
		if !ast.IsPropertyAccessExpression(value) || !messageMembers[value.Name().Text()] {
			return false
		}
		root := requestsql.ChainRoot(value)
		return ast.IsIdentifier(root) && messageRoot.Test(root.Text())
	}

	isOutsideCall := func(call *ast.Node) bool {
		callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
		name, _ := coresyntaxast.CalleeName(call, nil)
		if READ_FILE.Test(name) {
			return true
		}
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		receiver := skipOuterExpressions(tsx.Unreparse(callee.Expression()))
		if name == "getItem" {
			return ast.IsIdentifier(receiver) && browserStorage[receiver.Text()]
		}
		// `await response.text()` on a fetch Response.
		return name == "text" && len(tsx.Arguments(call)) == 0 && ast.IsAwaitExpression(tsx.Parent(call))
	}

	var isProjectLocalPath func(node *ast.Node, depth int) bool

	// isBundledPath: a file the tool ships next to its own code, such as `path.join(path.resolve(import.meta.dirname,
	// '..'), 'package.json')`, is not outside input: it is as trustworthy as the code that reads it. Every
	// other path part must be a literal, so
	// `path.join(import.meta.dirname, 'uploads', name)` still counts as outside input.
	var isBundledPath func(node *ast.Node, depth int) bool
	isBundledPath = func(node *ast.Node, depth int) bool {
		value := skipOuterExpressions(node)
		if IsImportMetaMember(value, "dirname") || isModuleRelativeUrl(value) {
			return true
		}
		if ast.IsIdentifier(value) {
			if value.Text() == "__dirname" {
				return true
			}
			var initializer *ast.Node
			if depth < MAX_ALIAS_DEPTH {
				initializer = localInitializer(value)
			}
			return initializer != nil && isBundledPath(initializer, depth+1)
		}
		if !ast.IsCallExpression(value) {
			return false
		}
		parts := tsx.Arguments(value)
		anyBundled := false
		for _, part := range parts {
			if isBundledPath(part, depth) {
				anyBundled = true
				break
			}
		}
		if !anyBundled {
			return false
		}
		for _, part := range parts {
			if !isStringLiteralLike(part) && !isBundledPath(part, depth) {
				return false
			}
		}
		return true
	}

	// isLocalDirectoryListing: `await readdir("fixed/folder")` or `readdirSync(...)`, with the folder itself
	// project-local.
	var isLocalDirectoryListing func(node *ast.Node, depth int) bool
	isLocalDirectoryListing = func(node *ast.Node, depth int) bool {
		value := skipOuterExpressions(node)
		for ast.IsAwaitExpression(value) {
			value = skipOuterExpressions(tsx.Unreparse(value.Expression()))
		}
		if ast.IsIdentifier(value) && depth < MAX_ALIAS_DEPTH {
			initializer := localInitializer(value)
			return initializer != nil && isLocalDirectoryListing(initializer, depth+1)
		}
		if !ast.IsCallExpression(value) {
			return false
		}
		name, _ := coresyntaxast.CalleeName(value, nil)
		callArguments := tsx.Arguments(value)
		return directoryListings[name] && len(callArguments) > 0 && isProjectLocalPath(callArguments[0], depth)
	}

	// isListedFileName: a file name taken from the listing of a fixed folder: `files.map((name) => ...)` over
	// `readdir("fixed/")`.
	isListedFileName := func(identifier *ast.Node, depth int) bool {
		parameter := declaringParameter(identifier)
		if parameter == nil {
			return false
		}
		callback := tsx.Parent(parameter)
		if callback == nil {
			return false
		}
		call := tsx.Parent(callback)
		if call == nil || !ast.IsCallExpression(call) {
			return false
		}
		callArguments := tsx.Arguments(call)
		if len(callArguments) == 0 || callArguments[0] != callback {
			return false
		}
		callbackParameters := tsx.Parameters(callback)
		if len(callbackParameters) == 0 || callbackParameters[0] != parameter {
			return false
		}
		callee := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		return isLocalDirectoryListing(tsx.Unreparse(callee.Expression()), depth+1)
	}

	// isProjectLocalPath: a path built only from literals, `import.meta.dirname`, `process.cwd()` and the file names of
	// a fixed folder: it is read from the project's own disk, and no request can steer it.
	isProjectLocalPath = func(node *ast.Node, depth int) bool {
		value := skipOuterExpressions(node)
		if isStringLiteralLike(value) {
			return true
		}
		if text := getText(value); text == "__dirname" || text == "import.meta.dirname" || text == "process.cwd()" {
			return true
		}
		if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
			binary := value.AsBinaryExpression()
			return isProjectLocalPath(binary.Left, depth) && isProjectLocalPath(binary.Right, depth)
		}
		if ast.IsTemplateExpression(value) {
			for _, span := range value.AsTemplateExpression().TemplateSpans.Nodes {
				if !isProjectLocalPath(span.Expression(), depth) {
					return false
				}
			}
			return true
		}
		if ast.IsCallExpression(value) {
			name, _ := coresyntaxast.CalleeName(value, nil)
			if !PATH_BUILDERS[name] {
				return false
			}
			for _, part := range tsx.Arguments(value) {
				if !isProjectLocalPath(part, depth) {
					return false
				}
			}
			return true
		}
		if !ast.IsIdentifier(value) || depth >= MAX_ALIAS_DEPTH {
			return false
		}
		if initializer := localInitializer(value); initializer != nil {
			return isProjectLocalPath(initializer, depth+1)
		}
		return isListedFileName(value, depth)
	}

	isEnvRead := func(value *ast.Node) bool {
		return environmentRead.Test(getText(value))
	}

	hasBuiltInLength := func(typeAtLocation *checker.Type, typeChecker *checker.Checker) bool {
		return typeAtLocation.Flags()&checker.TypeFlagsStringLike != 0 || typeChecker.IsArrayType(typeAtLocation) || checker.IsTupleType(typeAtLocation)
	}

	// bindingProperty is `element.propertyName ?? (ts.isIdentifier(element.name) ? element.name : undefined)`.
	bindingProperty := func(element *ast.Node) *ast.Node {
		if propertyName := element.AsBindingElement().PropertyName; propertyName != nil {
			return propertyName
		}
		if name := element.Name(); ast.IsIdentifier(name) {
			return name
		}
		return nil
	}

	lengthBinding := func(element *ast.Node, typeChecker *checker.Checker) bool {
		property := bindingProperty(element)
		if name, ok := coresyntaxast.StaticPropertyName(property, nil); ok && name == "length" {
			return true
		}
		if property == nil || !ast.IsComputedPropertyName(property) {
			return false
		}
		key := sharedmisc.UnwrapExpression(property.Expression())
		if !ast.IsIdentifier(key) {
			return false
		}
		declaration := firstDeclaration(typeChecker, key)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			return false
		}
		if !isConstDeclarationList(declaration) {
			return false
		}
		initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
		return isStringLiteralLike(initializer) && initializer.Text() == "length"
	}

	isNumericLengthField := func(element *ast.Node, typeChecker *checker.Checker) bool {
		if !lengthBinding(element, typeChecker) {
			return false
		}
		sourceType := typeChecker.GetTypeAtLocation(tsx.Parent(element))
		length := typeChecker.GetTypeAtLocation(element.Name())
		// Fixed-length tuples expose a numeric literal for length on both engines.
		if sourceType.IsUnion() {
			every := true
			for _, member := range sourceType.Types() {
				if !hasBuiltInLength(member, typeChecker) {
					every = false
					break
				}
			}
			if every {
				return true
			}
		} else if hasBuiltInLength(sourceType, typeChecker) {
			return true
		}
		if !length.IsNumberLiteral() {
			return false
		}
		value, ok := length.AsLiteralType().Value().(jsnum.Number)
		return ok && !value.IsNaN() && !value.IsInf() && float64(value) == math.Trunc(float64(value)) && math.Abs(float64(value)) <= maxSafeInteger
	}

	var outsideInput OutsideInput

	// destructuredRequestField: `const { raw } = req.body` and `const { body } = req`: a field taken from request input
	// is request input. Other kinds stay out, because a field of a file's text or of an environment string is not
	// the outside text itself.
	destructuredRequestField := func(element *ast.Node, typeChecker *checker.Checker, depth int) OutsideInputKind {
		root := element
		for {
			parent := tsx.Parent(root)
			if root.AsBindingElement().DotDotDotToken != nil || !ast.IsObjectBindingPattern(parent) {
				return ""
			}
			owner := tsx.Parent(parent)
			if !ast.IsBindingElement(owner) {
				break
			}
			root = owner
		}
		variable := tsx.Parent(tsx.Parent(root))
		if !ast.IsVariableDeclaration(variable) || variable.Initializer() == nil {
			return ""
		}
		if !isConstDeclarationList(variable) {
			return ""
		}
		source := sharedmisc.UnwrapExpression(variable.Initializer())
		field, hasField := coresyntaxast.StaticPropertyName(bindingProperty(root), nil)
		if isNumericLengthField(element, typeChecker) {
			return ""
		}
		if ast.IsIdentifier(source) {
			parameter := declaredParameter(typeChecker, source)
			if parameter != nil && HasRequestDecorator(parameter) {
				return OutsideInputRequest
			}
			if parameter != nil && requestObject.Test(source.Text()) {
				if hasField && requestMembers[field] {
					return OutsideInputRequest
				}
				return ""
			}
		}
		if outsideInput(source, typeChecker, depth+1, true) == OutsideInputRequest {
			return OutsideInputRequest
		}
		return ""
	}

	outsideCallInput := func(value *ast.Node, typeChecker *checker.Checker, depth int, requireImmutableAlias bool) OutsideInputKind {
		name, _ := coresyntaxast.CalleeName(value, nil)
		callArguments := tsx.Arguments(value)
		if name == "String" {
			callee := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
			if len(callArguments) > 0 && coresyntaxast.IsUnshadowedGlobal(callee, name, typeChecker) {
				return outsideInput(callArguments[0], typeChecker, depth, requireImmutableAlias)
			}
			return ""
		}
		if STRING_CONVERSIONS[name] {
			var inner *ast.Node
			if callee := tsx.Unreparse(value.Expression()); ast.IsPropertyAccessExpression(callee) {
				inner = tsx.Unreparse(callee.Expression())
			} else if len(callArguments) > 0 {
				inner = callArguments[0]
			}
			if inner == nil {
				return ""
			}
			return outsideInput(inner, typeChecker, depth, requireImmutableAlias)
		}
		if READ_FILE.Test(name) && len(callArguments) > 0 && isBundledPath(callArguments[0], 0) {
			return ""
		}
		if READ_FILE.Test(name) && len(callArguments) > 0 && isProjectLocalPath(callArguments[0], 0) {
			return OutsideInputLocalFile
		}
		if isOutsideCall(value) {
			if READ_FILE.Test(name) {
				return OutsideInputFile
			}
			return OutsideInputCall
		}
		return ""
	}

	// outsideInput: which kind of outside input `value` is, following string conversions and local aliases.
	outsideInput = func(node *ast.Node, typeChecker *checker.Checker, depth int, requireImmutableAlias bool) OutsideInputKind {
		value := skipOuterExpressions(node)
		if ast.IsAwaitExpression(value) {
			return outsideInput(tsx.Unreparse(value.Expression()), typeChecker, depth, requireImmutableAlias)
		}
		if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken {
			return outsideInput(value.AsBinaryExpression().Left, typeChecker, depth, requireImmutableAlias)
		}
		if ast.IsCallExpression(value) {
			return outsideCallInput(value, typeChecker, depth, requireImmutableAlias)
		}
		if isEnvRead(value) {
			return OutsideInputEnv
		}
		if isRequestRead(value, typeChecker) {
			return OutsideInputRequest
		}
		if isMessagePayload(value) {
			return OutsideInputMessage
		}
		if ast.IsIdentifier(value) && depth < MAX_ALIAS_DEPTH {
			declaration := firstDeclaration(typeChecker, value)
			if declaration != nil && ast.IsVariableDeclaration(declaration) {
				if requireImmutableAlias && !isConstDeclarationList(declaration) {
					return ""
				}
				if initializer := declaration.Initializer(); initializer != nil {
					return outsideInput(initializer, typeChecker, depth+1, requireImmutableAlias)
				}
			}
			if declaration != nil && ast.IsBindingElement(declaration) {
				return destructuredRequestField(declaration, typeChecker, depth)
			}
		}
		return ""
	}

	return outsideInput
}

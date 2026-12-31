// Whole files or bodies held in memory only to be written out again.
package collectionsdatastores

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/collectionsjson"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionslist"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/request"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const payloadRuleID = "whole-payload-in-memory"

// requestScopedNames is /^(?:res|response|reply|next|h)$/.
var requestScopedNames = map[string]bool{"res": true, "response": true, "reply": true, "next": true, "h": true}

// fsModules is /^(?:node:)?fs(?:\/promises)?$/.
var fsModules = map[string]bool{"fs": true, "node:fs": true, "fs/promises": true, "node:fs/promises": true}
var fsReads = map[string]bool{"readFile": true, "readFileSync": true}
var wholeBodyReads = map[string]bool{"arrayBuffer": true, "blob": true, "text": true}
var fsWrites = map[string]bool{"writeFile": true, "writeFileSync": true, "appendFile": true, "appendFileSync": true, "write": true, "writeSync": true}
var byteWrappers = map[string]bool{"from": true}

func importedModule(identifier *ast.Node, typeChecker *checker.Checker) (string, bool) {
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(identifier); symbol != nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil {
		return "", false
	}
	statement := tsx.FindAncestor(declaration, ast.IsImportDeclaration)
	if statement != nil && ast.IsStringLiteral(statement.ModuleSpecifier()) {
		return statement.ModuleSpecifier().Text(), true
	}
	var variable *ast.Node
	if ast.IsVariableDeclaration(declaration) {
		variable = sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	}
	if variable != nil && ast.IsCallExpression(variable) && nodeText(expressionOf(variable)) == "require" {
		specifier := astkit.Argument(variable, 0)
		if specifier != nil && ast.IsStringLiteralLike(specifier) {
			return specifier.Text(), true
		}
		return "", false
	}
	return "", false
}

func isFsMethod(call *ast.Node, typeChecker *checker.Checker, methods map[string]bool) bool {
	callee := expressionOf(call)
	if ast.IsIdentifier(callee) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(callee); symbol != nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
		if declaration == nil || !ast.IsImportSpecifier(declaration) {
			return false
		}
		imported := declaration.PropertyNameOrName()
		module, _ := importedModule(callee, typeChecker)
		return methods[imported.Text()] && fsModules[module]
	}
	if !ast.IsPropertyAccessExpression(callee) || !methods[callee.Name().Text()] {
		return false
	}
	root := sharedmisc.UnwrapExpression(expressionOf(callee))
	for ast.IsPropertyAccessExpression(root) && root.Name().Text() == "promises" {
		root = sharedmisc.UnwrapExpression(expressionOf(root))
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	module, _ := importedModule(root, typeChecker)
	return fsModules[module]
}

func isPropertyNameIdentifier(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return (ast.IsPropertyAccessExpression(parent) && parent.Name() == node) ||
		(ast.IsPropertyAssignment(parent) && parent.Name() == node) ||
		(ast.IsBindingElement(parent) && parent.PropertyName() == node) ||
		(ast.IsPropertyDeclaration(parent) && parent.Name() == node) ||
		(ast.IsPropertySignatureDeclaration(parent) && parent.Name() == node) ||
		(ast.IsMethodDeclaration(parent) && parent.Name() == node)
}

func mentionsAnySymbol(node *ast.Node, symbols map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	mentioned := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if mentioned {
			return
		}
		if ast.IsIdentifier(child) {
			if !isPropertyNameIdentifier(child) {
				symbol := requestsql.ValueSymbol(child, typeChecker)
				if symbol != nil && symbols[symbol] {
					mentioned = true
				}
			}
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return mentioned
}

// Koa's context exposes the request input under these members. `ctx.state`, `ctx.app` and the
// response are server-side, so a path read through them is not chosen by the request.
var koaRequestFields = map[string]bool{
	"query": true, "params": true, "request": true, "headers": true, "cookies": true, "url": true, "path": true,
	"querystring": true, "originalUrl": true, "href": true, "host": true, "hostname": true, "ip": true, "ips": true,
	"protocol": true, "secure": true, "method": true,
}

type mentionsFunction func(node *ast.Node, symbols map[*ast.Symbol]bool) bool

// Whether a read of the context identifier touches a request member; reading the context whole
// stays conservative.
func isKoaRequestField(identifier *ast.Node) bool {
	access := tsx.Parent(identifier)
	if !ast.IsPropertyAccessExpression(access) || expressionOf(access) != identifier {
		return true
	}
	return koaRequestFields[access.Name().Text()]
}

// A Koa handler's request-derived symbols only count when the context is read through a request
// member, so `ctx.state.filePath` is not treated as a request-chosen path.
func koaMentions(handler model.FunctionWithBody, typeChecker *checker.Checker) mentionsFunction {
	if request.FrameworkHandlerKind(handler) != request.FrameworkHandlerKindKoa {
		return nil
	}
	var parameter *ast.Node
	if parameters := tsx.Parameters(handler); len(parameters) > 0 {
		parameter = parameters[0]
	}
	var contextSymbol *ast.Symbol
	if parameter != nil && ast.IsIdentifier(parameter.Name()) {
		contextSymbol = typeChecker.GetSymbolAtLocation(parameter.Name())
	}
	if contextSymbol == nil {
		return nil
	}
	return func(node *ast.Node, symbols map[*ast.Symbol]bool) bool {
		mentioned := false
		var visit func(child *ast.Node)
		visit = func(child *ast.Node) {
			if mentioned {
				return
			}
			if ast.IsIdentifier(child) {
				if !isPropertyNameIdentifier(child) {
					symbol := requestsql.ValueSymbol(child, typeChecker)
					if symbol != nil && symbols[symbol] && (symbol != contextSymbol || isKoaRequestField(child)) {
						mentioned = true
					}
				}
				return
			}
			tsx.ForEachChild(child, visit)
		}
		visit(node)
		return mentioned
	}
}

func requestMentions(handler model.FunctionWithBody, typeChecker *checker.Checker) mentionsFunction {
	if koa := koaMentions(handler, typeChecker); koa != nil {
		return koa
	}
	return func(node *ast.Node, symbols map[*ast.Symbol]bool) bool {
		return mentionsAnySymbol(node, symbols, typeChecker)
	}
}

func propertyKeyName(node *ast.Node) (string, bool) {
	if ast.IsIdentifier(node) || ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) {
		return node.Text(), true
	}
	return "", false
}

// objectPropertyExpression returns the expression a key holds, or unknown for `'unknown'`; both are zero for undefined.
func objectPropertyExpression(
	object *ast.Node,
	keyName string,
	symbols map[*ast.Symbol]bool,
	typeChecker *checker.Checker,
	mentions mentionsFunction,
) (expression *ast.Node, unknown bool) {
	properties := object.Properties()
	for index := len(properties) - 1; index >= 0; index -= 1 {
		property := properties[index]
		if ast.IsPropertyAssignment(property) {
			propertyKey, hasKey := propertyKeyName(property.Name())
			if hasKey && propertyKey == keyName {
				return tsx.Unreparse(property.Initializer()), false
			}
			if !hasKey && mentions(property, symbols) {
				return nil, true
			}
		} else if ast.IsShorthandPropertyAssignment(property) {
			if property.Name().Text() == keyName {
				return property.Name(), false
			}
		} else if ast.IsSpreadAssignment(property) {
			if mentions(expressionOf(property), symbols) {
				return nil, true
			}
		}
	}
	return nil, false
}

func addAllBindingSymbols(name *ast.Node, symbols map[*ast.Symbol]bool, typeChecker *checker.Checker) {
	if ast.IsIdentifier(name) {
		if symbol := typeChecker.GetSymbolAtLocation(name); symbol != nil {
			symbols[symbol] = true
		}
		return
	}
	for _, element := range name.Elements() {
		// An array binding hole is a binding element without a name.
		if element.Name() != nil {
			addAllBindingSymbols(element.Name(), symbols, typeChecker)
		}
	}
}

func addObjectBindingSymbols(
	name *ast.Node,
	value *ast.Node,
	symbols map[*ast.Symbol]bool,
	typeChecker *checker.Checker,
	mentions mentionsFunction,
) {
	anyMentioned := mentions(value, symbols)
	for _, element := range name.Elements() {
		if element.AsBindingElement().DotDotDotToken != nil {
			if anyMentioned {
				addAllBindingSymbols(element.Name(), symbols, typeChecker)
			}
			continue
		}
		keyNode := element.PropertyNameOrName()
		keyName, hasKeyName := "", false
		if !ast.IsObjectBindingPattern(keyNode) && !ast.IsArrayBindingPattern(keyNode) {
			keyName, hasKeyName = propertyKeyName(keyNode)
		}
		if !hasKeyName {
			if anyMentioned {
				addAllBindingSymbols(element.Name(), symbols, typeChecker)
			}
			continue
		}
		selected, unknown := objectPropertyExpression(value, keyName, symbols, typeChecker, mentions)
		if unknown {
			addAllBindingSymbols(element.Name(), symbols, typeChecker)
		} else if selected != nil {
			addBindingSymbols(element.Name(), selected, symbols, typeChecker, mentions)
		} else if element.Initializer() != nil && mentions(tsx.Unreparse(element.Initializer()), symbols) {
			addAllBindingSymbols(element.Name(), symbols, typeChecker)
		}
	}
}

func anyElementMentions(elements []*ast.Node, symbols map[*ast.Symbol]bool, mentions mentionsFunction) bool {
	for _, element := range elements {
		if mentions(element, symbols) {
			return true
		}
	}
	return false
}

func addArrayBindingSymbols(
	name *ast.Node,
	value *ast.Node,
	symbols map[*ast.Symbol]bool,
	typeChecker *checker.Checker,
	mentions mentionsFunction,
) {
	anyMentioned := mentions(value, symbols)
	spreadSeen := false
	valueElements := value.Elements()
	nameElements := name.Elements()
	for index := 0; index < len(nameElements); index += 1 {
		var literalElement *ast.Node
		if index < len(valueElements) {
			literalElement = valueElements[index]
		}
		if literalElement != nil && ast.IsSpreadElement(literalElement) {
			spreadSeen = true
		}
		element := nameElements[index]
		// An array binding hole is a binding element without a name.
		if element.Name() == nil {
			continue
		}
		if element.AsBindingElement().DotDotDotToken != nil {
			rest := valueElements
			if !spreadSeen {
				rest = valueElements[min(index, len(valueElements)):]
			}
			if anyElementMentions(rest, symbols, mentions) {
				addAllBindingSymbols(element.Name(), symbols, typeChecker)
			}
			continue
		}
		if spreadSeen {
			if anyMentioned {
				addAllBindingSymbols(element.Name(), symbols, typeChecker)
			}
			continue
		}
		if literalElement != nil {
			addBindingSymbols(element.Name(), literalElement, symbols, typeChecker, mentions)
		} else if element.Initializer() != nil && mentions(tsx.Unreparse(element.Initializer()), symbols) {
			addAllBindingSymbols(element.Name(), symbols, typeChecker)
		}
	}
}

func addBindingSymbols(
	name *ast.Node,
	initializer *ast.Node,
	symbols map[*ast.Symbol]bool,
	typeChecker *checker.Checker,
	mentions mentionsFunction,
) {
	if ast.IsIdentifier(name) {
		if mentions(initializer, symbols) {
			if symbol := typeChecker.GetSymbolAtLocation(name); symbol != nil {
				symbols[symbol] = true
			}
		}
		return
	}
	value := sharedmisc.UnwrapExpression(initializer)
	if ast.IsObjectBindingPattern(name) && ast.IsObjectLiteralExpression(value) {
		addObjectBindingSymbols(name, value, symbols, typeChecker, mentions)
		return
	}
	if ast.IsArrayBindingPattern(name) && ast.IsArrayLiteralExpression(value) {
		addArrayBindingSymbols(name, value, symbols, typeChecker, mentions)
		return
	}
	if mentions(initializer, symbols) {
		addAllBindingSymbols(name, symbols, typeChecker)
	}
}

// Handler parameters (minus the response objects) and locals computed from them.
func requestDerivedSymbols(
	handler model.FunctionWithBody,
	typeChecker *checker.Checker,
	mentions mentionsFunction,
) map[*ast.Symbol]bool {
	symbols := map[*ast.Symbol]bool{}
	for index, parameter := range tsx.Parameters(handler) {
		// Only a later parameter can be a response object; the first one carries the request or event,
		// whatever it is named.
		if !ast.IsIdentifier(parameter.Name()) || (index > 0 && requestScopedNames[parameter.Name().Text()]) {
			continue
		}
		if symbol := typeChecker.GetSymbolAtLocation(parameter.Name()); symbol != nil {
			symbols[symbol] = true
		}
	}
	for _, binding := range requestsql.DestructuredRequestBindings(handler) {
		if symbol := typeChecker.GetSymbolAtLocation(binding); symbol != nil {
			symbols[symbol] = true
		}
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsVariableDeclaration(node) && node.Initializer() != nil && mentions(tsx.Unreparse(node.Initializer()), symbols) {
			addBindingSymbols(node.Name(), tsx.Unreparse(node.Initializer()), symbols, typeChecker, mentions)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(handler.Body())
	return symbols
}

var smallTextFilePattern = jsre.MustCompile(`^(?:\.(?:ya?ml|json|toml|ini|tf|md)|Dockerfile)$`, "")
var parsingCallee = jsre.MustCompile(`^(?:JSON\.parse|yaml\.load|toml\.parse|ini\.parse)$`, "i")
var requestedFileSuffix = jsre.MustCompile(`^\.(?:ya?ml|tf|json|md)$`, "")

func isParsedOrTransformedRead(call, path *ast.Node) bool {
	parent := tsx.Parent(skipByteWrappers(call))
	if ast.IsCallExpression(parent) {
		if name, ok := coresyntaxast.MemberPath(expressionOf(parent)); ok && parsingCallee.Test(name) {
			return true
		}
	}
	// Only a fixed final component determines the suffix. A fallback literal does not.
	value := sharedmisc.UnwrapExpression(path)
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		value = sharedmisc.UnwrapExpression(value.AsBinaryExpression().Right)
	} else if ast.IsCallExpression(value) {
		name, _ := coresyntaxast.CalleeName(value, nil)
		arguments := tsx.Arguments(value)
		if len(arguments) == 0 || (name != "join" && name != "resolve") {
			return false
		}
		value = sharedmisc.UnwrapExpression(arguments[len(arguments)-1])
	}
	return ast.IsStringLiteralLike(value) && smallTextFilePattern.Test(value.Text())
}

func splitsReadText(call, path, body *ast.Node, typeChecker *checker.Checker) bool {
	pathName, known := coresyntaxast.MemberPath(path)
	if !known {
		return false
	}
	read := skipByteWrappers(call)
	declaration := tsx.Parent(read)
	hasSuffix, splits := false, false
	tsx.ForEachDescendant(body, func(node *ast.Node) {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(expressionOf(node)) {
			return
		}
		access := expressionOf(node)
		receiver := expressionOf(access)
		switch access.Name().Text() {
		case "endsWith":
			suffix := astkit.Argument(node, 0)
			if suffix != nil && ast.IsStringLiteralLike(suffix) && requestedFileSuffix.Test(suffix.Text()) {
				name, ok := coresyntaxast.MemberPath(receiver)
				hasSuffix = hasSuffix || ok && name == pathName
			}
		case "split":
			splits = splits || receiver == read || (ast.IsVariableDeclaration(declaration) &&
				ast.IsIdentifier(receiver) && astkit.FirstDeclaration(receiver, typeChecker) == declaration)
		}
	})
	return hasSuffix && splits
}

// A decoded text response may be a template or a manifest. If one branch
// rewrites the text, a direct pipeline is only an option for the other branch.
func conditionallyTransformsText(call, scope *ast.Node, typeChecker *checker.Checker) bool {
	encoding := astkit.Argument(call, 1)
	if encoding == nil || !ast.IsStringLiteralLike(encoding) ||
		(!strings.EqualFold(encoding.Text(), "utf8") && !strings.EqualFold(encoding.Text(), "utf-8")) {
		return false
	}
	declaration := tsx.Parent(skipByteWrappers(call))
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) || !coresyntaxast.IsConstDeclaration(declaration) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), scope, typeChecker)
	if len(uses) != 2 {
		return false
	}
	for index, original := range uses {
		choice := tsx.Parent(original)
		if !ast.IsConditionalExpression(choice) {
			continue
		}
		conditional := choice.AsConditionalExpression()
		converted := conditional.WhenTrue
		if converted == original {
			converted = conditional.WhenFalse
		} else if conditional.WhenFalse != original {
			continue
		}
		input := uses[1-index]
		return ast.IsCallExpression(converted) && slices.Contains(tsx.Arguments(converted), input) &&
			!isWriteSink(converted, input, false, typeChecker)
	}
	return false
}

func checkRequestFileRead(call *ast.Node, context *rule.Context) {
	path := astkit.Argument(call, 0)
	// The callee test comes first: the handler lookup walks every ancestor of every call.
	if path == nil || !isFsMethod(call, context.Checker, fsReads) || ast.IsStringLiteralLike(sharedmisc.UnwrapExpression(path)) {
		return
	}
	handler := requestsources.EnclosingRequestHandler(call)
	if handler == nil || !coresyntaxast.HasFunctionBody(handler) || isParsedOrTransformedRead(call, path) {
		return
	}
	requestMention := requestMentions(handler, context.Checker)
	if !requestMention(path, requestDerivedSymbols(handler, context.Checker, requestMention)) {
		return
	}
	if strings.Contains(context.Text, "endsWith") && strings.Contains(context.Text, "split") &&
		splitsReadText(call, path, handler.Body(), context.Checker) {
		return
	}
	anchor := expressionOf(call)
	if ast.IsPropertyAccessExpression(expressionOf(call)) {
		anchor = expressionOf(call).Name()
	}
	if conditionallyTransformsText(call, handler.Body(), context.Checker) {
		context.Report(anchor, payloadRuleID,
			"This reads the full file before choosing whether to transform its text. For large files, stream the unchanged branch and bound the size of the text passed to the transformation.",
			"The transformed branch consumes the decoded text, so streaming the original file directly would change its output.", nil)
		return
	}
	context.Report(
		anchor,
		payloadRuleID,
		"This reads a whole file chosen by the request into memory, so concurrent requests for large files hold every byte at once. Stream it instead: `await pipeline(createReadStream(path), response)` (`node:stream/promises`), and cap the size with `stat` when the file must be buffered.",
		"",
		nil,
	)
}

// `Buffer.from(x)` or `new Uint8Array(x)` only change how the same bytes are viewed.
func skipByteWrappers(node *ast.Node) *ast.Node {
	current := node
	for parent := tsx.Parent(current); parent != nil; current, parent = parent, tsx.Parent(parent) {
		if ast.IsOuterExpression(parent, ast.OEKAll) || ast.IsAwaitExpression(parent) {
			continue
		}
		isWrapperCall := ast.IsCallExpression(parent) &&
			astkit.Argument(parent, 0) == current &&
			ast.IsPropertyAccessExpression(expressionOf(parent)) &&
			byteWrappers[expressionOf(parent).Name().Text()]
		isViewConstruction := ast.IsNewExpression(parent) && astkit.Argument(parent, 0) == current
		if !isWrapperCall && !isViewConstruction {
			break
		}
	}
	return current
}

func isWriteSink(call, argument *ast.Node, fileOrStreamOnly bool, typeChecker *checker.Checker) bool {
	// fs takes the path or descriptor first. Writable streams and open
	// FileHandle instances instead take the payload as their first argument.
	if isFsMethod(call, typeChecker, fsWrites) {
		return astkit.Argument(call, 1) == argument && !ast.IsSpreadElement(astkit.Argument(call, 0))
	}
	callee := expressionOf(call)
	if !ast.IsPropertyAccessExpression(callee) || astkit.Argument(call, 0) != argument {
		return false
	}
	switch callee.Name().Text() {
	case "write":
		return true
	case "end", "send":
		return !fileOrStreamOnly
	case "writeFile", "appendFile":
		symbol := typeChecker.GetTypeAtLocation(expressionOf(callee)).Symbol()
		if symbol != nil && symbol.Name == "FileHandle" {
			for _, declaration := range symbol.Declarations {
				if source, _ := perfanalysis.PackageOf(declaration); source == "@types/node" {
					return true
				}
			}
		}
	}
	return false
}

// True when the value is only handed to a write call, directly or through a local that is never
// used otherwise.
func isOnlyWrittenOut(value, scope *ast.Node, fileOrStreamOnly bool, typeChecker *checker.Checker) bool {
	outer := skipByteWrappers(value)
	parent := tsx.Parent(outer)
	if ast.IsCallExpression(parent) {
		return isWriteSink(parent, outer, fileOrStreamOnly, typeChecker)
	}
	if !ast.IsVariableDeclaration(parent) || tsx.Unreparse(parent.Initializer()) != outer || !ast.IsIdentifier(parent.Name()) {
		return false
	}
	uses := collectionsjson.IdentifierUses(scope, parent.Name().Text(), parent.Name())
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		useOuter := skipByteWrappers(use)
		if !ast.IsCallExpression(tsx.Parent(useOuter)) || !isWriteSink(tsx.Parent(useOuter), useOuter, fileOrStreamOnly, typeChecker) {
			return false
		}
	}
	return true
}

func isFetchResponse(receiver *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetTypeAtLocation(receiver).Symbol()
	if symbol == nil || symbol.Name != "Response" {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
		switch source, _ := perfanalysis.PackageOf(declaration); source {
		case "@types/node", "undici", "undici-types", "node-fetch", "@types/node-fetch":
			return true
		}
	}
	return false
}

func checkDownloadedBody(call *ast.Node, context *rule.Context) {
	download := collectionslist.ClientDownloadsClientDownload(call, context)
	if download == nil {
		download = fetchDownload(call, context.Checker)
	}
	if download == nil {
		return
	}
	var scope *ast.Node
	if owner := tsx.FindAncestor(call, coresyntaxast.HasFunctionBody); owner != nil {
		scope = owner.Body()
	}
	if scope == nil {
		return
	}
	for _, value := range download.Values {
		if !isOnlyWrittenOut(value, scope, download.TextOnly, context.Checker) {
			return
		}
	}
	context.Report(download.Anchor, payloadRuleID, download.Message, "", nil)
}

func fetchDownload(call *ast.Node, typeChecker *checker.Checker) *collectionslist.ClientDownload {
	access := expressionOf(call)
	if !ast.IsPropertyAccessExpression(access) ||
		!wholeBodyReads[access.Name().Text()] ||
		len(astkit.Arguments(call)) != 0 ||
		!isFetchResponse(expressionOf(access), typeChecker) {
		return nil
	}
	return &collectionslist.ClientDownload{
		Values:   []*ast.Node{call},
		Anchor:   access.Name(),
		TextOnly: access.Name().Text() == "text",
		Message:  "`" + access.Name().Text() + "()` buffers the whole download in memory only to write it out again. Stream it: `await pipeline(Readable.fromWeb(response.body), createWriteStream(path))` (`node:stream`, `node:stream/promises`).",
	}
}

func pushesFromStream(pushCall *ast.Node) bool {
	for node := tsx.Parent(pushCall); node != nil; node = tsx.Parent(node) {
		if ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil {
			return true
		}
		isDataListener := false
		if ast.IsFunctionLike(node) {
			parent := tsx.Parent(node)
			if ast.IsCallExpression(parent) && ast.IsPropertyAccessExpression(expressionOf(parent)) && expressionOf(parent).Name().Text() == "on" {
				first := astkit.Argument(parent, 0)
				isDataListener = ast.IsStringLiteralLike(first) && first.Text() == "data"
			}
		}
		if isDataListener {
			return true
		}
	}
	return false
}

func accumulatesStream(chunks *ast.Node, scope *ast.Node, typeChecker *checker.Checker) bool {
	binding := typeChecker.GetSymbolAtLocation(chunks)
	for _, use := range collectionsjson.IdentifierUses(scope, chunks.Text(), nil) {
		access := tsx.Parent(use)
		call := tsx.Parent(access)
		if ast.IsPropertyAccessExpression(access) &&
			expressionOf(access) == use &&
			access.Name().Text() == "push" &&
			ast.IsCallExpression(call) && expressionOf(call) == access &&
			typeChecker.GetSymbolAtLocation(use) == binding &&
			pushesFromStream(call) {
			return true
		}
	}
	return false
}

func isBufferConcat(access *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "concat" {
		return false
	}
	receiver := expressionOf(access)
	if !ast.IsIdentifier(receiver) || receiver.Text() != "Buffer" {
		return false
	}
	if coresyntaxast.IsUnshadowedGlobal(receiver, "Buffer", typeChecker) {
		return true
	}
	// An inline declare const describes the runtime global without creating a local value.
	if symbol := typeChecker.GetSymbolAtLocation(receiver); symbol != nil {
		declaration := symbol.ValueDeclaration
		if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Initializer() == nil &&
			ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsAmbient != 0 {
			return true
		}
	}
	binding := coresyntaxast.ImportedMember(receiver, typeChecker)
	return binding != nil && binding.Exported != nil && *binding.Exported == "Buffer" &&
		(binding.Module == "node:buffer" || binding.Module == "buffer")
}

func checkBufferedStream(call *ast.Node, access *ast.Node, context *rule.Context) {
	chunks := astkit.Argument(call, 0)
	var chunkList *ast.Node
	if chunks != nil {
		chunkList = sharedmisc.UnwrapExpression(chunks)
	}
	if !isBufferConcat(access, context.Checker) || chunkList == nil || !ast.IsIdentifier(chunkList) {
		return
	}
	var scope *ast.Node
	if owner := tsx.FindAncestor(call, coresyntaxast.HasFunctionBody); owner != nil {
		scope = owner.Body()
	}
	if scope == nil || !accumulatesStream(chunkList, scope, context.Checker) || !isOnlyWrittenOut(call, scope, false, context.Checker) {
		return
	}
	context.Report(
		access.Name(),
		payloadRuleID,
		"The stream is collected into one Buffer only to be written out again, so memory use equals the payload size. Connect the streams instead: `await pipeline(source, destination)` (`node:stream/promises`).",
		"",
		nil,
	)
}

// Reports `whole-payload-in-memory` findings on call expressions.
func CheckWholePayload(node *ast.Node, context *rule.Context) {
	if ast.IsPropertyAccessExpression(expressionOf(node)) {
		checkBufferedStream(node, expressionOf(node), context)
	}
	checkDownloadedBody(node, context)
	checkRequestFileRead(node, context)
}

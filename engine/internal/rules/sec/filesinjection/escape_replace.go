// Detect incomplete literal string replacements used for escaping.
package filesinjection

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposurefrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const escapeReplaceRuleId = "escape-replace-incomplete"

var REPLACE_METHODS = map[string]bool{"replace": true, "replaceAll": true}
var STRING_COMPARISONS = map[string]bool{"includes": true, "indexOf": true, "lastIndexOf": true, "startsWith": true, "endsWith": true}

// Characters that markup, string literals, shells, Markdown tables and URLs give a meaning.
var ESCAPE_RELEVANT = map[string]bool{"<": true, ">": true, "&": true, "\"": true, "'": true, "`": true, "\\": true, "|": true, "%": true, "\n": true}
var NAMED_ENTITIES = map[string]string{"lt": "<", "gt": ">", "amp": "&", "quot": "\"", "apos": "'"}

// REGEX_SYNTAX is `new Set('\\^$.|?*+()[]{}/')`: the characters of the string.
const REGEX_SYNTAX = "\\^$.|?*+()[]{}/"

var ESCAPED_LETTERS = map[string]string{"n": "\n", "r": "\r", "t": "\t"}

var ENTITY_PATTERN = jsre.MustCompile(`^&(?:#x([\da-f]+)|#(\d+)|([a-z]+));$`, "i")
var PERCENT_PATTERN = jsre.MustCompile(`^%([\da-f]{2})$`, "i")

const MAX_DEPTH = 8

// Global functions whose result never contains a backslash.
var BACKSLASH_FREE_RESULTS = map[string]bool{"encodeURIComponent": true, "encodeURI": true, "escape": true, "btoa": true}

// What a pattern argument matches: one character or a class of them, and whether every match is
// replaced. Nil for any other pattern.
type escapePattern struct {
	characters *jskit.Set[string]
	global     bool
}

// regexEscape: `\|` is `|`, `\n` a newline; ok is false for class escapes such as `\d` and code escapes such as `\x7c`.
// The character is one code point of the pattern source; the TypeScript tests `/^[^\da-z]$/i` against it, which needs
// exactly one UTF-16 unit, so a code point beyond the BMP (two units) never matches. A non-ASCII unit is never
// folded onto an ASCII letter by the i flag without the u flag.
func regexEscape(character rune) (string, bool) {
	if mapped, found := ESCAPED_LETTERS[string(character)]; found {
		return mapped, true
	}
	if character > 0xFFFF || isAsciiAlphanumeric(character, true) {
		return "", false
	}
	return string(character), true
}

// `["'|]`: the characters of a class without ranges or negation. Nil when there is none.
func classCharacters(body string) *jskit.Set[string] {
	characters := jskit.NewSet[string]()
	// Array.from(body.slice(1, -1)): the body starts with `[` and ends with `]`, both one unit.
	parts := []rune(body[1 : len(body)-1])
	if len(parts) == 0 || parts[0] == '^' {
		return nil
	}
	for index := 0; index < len(parts); index++ {
		character := parts[index]
		var mapped string
		found := true
		if character == BACKSLASH {
			index++
			// regexEscape(parts[++index] ?? '')
			if index < len(parts) {
				mapped, found = regexEscape(parts[index])
			} else {
				found = false
			}
		} else if character == '[' || character == ']' || (character == '-' && index > 0 && index < len(parts)-1) {
			return nil
		} else {
			mapped = string(character)
		}
		if !found {
			return nil
		}
		characters.Add(mapped)
	}
	return characters
}

func regexCharacters(body string) *jskit.Set[string] {
	if strings.HasPrefix(body, "[") && strings.HasSuffix(body, "]") {
		// A body of one character cannot be both; the slice below needs two.
		if len(body) >= 2 {
			return classCharacters(body)
		}
	}
	parts := []rune(body)
	if len(parts) == 1 {
		if strings.Contains(REGEX_SYNTAX, body) {
			return nil
		}
		return jskit.NewSet(string(parts[0]))
	}
	if len(parts) == 2 && parts[0] == BACKSLASH {
		if escaped, found := regexEscape(parts[1]); found {
			return jskit.NewSet(escaped)
		}
	}
	return nil
}

// A literal argument, or the initializer of the `const` it names.
func constantValue(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := unwrap(argument)
	if !ast.IsIdentifier(value) {
		return value
	}
	declarations := exposurefrontend.DeclarationsOf(value, context)
	if len(declarations) == 0 {
		return value
	}
	declaration := declarations[0]
	if !ast.IsVariableDeclaration(declaration) || initializerOfDeclaration(declaration) == nil {
		return value
	}
	list := parentOf(declaration)
	isConstant := ast.IsVariableDeclarationList(list) && list.Flags&ast.NodeFlagsConst != 0
	if isConstant {
		return unwrap(initializerOfDeclaration(declaration))
	}
	return value
}

func patternOf(argument *ast.Node, context *model.SecurityRuleContext) *escapePattern {
	pattern := constantValue(argument, context)
	if ast.IsStringLiteralLike(pattern) {
		parts := []rune(pattern.Text())
		if len(parts) == 1 {
			return &escapePattern{characters: jskit.NewSet(string(parts[0])), global: false}
		}
		return nil
	}
	if !ast.IsRegularExpressionLiteral(pattern) {
		return nil
	}
	text := pattern.Text()
	source, flags := splitRegexLiteral(text)
	var characters *jskit.Set[string]
	if !strings.Contains(flags, "y") {
		characters = regexCharacters(source)
	}
	if characters == nil {
		return nil
	}
	return &escapePattern{characters: characters, global: strings.Contains(flags, "g")}
}

// codePointAt0 is `character.codePointAt(0)` of a non-empty text.
func codePointAt0(character string) float64 {
	for _, point := range character {
		return float64(point)
	}
	return -1
}

// `&lt;`, `&#60;` or `&#x3c;` for `<`.
func isEntityFor(character string, replacement string) bool {
	match := ENTITY_PATTERN.Exec(replacement)
	if match == nil {
		return false
	}
	hex, hasHex := match.Group(1)
	decimal, _ := match.Group(2)
	name, hasName := match.Group(3)
	if hasName {
		entity, found := NAMED_ENTITIES[jskit.ToLowerCase(name)]
		return found && entity == character
	}
	var code float64
	if !hasHex {
		code, _ = jskit.ToNumber(decimal)
	} else {
		code, _ = jskit.ParseInt(hex, 16)
	}
	return code == codePointAt0(character)
}

func isPercentFor(character string, replacement string) bool {
	match := PERCENT_PATTERN.Exec(replacement)
	if match == nil {
		return false
	}
	digits, _ := match.Group(1)
	code, _ := jskit.ParseInt(digits, 16)
	return code == codePointAt0(character)
}

func isBackslashFor(character string, replacement string) bool {
	return replacement == "\\"+character || (character == "\n" && replacement == "\\n")
}

func isEscapedForm(character string, replacement string) bool {
	text := strings.ReplaceAll(replacement, "$&", character)
	return isBackslashFor(character, text) || isEntityFor(character, text) || isPercentFor(character, text)
}

// methodShape is the `{ name, nameNode, receiver }` methodName returns.
type methodShape struct {
	name     string
	nameNode *ast.Node
	receiver *ast.Node
}

// The callee name of `s.replace(...)`, `s?.replace(...)` or `s['replace'](...)`.
func methodName(call *ast.Node) *methodShape {
	callee := unwrap(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return nil
	}
	if ast.IsPropertyAccessExpression(callee) {
		return &methodShape{name: callee.Name().Text(), nameNode: callee.Name(), receiver: expressionOf(callee)}
	}
	nameNode := tsx.Unreparse(callee.AsElementAccessExpression().ArgumentExpression)
	key := unwrap(nameNode)
	if !ast.IsStringLiteralLike(key) {
		return nil
	}
	return &methodShape{name: key.Text(), nameNode: nameNode, receiver: expressionOf(callee)}
}

// The method resolves to `String.prototype.replace`: a project class with its own `replace` and an
// untyped receiver do not.
func isStringMethod(nameNode *ast.Node, context *model.SecurityRuleContext) bool {
	declarations := exposurefrontend.DeclarationsOf(nameNode, context)
	if len(declarations) == 0 {
		return false
	}
	for _, declaration := range declarations {
		owner := declaration.Parent
		if !reportcontextunit.IsDefaultLibrary(context.Context, ast.GetSourceFileOfNode(declaration)) ||
			owner == nil || !ast.IsInterfaceDeclaration(owner) || owner.Name().Text() != "String" {
			return false
		}
	}
	return true
}

func outerExpression(node *ast.Node) *ast.Node {
	expression := node
	for {
		parent := parentOf(expression)
		if parent == nil || !ast.IsOuterExpression(parent, ast.OEKAll) {
			return expression
		}
		expression = parent
	}
}

func isJsonStringify(call *ast.Node, context *model.SecurityRuleContext) bool {
	method := methodName(call)
	return method != nil &&
		method.name == "stringify" &&
		coresyntaxast.IsUnshadowedGlobal(unwrap(method.receiver), "JSON", context.Checker) &&
		exposurefrontend.DeclaredInDefaultLibrary(method.nameNode, context)
}

func isExported(name *ast.Node, context *model.SecurityRuleContext) bool {
	// Export specifiers have their own alias symbols, so a symbol-based reference walk may miss them.
	symbol := context.Checker.GetSymbolAtLocation(name)
	if symbol == nil {
		return false
	}
	for _, statement := range tsx.Statements(context.File.AsNode()) {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		declaration := statement.AsExportDeclaration()
		if declaration.ModuleSpecifier != nil || declaration.ExportClause == nil || !ast.IsNamedExports(declaration.ExportClause) {
			continue
		}
		for _, entry := range declaration.ExportClause.AsNamedExports().Elements.Nodes {
			specifier := entry.AsExportSpecifier()
			exported := specifier.PropertyName
			if exported == nil {
				exported = entry.Name()
			}
			if context.Checker.ResolveName(exported.Text(), entry, ast.SymbolFlagsValue, false) == symbol {
				return true
			}
		}
	}
	return false
}

func isJsonReplacerArgument(argument *ast.Node, context *model.SecurityRuleContext) bool {
	consumer := parentOf(argument)
	return consumer != nil && ast.IsCallExpression(consumer) && at(astkit.Arguments(consumer), 1) == argument && isJsonStringify(consumer, context)
}

func onlyUsedAsJsonReplacer(name *ast.Node, context *model.SecurityRuleContext) bool {
	if isExported(name, context) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(name, context.File.AsNode(), context.Checker)
	if len(uses) == 0 {
		return false
	}
	for _, use := range uses {
		if !isJsonReplacerArgument(outerExpression(use), context) {
			return false
		}
	}
	return true
}

func isLocalJsonReplacer(owner *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsFunctionDeclaration(owner) {
		parent := parentOf(owner)
		if owner.Name() == nil || (ast.IsSourceFile(parent) && !ast.IsExternalModule(parent.AsSourceFile())) {
			return false
		}
		if ast.HasSyntacticModifier(owner, ast.ModifierFlagsExport) {
			return false
		}
		return onlyUsedAsJsonReplacer(owner.Name(), context)
	}
	if !ast.IsArrowFunction(owner) && !ast.IsFunctionExpression(owner) {
		return false
	}
	holder := outerExpression(owner)
	if isJsonReplacerArgument(holder, context) {
		return true
	}
	declaration := parentOf(holder)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || initializerOfDeclaration(declaration) != holder {
		return false
	}
	list := parentOf(declaration)
	if !ast.IsIdentifier(declaration.Name()) || !ast.IsVariableDeclarationList(list) {
		return false
	}
	if list.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	statement := parentOf(list)
	if ast.IsVariableStatement(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return false
	}
	return onlyUsedAsJsonReplacer(declaration.Name(), context)
}

// The value a function returns: a `return` statement or an arrow body, through conditional branches.
func returningFunction(call *ast.Node) *ast.Node {
	expression := outerExpression(call)
	for {
		parent := parentOf(expression)
		if parent == nil || !ast.IsConditionalExpression(parent) || tsx.Unreparse(parent.AsConditionalExpression().Condition) == expression {
			break
		}
		expression = outerExpression(parent)
	}
	consumer := parentOf(expression)
	if ast.IsReturnStatement(consumer) {
		return tsx.FindAncestor(consumer, ast.IsFunctionLike)
	}
	if ast.IsArrowFunction(consumer) && tsx.Unreparse(consumer.Body()) == expression {
		return consumer
	}
	return nil
}

func consumedByComparisonOrJson(call *ast.Node, context *model.SecurityRuleContext) bool {
	expression := outerExpression(call)
	consumer := parentOf(expression)
	if ast.IsBinaryExpression(consumer) {
		operator := consumer.AsBinaryExpression().OperatorToken.Kind
		return operator == ast.KindEqualsEqualsToken ||
			operator == ast.KindEqualsEqualsEqualsToken ||
			operator == ast.KindExclamationEqualsToken ||
			operator == ast.KindExclamationEqualsEqualsToken
	}
	owner := returningFunction(call)
	if owner != nil {
		return isLocalJsonReplacer(owner, context)
	}
	if !ast.IsCallExpression(consumer) || at(astkit.Arguments(consumer), 0) != expression {
		return false
	}
	if len(astkit.Arguments(consumer)) == 1 && isJsonStringify(consumer, context) {
		return true
	}
	method := methodName(consumer)
	return method != nil && STRING_COMPARISONS[method.name] && isStringMethod(method.nameNode, context)
}

// A pattern that is not a literal may match backslashes.
func matchesBackslash(argument *ast.Node, context *model.SecurityRuleContext) bool {
	if argument == nil {
		return false
	}
	pattern := constantValue(argument, context)
	if ast.IsStringLiteralLike(pattern) {
		return strings.ContainsRune(pattern.Text(), BACKSLASH)
	}
	if !ast.IsRegularExpressionLiteral(pattern) || strings.Contains(pattern.Text(), "\\\\") {
		return true
	}
	source, flags := splitRegexLiteral(pattern.Text())
	switch source {
	case "\\x5c", "\\x5C", "\\u005c", "\\u005C":
		return true
	}
	// Braced code points are escapes only in Unicode mode.
	digits, braced := strings.CutPrefix(source, "\\u{")
	if !braced || !strings.HasSuffix(digits, "}") || !strings.ContainsAny(flags, "uv") {
		return false
	}
	value := strings.TrimLeft(strings.TrimSuffix(digits, "}"), "0")
	return value == "5c" || value == "5C"
}

// `replace(/\\/g, ...)`, `replaceAll('\\', ...)` or `split('\\')`, whatever the receiver.
func escapesBackslash(node *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	method := methodName(node)
	return method != nil &&
		(REPLACE_METHODS[method.name] || method.name == "split") &&
		matchesBackslash(at(astkit.Arguments(node), 0), context)
}

// escapeEvidence is `boolean | undefined`.
type escapeEvidence int

const (
	evidenceUndefined escapeEvidence = iota
	evidenceFalse
	evidenceTrue
)

type chainWalk struct {
	context *model.SecurityRuleContext
	seen    map[*ast.Node]bool
}

// singleReturned is the `{ mapper, returned }` singleReturnedExpression returns.
type singleReturned struct {
	mapper   *ast.Node
	returned *ast.Node
}

func singleReturnedExpression(callback *ast.Node) *singleReturned {
	mapper := unwrap(callback)
	if mapper == nil || (!ast.IsArrowFunction(mapper) && !ast.IsFunctionExpression(mapper)) {
		return nil
	}
	if ast.HasSyntacticModifier(mapper, ast.ModifierFlagsAsync) {
		return nil
	}
	if ast.IsFunctionExpression(mapper) && mapper.AsFunctionExpression().AsteriskToken != nil {
		return nil
	}
	body := tsx.Unreparse(mapper.Body())
	var returned *ast.Node
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			returned = tsx.Unreparse(statements[0].Expression())
		}
	} else {
		returned = body
	}
	if returned == nil {
		return nil
	}
	value := unwrap(returned)
	if value == nil {
		return nil
	}
	return &singleReturned{mapper: mapper, returned: value}
}

// The first parameter of a map callback, when nothing can rebind it or change what it holds. Extra plain
// parameters (index, array) cannot change the returned element.
func plainMapElement(mapper *ast.Node) *ast.Node {
	parameters := tsx.Parameters(mapper)
	element := at(parameters, 0)
	if element == nil {
		return nil
	}
	for _, parameter := range parameters {
		if !isPlainParameter(parameter) {
			return nil
		}
	}
	return element
}

func isElementReference(node *ast.Node, element *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if declaration == element {
			return true
		}
	}
	return false
}

func returnsUnchangedElement(callback *ast.Node, context *model.SecurityRuleContext) bool {
	result := singleReturnedExpression(callback)
	if result == nil {
		return false
	}
	element := plainMapElement(result.mapper)
	return element != nil && isElementReference(result.returned, element, context)
}

// Whether a call chain starts from the callback element, such as `line.trim().replaceAll('\', ...)`.
func startsFromElement(expression *ast.Node, element *ast.Node, context *model.SecurityRuleContext) bool {
	current := unwrap(expression)
	for ast.IsCallExpression(current) {
		var input *ast.Node
		if method := methodName(current); method != nil {
			input = method.receiver
		}
		if input == nil && ast.IsIdentifier(unwrap(expressionOf(current))) {
			input = at(astkit.Arguments(current), 0)
		}
		if input == nil {
			return false
		}
		current = unwrap(input)
	}
	return isElementReference(current, element, context)
}

// A map callback that returns a call chain on its element escapes backslashes when that chain does.
func mapperEscapes(callback *ast.Node, walk *chainWalk, next func(part *ast.Node) escapeEvidence) bool {
	result := singleReturnedExpression(callback)
	if result == nil {
		return false
	}
	element := plainMapElement(result.mapper)
	return element != nil &&
		ast.IsCallExpression(result.returned) &&
		startsFromElement(result.returned, element, walk.context) &&
		next(result.returned) == evidenceTrue
}

func returnsBackslashFreeLiteral(callback *ast.Node, context *model.SecurityRuleContext) bool {
	result := singleReturnedExpression(callback)
	if result == nil {
		return false
	}
	value := constantValue(result.returned, context)
	return (ast.IsStringLiteralLike(value) && !strings.ContainsRune(value.Text(), BACKSLASH)) ||
		ast.IsNumericLiteral(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

// A call into project code is opaque and counts as escaped; a library call passes on its input.
func escapedByCall(call *ast.Node, walk *chainWalk, next func(part *ast.Node) escapeEvidence) escapeEvidence {
	if escapesBackslash(call, walk.context) {
		return evidenceTrue
	}
	callee := unwrap(expressionOf(call))
	method := methodName(call)
	var nameNode *ast.Node
	if ast.IsIdentifier(callee) {
		nameNode = callee
	} else if method != nil {
		nameNode = method.nameNode
	}
	if nameNode == nil || !exposurefrontend.DeclaredInDefaultLibrary(nameNode, walk.context) {
		return evidenceTrue
	}
	arguments := astkit.Arguments(call)
	if method != nil && method.name == "map" && collections.IsStandardArrayCall(call, walk.context.Checker) {
		if returnsBackslashFreeLiteral(at(arguments, 0), walk.context) {
			return evidenceTrue
		}
		if mapperEscapes(at(arguments, 0), walk, next) {
			return evidenceTrue
		}
		keepsElement := returnsUnchangedElement(at(arguments, 0), walk.context) || returnsKeptElement(at(arguments, 0), walk.context)
		if !keepsElement {
			return evidenceFalse
		}
	}
	if ast.IsIdentifier(callee) && BACKSLASH_FREE_RESULTS[callee.Text()] {
		return evidenceTrue
	}
	var input *ast.Node
	if ast.IsIdentifier(callee) {
		input = at(arguments, 0)
	} else if method != nil {
		input = method.receiver
	}
	if input == nil {
		return evidenceFalse
	}
	return next(input)
}

func priorBindingValue(variable *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(variable)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]

	list := parentOf(declaration)
	isVariable := ast.IsVariableDeclaration(declaration) && list != nil && ast.IsVariableDeclarationList(list)
	if isVariable && list.Flags&ast.NodeFlagsConst != 0 {
		return initializerOfDeclaration(declaration)
	}

	statement := variable
	block := parentOf(statement)
	for block != nil && !ast.IsBlock(block) && !ast.IsSourceFile(block) {
		if ast.IsFunctionLike(block) {
			return nil
		}
		statement = block
		block = parentOf(block)
	}
	if block == nil {
		return nil
	}
	readContainer := statement
	if ast.IsIfStatement(statement) && variable.End() <= statement.Expression().End() {
		readContainer = tsx.Unreparse(statement.Expression())
	}
	reads := readContainer
	if ownAssignment := simpleAssignment(readContainer); ownAssignment != nil && ast.IsIdentifier(unwrap(ownAssignment.AsBinaryExpression().Left)) {
		reads = tsx.Unreparse(ownAssignment.AsBinaryExpression().Right)
	}
	if hasWriteBeforeRead(reads, variable, symbol, context) {
		return nil
	}
	return enclosingBindingValue(block, statement, symbol, context)
}

// Comma operands evaluate in order. Other expression shapes retain the conservative write check.
func hasWriteBeforeRead(reads *ast.Node, variable *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	operand := reads
	for ast.IsExpression(operand) {
		expression := unwrap(operand)
		if !ast.IsBinaryExpression(expression) || expression.AsBinaryExpression().OperatorToken.Kind != ast.KindCommaToken {
			break
		}
		binary := expression.AsBinaryExpression()
		if variable.End() <= binary.Left.End() {
			operand = tsx.Unreparse(binary.Left)
			continue
		}
		if taintpath.IsReassigned(binary.Left, symbol, context.Checker, false, nil) {
			return true
		}
		operand = tsx.Unreparse(binary.Right)
	}
	return taintpath.IsReassigned(operand, symbol, context.Checker, false, nil)
}

func simpleAssignment(node *ast.Node) *ast.Node {
	candidate := node
	if ast.IsExpressionStatement(node) {
		candidate = tsx.Unreparse(node.Expression())
	}
	if !ast.IsExpression(candidate) {
		return nil
	}
	expression := unwrap(candidate)
	if ast.IsBinaryExpression(expression) && expression.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return expression
	}
	return nil
}

func assignedBindingValue(node *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) *ast.Node {
	assignment := simpleAssignment(node)
	if assignment == nil {
		return nil
	}
	target := unwrap(assignment.AsBinaryExpression().Left)
	if ast.IsIdentifier(target) && context.Checker.GetSymbolAtLocation(target) == symbol {
		return tsx.Unreparse(assignment.AsBinaryExpression().Right)
	}
	return nil
}

func enclosingBindingValue(startingBlock *ast.Node, use *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) *ast.Node {
	block := startingBlock
	statement := use
	for {
		value := previousAssignment(tsx.Statements(block), statement, context, symbol)
		if value.found {
			return value.node
		}
		if ast.IsSourceFile(block) {
			return nil
		}

		owner := parentOf(block)
		// A standalone block and a selected if branch enter once with the preceding value.
		// The condition itself runs before the branch. Loops and other control flow need a separate proof.
		if ast.IsIfStatement(owner) {
			condition := tsx.Unreparse(owner.Expression())
			if assigned := assignedBindingValue(condition, symbol, context); assigned != nil {
				return assigned
			}
			if taintpath.IsReassigned(condition, symbol, context.Checker, false, nil) {
				return nil
			}
			statement = owner
		} else {
			statement = block
		}

		outer := parentOf(statement)
		if !ast.IsBlock(outer) && !ast.IsSourceFile(outer) {
			return nil
		}
		block = outer
	}
}

// previousResult is `Expression | false | undefined` of previousAssignment: found is false for undefined (keep
// searching outward); a found result with a nil node is `false` (no value), otherwise the expression.
type previousResult struct {
	node  *ast.Node
	found bool
}

// declaredAssignment is what the statement leaves the symbol holding; declared is false where the statement is not the
// variable statement that declares it.
func declaredAssignment(statement *ast.Node, declaration *ast.Node, context *model.SecurityRuleContext, symbol *ast.Symbol) (result previousResult, declared bool) {
	if !ast.IsVariableStatement(statement) {
		return previousResult{}, false
	}
	bindings := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	bindingIndex := slices.Index(bindings, declaration)
	if bindingIndex == -1 {
		return previousResult{}, false
	}
	// Declarators run left to right, so a later one can replace the initializer's result.
	for _, binding := range bindings[bindingIndex+1:] {
		if taintpath.IsReassigned(binding, symbol, context.Checker, false, nil) {
			return previousResult{found: true}, true
		}
	}
	return previousResult{node: initializerOfDeclaration(bindings[bindingIndex]), found: true}, true
}

func previousAssignment(statements []*ast.Node, use *ast.Node, context *model.SecurityRuleContext, symbol *ast.Symbol) previousResult {
	var declaration *ast.Node
	if len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	useIndex := -1
	for index, statement := range statements {
		if statement == use {
			useIndex = index
			break
		}
	}
	for index := useIndex - 1; index >= 0; index-- {
		statement := statements[index]
		if assigned := assignedBindingValue(statement, symbol, context); assigned != nil {
			return previousResult{node: assigned, found: true}
		}

		if result, declared := declaredAssignment(statement, declaration, context, symbol); declared {
			return result
		}
		if onlyKeepsBackslashes(statement, symbol, context) {
			continue
		}
		if taintpath.IsReassigned(statement, symbol, context.Checker, false, nil) {
			return previousResult{found: true}
		}
	}
	return previousResult{}
}

// Follow the current string value through its call chain and direct local binding writes.
func escapedInChain(expression *ast.Node, walk *chainWalk, depth int) escapeEvidence {
	value := unwrap(expression)
	if depth > MAX_DEPTH {
		return evidenceUndefined
	}
	next := func(part *ast.Node) escapeEvidence { return escapedInChain(part, walk, depth+1) }
	if ast.IsCallExpression(value) {
		return escapedByCall(value, walk, next)
	}
	if !ast.IsIdentifier(value) || walk.seen[value] {
		return evidenceFalse
	}
	walk.seen[value] = true
	previous := priorBindingValue(value, walk.context)
	if previous == nil {
		return evidenceFalse
	}
	return next(previous)
}

func firstOnlyMessage(patternText string) string {
	return "This `replace(" + patternText + ", ...)` escapes only the first match and leaves every later one unescaped (incomplete escaping). Use `replaceAll` or a regex with the `g` flag."
}

func unescapedBackslashMessage(character string) string {
	return "This escapes `" + character + "` with a backslash but leaves backslashes unescaped (incomplete escaping). Escape backslashes first with `.replaceAll('\\\\', '\\\\\\\\')`, or use the format's own escaping function."
}

// The delimiter a backslash escape covers: `|` for `replaceAll('|', '\\|')` and for
// `replace(/["|]/g, '\\$&')`. ok is false where the TypeScript returns undefined.
func backslashEscapedCharacter(pattern *escapePattern, replacement string) (string, bool) {
	if pattern.characters.Has("\\") || pattern.characters.Has("\n") {
		return "", false
	}
	if pattern.characters.Len() == 1 {
		character := pattern.characters.Values()[0]
		if isBackslashFor(character, strings.ReplaceAll(replacement, "$&", character)) {
			return character, true
		}
		return "", false
	}
	if replacement != "\\$&" {
		return "", false
	}
	for _, character := range pattern.characters.Values() {
		if ESCAPE_RELEVANT[character] {
			return character, true
		}
	}
	return "", false
}

// CheckEscapeReplace expects node to be a CallExpression.
func CheckEscapeReplace(call *ast.Node, context *model.SecurityRuleContext) {
	method := methodName(call)
	arguments := astkit.Arguments(call)
	if method == nil || !REPLACE_METHODS[method.name] || len(arguments) != 2 {
		return
	}
	patternArgument, replacementArgument := arguments[0], arguments[1]
	replacementNode := constantValue(replacementArgument, context)
	if !ast.IsStringLiteralLike(replacementNode) {
		return
	}
	pattern := patternOf(patternArgument, context)
	if pattern == nil || !isStringMethod(method.nameNode, context) {
		return
	}
	replacement := replacementNode.Text()
	replacesAll := method.name == "replaceAll" || pattern.global
	if !replacesAll {
		if pattern.characters.Len() != 1 {
			return
		}
		character := pattern.characters.Values()[0]
		if ESCAPE_RELEVANT[character] && isEscapedForm(character, replacement) {
			context.Report(method.nameNode, escapeReplaceRuleId, firstOnlyMessage(context.NodeText(patternArgument)), "", nil)
		}
		return
	}
	character, found := backslashEscapedCharacter(pattern, replacement)
	if !found || !ESCAPE_RELEVANT[character] {
		return
	}
	if consumedByComparisonOrJson(call, context) {
		return
	}
	walk := &chainWalk{context: context, seen: map[*ast.Node]bool{}}
	if escapedInChain(method.receiver, walk, 0) != evidenceFalse {
		return
	}
	context.Report(method.nameNode, escapeReplaceRuleId, unescapedBackslashMessage(character), "", nil)
}

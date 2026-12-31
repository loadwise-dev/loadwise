package seccore

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	requestnode "github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A wildcard, negated class, whitespace, broad escape (\S, \x, \u, \p), quote or semicolon could
// let SQL syntax through.
var (
	openAlphabet       = jsre.MustCompile("[.'\"`;\\s]|\\[\\^|\\\\[SWDsbxupPtnrvfc0-7]", "")
	escapedPunctuation = jsre.MustCompile(`\\[\\^$.*+?()[\]{}|/-]`, "g")
	// A Unicode intersection: an entire identifier made of two simple, unescaped ranges.
	unicodeIntersection = jsre.MustCompile(`^\^\[\[([^\\[\]^]-[^\\[\]^])\]&&\[([^\\[\]^]-[^\\[\]^])\]\][+*]?\$$`, "")
	pgPackageDirectory  = jsre.MustCompile(`(?:^|\/)node_modules\/(?:@types\/)?pg(?:\/|$)`, "")
)

// readOnlyTableCache is the module-level WeakMap of the TS, keyed by declaration; a declaration belongs to one program.
var readOnlyTableCache = rule.NewKey[map[*ast.Node]bool]("seccore.readOnlyTable")

// The characters openAlphabet rejects, which a class range such as `[!-~]` covers without writing.
var (
	openCharacters = []string{".", "'", "\"", "`", ";", " ", "\t", "\n", "\v", "\f", "\r"}
	sqlCharacters  = append(append([]string{}, openCharacters...), "-", "/", "*", "$", "(", ")", ",", "=")
)

// StaticAccess is the `{ root, path }` of staticAccessPath: an identifier root and its constant property path.
type StaticAccess struct {
	Root *ast.Node
	Path []string
}

// skipParentheses is ts.skipParentheses(node) as TypeScript sees the tree: the casts typescript-go synthesizes from
// JSDoc in JavaScript files are not there.
func skipParentheses(node *ast.Node) *ast.Node {
	for node != nil && (node.Kind == ast.KindParenthesizedExpression || tsx.IsReparsedCast(node)) {
		node = node.Expression()
	}
	return node
}

// OperandsOf ports operandsOf(query).
func OperandsOf(query *ast.Node) []*ast.Node {
	value := callsyntax.SkipOuterExpressions(query)
	if value.Kind == ast.KindTemplateExpression {
		operands := []*ast.Node{}
		for _, span := range value.AsTemplateExpression().TemplateSpans.Nodes {
			operands = append(operands, OperandsOf(span.AsTemplateSpan().Expression)...)
		}
		return operands
	}
	if value.Kind == ast.KindBinaryExpression && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := value.AsBinaryExpression()
		return append(OperandsOf(binary.Left), OperandsOf(binary.Right)...)
	}
	return []*ast.Node{value}
}

// utf16Units is the UTF-16 code units of a string, the characters JavaScript indexes.
func utf16Units(text string) []uint16 {
	return utf16.Encode([]rune(text))
}

func hasTopLevelAlternation(source string) bool {
	units := utf16Units(source)
	depth := 0
	inClass := false
	for index := 0; index < len(units); index++ {
		char := units[index]
		if char == '\\' {
			index++
		} else if inClass {
			inClass = char != ']'
		} else if char == '[' {
			inClass = true
		} else if char == '(' {
			depth++
		} else if char == ')' {
			depth--
		} else if char == '|' && depth == 0 {
			return true
		}
	}
	return false
}

// codePointAtStart is `char.codePointAt(0) ?? 0`.
func codePointAtStart(text string) rune {
	if text == "" {
		return 0
	}
	character, _ := utf8.DecodeRuneInString(text)
	return character
}

func spansOpenCharacter(first rune, last rune, forbidden []string) bool {
	low := first
	high := last
	for _, char := range forbidden {
		code := codePointAtStart(char)
		if code >= low && code <= high {
			return true
		}
	}
	return false
}

// forbiddenIncludes is `forbidden.includes(literal)` for a literal that is one UTF-16 code unit.
func forbiddenIncludes(forbidden []string, literal uint16) bool {
	for _, char := range forbidden {
		if units := utf16Units(char); len(units) == 1 && units[0] == literal {
			return true
		}
	}
	return false
}

// The literal character an escape inside a class stands for; `\d` and other letter escapes are sets. -1 is
// undefined.
func escapedLiteral(char int) int {
	if char >= 0 && !(char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9') {
		return char
	}
	return -1
}

// A range inside a character class whose span includes a quote, semicolon, dot or whitespace.
func hasOpenRange(source string, forbidden []string) bool {
	units := utf16Units(source)
	unitAt := func(index int) int {
		if index >= 0 && index < len(units) {
			return int(units[index])
		}
		return -1
	}
	inClass := false
	// previous, rangeStart and the literal are one UTF-16 unit each; -1 stands for undefined.
	previous := -1
	rangeStart := -1
	for index := 0; index < len(units); index++ {
		char := int(units[index])
		if !inClass {
			if char == '\\' {
				index++
			}
			inClass = char == '['
			previous = -1
			continue
		}
		if char == ']' {
			inClass = false
			continue
		}
		if char == '-' && previous != -1 && rangeStart == -1 && unitAt(index+1) != ']' {
			rangeStart = previous
			continue
		}
		literal := char
		if char == '\\' {
			index++
			literal = escapedLiteral(unitAt(index))
		}
		if literal != -1 && forbiddenIncludes(forbidden, uint16(literal)) {
			return true
		}
		if rangeStart != -1 && literal != -1 && spansOpenCharacter(rune(rangeStart), rune(literal), forbidden) {
			return true
		}
		if rangeStart == -1 {
			previous = literal
		} else {
			previous = -1
		}
		rangeStart = -1
	}
	return false
}

// An expression, or the initializer of the `const` it names. Nil is undefined.
func constantValue(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := callsyntax.SkipOuterExpressions(node)
	if value.Kind != ast.KindIdentifier {
		return value
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	isConstant := declaration != nil && declaration.Kind == ast.KindVariableDeclaration &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0
	if isConstant && declaration.Initializer() != nil {
		return callsyntax.SkipOuterExpressions(declaration.Initializer())
	}
	return nil
}

// IsClosedAnchoredRegex ports isClosedAnchoredRegex(node, checker, forbidden); a nil forbidden is the TS default
// (openCharacters).
func IsClosedAnchoredRegex(node *ast.Node, checker *checker.Checker, forbidden []string) bool {
	if forbidden == nil {
		forbidden = openCharacters
	}
	value := constantValue(node, checker)
	if value == nil || !ast.IsRegularExpressionLiteral(value) {
		return false
	}
	literal := value.Text()
	lastSlash := strings.LastIndex(literal, "/")
	flags := literal[lastSlash+1:]
	// The delimiters are ASCII, so byte offsets give literal.slice(1, literal.lastIndexOf('/')).
	source := literal[1:max(1, lastSlash)]
	if strings.Contains(flags, "m") || !strings.HasPrefix(source, "^") || !strings.HasSuffix(source, "$") ||
		strings.HasSuffix(source, "\\$") {
		return false
	}
	// A Unicode intersection is a subset of either operand. Restrict this shortcut to an
	// entire identifier made of two simple, unescaped ranges, never a union or complement.
	if strings.Contains(flags, "v") {
		if intersection := unicodeIntersection.Exec(source); intersection != nil && isBasicMultilingualPlane(intersection.Groups[1], intersection.Groups[2]) {
			return anyRangeClosed(intersection.Groups[1:], forbidden)
		}
	}
	return !hasTopLevelAlternation(source) &&
		!hasOpenRange(source, forbidden) &&
		!openAlphabet.Test(escapedPunctuation.Replace(source, func(match *jsre.Match) string { return "" }))
}

// anyRangeClosed reports whether one of the ranges, each written as `a-z`, holds no forbidden character.
func anyRangeClosed(ranges []string, forbidden []string) bool {
	for _, group := range ranges {
		characters := []rune(group)
		if !spansOpenCharacter(characters[0], characters[2], forbidden) {
			return true
		}
	}
	return false
}

// isBasicMultilingualPlane is true when every character of the texts is one UTF-16 unit. The pattern is matched on
// code units in JavaScript, so a match that holds a surrogate pair does not exist there.
func isBasicMultilingualPlane(texts ...string) bool {
	for _, text := range texts {
		for _, character := range text {
			if character > 0xffff {
				return false
			}
		}
	}
	return true
}

// LiteralListValues ports literalListValues: a literal array or Set, inline or in a const that is never modified. Nil
// is undefined.
func LiteralListValues(node *ast.Node, checker *checker.Checker) []string {
	receiver := callsyntax.SkipOuterExpressions(node)
	value := receiver
	if receiver.Kind == ast.KindIdentifier {
		value = taint.UnmodifiedListInitializer(receiver, checker)
	}
	if value != nil && value.Kind == ast.KindNewExpression && coresyntaxast.IsUnshadowedGlobal(value.Expression(), "Set", checker) {
		arguments := tsx.Arguments(value)
		if len(arguments) > 0 {
			value = callsyntax.SkipOuterExpressions(arguments[0])
		} else {
			value = nil
		}
	}
	if value == nil || value.Kind != ast.KindArrayLiteralExpression || len(value.Elements()) == 0 {
		return nil
	}
	items := []string{}
	for _, element := range value.Elements() {
		if !ast.IsStringLiteralLike(element) {
			return nil
		}
		items = append(items, element.Text())
	}
	return items
}

// IsLiteralList ports isLiteralList.
func IsLiteralList(node *ast.Node, checker *checker.Checker) bool {
	return LiteralListValues(node, checker) != nil
}

// isConstVariableDeclaration is `ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const`.
func isConstVariableDeclaration(declaration *ast.Node) bool {
	return declaration != nil && declaration.Kind == ast.KindVariableDeclaration && declaration.Parent.Flags&ast.NodeFlagsConst != 0
}

// A value the checker resolves to a string without trusting a type assertion on the way: `as string`
// on request data proves nothing, while `text.split(',').join(' ')` or a helper returning
// `String(value)` does.
func isProvenString(node *ast.Node, typeChecker *checker.Checker) bool {
	value := skipParentheses(node)
	seen := map[*ast.Node]bool{}
	for value.Kind == ast.KindIdentifier && !seen[value] {
		seen[value] = true
		declaration := astkit.ValueDeclaration(value, typeChecker)
		if !isConstVariableDeclaration(declaration) {
			break
		}
		if declaration.Initializer() == nil {
			return false
		}
		value = skipParentheses(declaration.Initializer())
	}
	if value.Kind == ast.KindAsExpression || value.Kind == ast.KindTypeAssertionExpression || value.Kind == ast.KindNonNullExpression {
		return false
	}
	valueType := typeChecker.GetTypeAtLocation(node)
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if member.Flags()&checker.TypeFlagsStringLike == 0 {
			return false
		}
	}
	return true
}

func isLookupFallback(node *ast.Node) bool {
	value := callsyntax.SkipOuterExpressions(node)
	if value.Kind != ast.KindBinaryExpression || !ast.IsStringLiteralLike(callsyntax.SkipOuterExpressions(value.AsBinaryExpression().Right)) {
		return false
	}
	operator := value.AsBinaryExpression().OperatorToken.Kind
	return operator == ast.KindQuestionQuestionToken || operator == ast.KindBarBarToken
}

// Every reference reads a member of the table; an assignment, `delete` or escape could add a key.
func isReadOnlyTable(table *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	cache := readOnlyTableCache.InChecker(typeChecker, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	if cached, ok := cache[declaration]; ok {
		return cached
	}
	readOnly := !isExported(declaration) && !tableEscapes(table, declaration, typeChecker)
	cache[declaration] = readOnly
	return readOnly
}

func isExported(declaration *ast.Node) bool {
	statement := declaration.Parent.Parent
	if statement.Kind != ast.KindVariableStatement || statement.Modifiers() == nil {
		return false
	}
	for _, modifier := range statement.Modifiers().Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

func tableEscapes(table *ast.Node, declaration *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(table)
	var escapes func(node *ast.Node) bool
	escapes = func(node *ast.Node) bool {
		// `export { T }` and `{ T }` resolve to an alias or property symbol, so they are matched by name.
		if node.Kind == ast.KindIdentifier && node.Text() == table.Text() &&
			(node.Parent.Kind == ast.KindExportSpecifier || node.Parent.Kind == ast.KindShorthandPropertyAssignment) {
			return true
		}
		if node.Kind == ast.KindIdentifier && node != declaration.Name() && typeChecker.GetSymbolAtLocation(node) == symbol {
			access := tsx.Parent(node)
			if !(access.Kind == ast.KindElementAccessExpression || access.Kind == ast.KindPropertyAccessExpression) ||
				tsx.Unreparse(access.Expression()) != node {
				return true
			}
			// Covers `T[k] = v`, `(T[k]) = v`, `T[k]! = v`, `[T[k]] = [v]`, `for (T[k] of xs)` and `T[k]++`.
			if ast.IsAssignmentTarget(access) {
				return true
			}
			use := tsx.Parent(access)
			for use.Kind == ast.KindParenthesizedExpression || use.Kind == ast.KindNonNullExpression {
				use = tsx.Parent(use)
			}
			if use.Kind == ast.KindDeleteExpression {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, escapes)
	}
	return escapes(ast.GetSourceFileOfNode(declaration).AsNode())
}

// `SORT_COLUMNS[sort] ?? 'created_at'`, directly or through a const: a lookup in a file-local const
// object whose values are all string literals and that is never written. Any key yields one of
// those strings, `undefined`, or an inherited built-in such as `constructor` whose text no request
// chooses.
func IsFixedMapLookup(node *ast.Node, checker *checker.Checker) bool {
	value := constantValue(node, checker)
	if value != nil && isLookupFallback(value) && value.Kind == ast.KindBinaryExpression {
		value = callsyntax.SkipOuterExpressions(value.AsBinaryExpression().Left)
	}
	if value == nil || value.Kind != ast.KindElementAccessExpression {
		return false
	}
	table := callsyntax.SkipOuterExpressions(value.Expression())
	if table.Kind != ast.KindIdentifier {
		return false
	}
	declaration := astkit.ValueDeclaration(table, checker)
	if !isConstVariableDeclaration(declaration) {
		return false
	}
	var object *ast.Node
	if declaration.Initializer() != nil {
		object = callsyntax.SkipOuterExpressions(declaration.Initializer())
	}
	if object == nil || object.Kind != ast.KindObjectLiteralExpression || len(object.Properties()) == 0 {
		return false
	}
	for _, property := range object.Properties() {
		if property.Kind != ast.KindPropertyAssignment || !ast.IsStringLiteralLike(callsyntax.SkipOuterExpressions(property.Initializer())) {
			return false
		}
	}
	return isReadOnlyTable(table, declaration, checker)
}

// A parameter declared as a string literal or a union of them: `table: 'orders' | 'users'`. Only a
// declared parameter type counts: an inferred literal type, such as an `as const` field, says
// nothing once the object escapes. A decorated parameter, such as NestJS `@Query('sort')`, is filled
// from the request without checking its type, and a reassigned one may no longer hold the union.
func isStringLiteralUnionParameter(node *ast.Node, typeChecker *checker.Checker) bool {
	value := callsyntax.SkipOuterExpressions(node)
	var declaration *ast.Node
	if value.Kind == ast.KindIdentifier {
		declaration = astkit.ValueDeclaration(value, typeChecker)
	}
	if declaration == nil || declaration.Kind != ast.KindParameter || tsx.DeclaredType(declaration) == nil {
		return false
	}
	if len(declaration.Decorators()) > 0 {
		return false
	}
	if value.Kind == ast.KindIdentifier && isReassigned(declaration.Parent, declaration, value.Text(), typeChecker) {
		return false
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if member.Flags()&checker.TypeFlagsStringLiteral == 0 {
			return false
		}
	}
	return true
}

// StringConversionOperand: `String(value)` of a value already proven to be a string is that value. Nil is undefined.
func StringConversionOperand(node *ast.Node, checker *checker.Checker) *ast.Node {
	call := callsyntax.SkipOuterExpressions(node)
	if call.Kind != ast.KindCallExpression || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	operand := tsx.Unreparse(tsx.Arguments(call)[0])
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if coresyntaxast.IsUnshadowedGlobal(callee, "String", checker) && isProvenString(operand, checker) {
		return operand
	}
	return nil
}

// StaticAccessPath ports staticAccessPath: nil for TS undefined.
func StaticAccessPath(node *ast.Node) *StaticAccess {
	reversed := []string{}
	current := callsyntax.SkipOuterExpressions(node)
	for current.Kind == ast.KindPropertyAccessExpression || current.Kind == ast.KindElementAccessExpression {
		if current.Kind == ast.KindPropertyAccessExpression {
			reversed = append(reversed, current.Name().Text())
		} else {
			key := callsyntax.SkipOuterExpressions(current.AsElementAccessExpression().ArgumentExpression)
			if !ast.IsStringLiteralLike(key) {
				return nil
			}
			reversed = append(reversed, key.Text())
		}
		current = callsyntax.SkipOuterExpressions(current.Expression())
	}
	if current.Kind != ast.KindIdentifier {
		return nil
	}
	path := make([]string, len(reversed))
	for index, segment := range reversed {
		path[len(reversed)-1-index] = segment
	}
	return &StaticAccess{Root: current, Path: path}
}

// isNamed: `name` is a string, or the identifier node nameNode (non-nil) in TS.
func isNamed(node *ast.Node, name string, nameNode *ast.Node, typeChecker *checker.Checker) bool {
	operand := StringConversionOperand(node, typeChecker)
	if operand == nil {
		operand = node
	}
	value := callsyntax.SkipOuterExpressions(operand)
	access := StaticAccessPath(value)
	if access == nil {
		return false
	}
	if nameNode != nil {
		symbol := typeChecker.GetSymbolAtLocation(nameNode)
		return len(access.Path) == 0 && symbol != nil && typeChecker.GetSymbolAtLocation(access.Root) == symbol
	}
	text := access.Root.Text()
	if len(access.Path) > 0 {
		text = access.Root.Text() + "." + strings.Join(access.Path, ".")
	}
	return text == name
}

// IsValidation ports isValidation(condition, name, checker); name is a string or an identifier node in TS, so both
// are accepted: nameNode is used when non-nil, otherwise name. `/^[a-z_]+$/.test(name)`, `ALLOWED.includes(name)` or
// `ALLOWED.has(name)` with a literal list.
func IsValidation(condition *ast.Node, name string, nameNode *ast.Node, checker *checker.Checker) bool {
	call := callsyntax.SkipOuterExpressions(condition)
	if call.Kind != ast.KindCallExpression {
		return false
	}
	access := tsx.Unreparse(call.Expression())
	if access.Kind != ast.KindPropertyAccessExpression {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) != 1 || !isNamed(tsx.Unreparse(arguments[0]), name, nameNode, checker) {
		return false
	}
	method := access.Name().Text()
	receiver := access.Expression()
	if method == "test" {
		return IsClosedAnchoredRegex(receiver, checker, sqlCharacters)
	}
	return (method == "includes" || method == "has") && IsLiteralList(receiver, checker)
}

// `!valid(name)` among the `||` operands: when the whole condition is false every operand is false.
func rejectsInvalid(condition *ast.Node, name *ast.Node, typeChecker *checker.Checker) bool {
	value := callsyntax.SkipOuterExpressions(condition)
	if value.Kind == ast.KindBinaryExpression && value.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken {
		binary := value.AsBinaryExpression()
		return rejectsInvalid(binary.Left, name, typeChecker) || rejectsInvalid(binary.Right, name, typeChecker)
	}
	return value.Kind == ast.KindPrefixUnaryExpression &&
		value.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		IsValidation(value.AsPrefixUnaryExpression().Operand, "", name, typeChecker)
}

// `&&` operands: when the whole condition is true every operand is true.
func confirmsValid(condition *ast.Node, name *ast.Node, typeChecker *checker.Checker) bool {
	value := callsyntax.SkipOuterExpressions(condition)
	if value.Kind == ast.KindBinaryExpression && value.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		binary := value.AsBinaryExpression()
		return confirmsValid(binary.Left, name, typeChecker) || confirmsValid(binary.Right, name, typeChecker)
	}
	return IsValidation(value, "", name, typeChecker)
}

func exits(statement *ast.Node) bool {
	if statement.Kind == ast.KindReturnStatement || statement.Kind == ast.KindThrowStatement {
		return true
	}
	if statement.Kind != ast.KindBlock {
		return false
	}
	statements := tsx.Statements(statement)
	return len(statements) > 0 && exits(statements[len(statements)-1])
}

func isReassigned(scope *ast.Node, declaration *ast.Node, name string, typeChecker *checker.Checker) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Kind == ast.KindIdentifier && node.Text() == name && ast.IsAssignmentTarget(node) {
			if symbol := sharedmisc.SymbolOf(node, typeChecker); symbol != nil && symbol.ValueDeclaration == declaration {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

func precedingGuard(statements []*ast.Node, child *ast.Node, name *ast.Node, typeChecker *checker.Checker) bool {
	// statements.slice(0, statements.indexOf(child)): a missing child (-1) drops only the last statement.
	end := -1
	for index, statement := range statements {
		if statement == child {
			end = index
			break
		}
	}
	if end < 0 {
		end = max(0, len(statements)+end)
	}
	for _, statement := range statements[:end] {
		if statement.Kind != ast.KindIfStatement {
			continue
		}
		ifStatement := statement.AsIfStatement()
		if ifStatement.ElseStatement == nil && exits(ifStatement.ThenStatement) && rejectsInvalid(ifStatement.Expression, name, typeChecker) {
			return true
		}
	}
	return false
}

// IsValidatedIdentifier ports isValidatedIdentifier(identifier, call, checker): the query runs only after `name`
// passed a regex or allowlist check, and the name is not rewritten.
func IsValidatedIdentifier(identifier *ast.Node, call *ast.Node, checker *checker.Checker) bool {
	declaration := astkit.ValueDeclaration(identifier, checker)
	if declaration == nil {
		return false
	}
	isParameter := declaration.Kind == ast.KindParameter && declaration.Name().Kind == ast.KindIdentifier
	isConstant := declaration.Kind == ast.KindVariableDeclaration && declaration.Parent.Flags&ast.NodeFlagsConst != 0
	if !isParameter && !isConstant {
		return false
	}
	name := identifier.Text()
	function := tsx.FindAncestor(call, ast.IsFunctionLike)
	var body *ast.Node
	if function != nil {
		body = function.Body()
	}
	if function == nil || body == nil {
		return false
	}

	// The guard is looked for first: the rewrite check walks the whole function, and most values have
	// no guard.
	child := call
	for parent := tsx.Parent(call); parent != nil && child != function; child, parent = parent, tsx.Parent(parent) {
		if parent.Kind == ast.KindIfStatement && parent.AsIfStatement().ThenStatement == child &&
			confirmsValid(parent.AsIfStatement().Expression, identifier, checker) ||
			parent.Kind == ast.KindBlock && precedingGuard(tsx.Statements(parent), child, identifier, checker) {
			return !isReassigned(body, declaration, name, checker)
		}
	}
	return false
}

func resolveAliasedSymbol(symbol *ast.Symbol, typeChecker *checker.Checker) *ast.Symbol {
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
}

func isPgSourceDeclaration(node *ast.Node) bool {
	file := system.NormalizeSlashes(ast.GetSourceFileOfNode(node).FileName())
	return pgPackageDirectory.Test(file)
}

// declaresPgSource is `symbol?.declarations?.some(isPgSourceDeclaration)`.
func declaresPgSource(symbol *ast.Symbol) bool {
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if isPgSourceDeclaration(declaration) {
			return true
		}
	}
	return false
}

// importedFrom returns nil when the node is not imported.
func importedFrom(node *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	return securitybindings.ImportedFrom(node, typeChecker)
}

func isPgReceiver(expression *ast.Node, typeChecker *checker.Checker) bool {
	receiver := callsyntax.SkipOuterExpressions(expression)
	if receiver.Kind != ast.KindIdentifier {
		return false
	}
	binding := importedFrom(receiver, typeChecker)
	if binding != nil && binding.Module == "pg" {
		return binding.Exported == nil || *binding.Exported == "" || *binding.Exported == "default" || *binding.Exported == "*"
	}
	// A local re-export (`export { default } from 'pg'`) still resolves to the pg package declarations.
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.Flags&ast.SymbolFlagsAlias == 0 {
		return false
	}
	return declaresPgSource(resolveAliasedSymbol(symbol, typeChecker))
}

func isPgEscapeIdentifierCall(node *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := callsyntax.SkipOuterExpressions(node)
	if value.Kind == ast.KindIdentifier {
		if depth <= 0 {
			return false
		}
		var declaration *ast.Node
		if symbol := resolveAliasedSymbol(typeChecker.GetSymbolAtLocation(value), typeChecker); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		return declaration != nil &&
			declaration.Kind == ast.KindVariableDeclaration &&
			declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
			declaration.Initializer() != nil &&
			isPgEscapeIdentifierCall(declaration.Initializer(), typeChecker, depth-1)
	}
	if value.Kind != ast.KindCallExpression || len(tsx.Arguments(value)) != 1 {
		return false
	}
	callee := callsyntax.SkipOuterExpressions(value.Expression())
	if callee.Kind == ast.KindPropertyAccessExpression {
		if callee.Name().Text() != "escapeIdentifier" {
			return false
		}
		return isPgReceiver(callee.Expression(), typeChecker) ||
			isPgClientMethod(typeChecker.GetSymbolAtLocation(callee.Name()))
	}
	if callee.Kind != ast.KindIdentifier {
		return false
	}
	target := resolveAliasedSymbol(typeChecker.GetSymbolAtLocation(callee), typeChecker)
	if target != nil && target.Name == "escapeIdentifier" && declaresPgSource(target) {
		return true
	}
	if target != nil && target.ValueDeclaration != nil &&
		target.ValueDeclaration.Kind == ast.KindVariableDeclaration &&
		target.ValueDeclaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
		target.ValueDeclaration.Initializer() != nil {
		initializer := callsyntax.SkipOuterExpressions(target.ValueDeclaration.Initializer())
		if initializer.Kind == ast.KindPropertyAccessExpression &&
			initializer.Name().Text() == "escapeIdentifier" &&
			isPgReceiver(initializer.Expression(), typeChecker) &&
			declaresPgSource(resolveAliasedSymbol(typeChecker.GetSymbolAtLocation(initializer.Name()), typeChecker)) {
			return true
		}
	}
	binding := importedFrom(callee, typeChecker)
	return binding != nil && binding.Module == "pg" && binding.Exported != nil && *binding.Exported == "escapeIdentifier"
}

// isPgClientMethod is true for the method in `client.escapeIdentifier(name)`: a client is a value, so only the class
// that declares the method names pg. An object merely typed to have pg's function can hold any function.
func isPgClientMethod(method *ast.Symbol) bool {
	return method != nil && method.ValueDeclaration != nil &&
		ast.IsClassLike(method.ValueDeclaration.Parent) && declaresPgSource(method)
}

// IsPgEscapedIdentifier is true for a value node-postgres's `escapeIdentifier` returned, directly or through consts.
func IsPgEscapedIdentifier(node *ast.Node, typeChecker *checker.Checker) bool {
	return isPgEscapeIdentifierCall(node, typeChecker, 2)
}

// IsInsideSingleQuotes is true when the literal SQL text before `target` leaves a single-quoted string open, where
// identifier escaping does not protect the value. A nil target asks about the end of the text.
func IsInsideSingleQuotes(query *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	open := false
	found := false
	countQuotes := func(text string) {
		if found {
			return
		}
		for index := 0; index < len(text); index++ {
			if text[index] == '\'' {
				open = !open
			}
		}
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		value := callsyntax.SkipOuterExpressions(node)
		if value == target {
			found = true
		} else if value.Kind == ast.KindTemplateExpression {
			template := value.AsTemplateExpression()
			countQuotes(template.Head.Text())
			for _, span := range template.TemplateSpans.Nodes {
				visit(span.AsTemplateSpan().Expression)
				countQuotes(span.AsTemplateSpan().Literal.Text())
			}
		} else if value.Kind == ast.KindBinaryExpression && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
			binary := value.AsBinaryExpression()
			visit(binary.Left)
			visit(binary.Right)
		} else {
			// A fixed const prefix resolves to text whose quotes still count.
			if fragment := requestnode.AnalyzeFragment(value, typeChecker); fragment != nil && !fragment.WithoutText {
				countQuotes(fragment.Text)
			}
		}
	}
	visit(query)
	return open
}

// AllRuntimePartsValidated ports allRuntimePartsValidated: true when every runtime part of the SQL text is an
// identifier validated before the query runs, escaped with node-postgres's `escapeIdentifier`, or satisfies an
// optional caller-provided exemption (such as a bound placeholder list); isExtraSafe may be nil.
func AllRuntimePartsValidated(query *ast.Node, call *ast.Node, checker *checker.Checker, isExtraSafe func(operand *ast.Node) bool) bool {
	unknown := []*ast.Node{}
	for _, operand := range OperandsOf(query) {
		if requestnode.AnalyzeFragment(operand, checker) == nil {
			unknown = append(unknown, operand)
		}
	}
	if len(unknown) == 0 {
		return false
	}
	for _, operand := range unknown {
		safe := (isExtraSafe != nil && isExtraSafe(operand)) ||
			(isPgEscapeIdentifierCall(operand, checker, 2) && !IsInsideSingleQuotes(query, operand, checker)) ||
			IsFixedMapLookup(operand, checker) ||
			isStringLiteralUnionParameter(operand, checker) ||
			(operand.Kind == ast.KindIdentifier && IsValidatedIdentifier(operand, call, checker))
		if !safe {
			return false
		}
	}
	return true
}

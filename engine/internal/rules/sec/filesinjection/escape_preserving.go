// Port of lib/security/injection/escape-preserving.ts.
// Transformations that cannot undo a backslash escape already applied to a string. The escape-replace
// rule uses them to keep following the escaped value across a map callback or a conditional rewrite.
package filesinjection

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/exposurefrontend"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontextunit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const BACKSLASH = '\\'

var KEEPING_METHODS = map[string]bool{"trim": true, "trimStart": true, "trimEnd": true}

// preservingReplaceMethods is REPLACE_METHODS of escape-preserving.ts.
var preservingReplaceMethods = map[string]bool{"replace": true, "replaceAll": true}

var LOOKAHEAD_PREFIXES = map[rune]bool{':': true, '=': true, '!': true}

// isAsciiAlphanumeric is ALPHANUMERIC.test(character) (/^[\da-z]$/i) for one UTF-16 unit. The i flag without the u
// flag folds only ASCII letters onto each other, so a non-ASCII unit never matches. ok is false for JavaScript's
// undefined, which the pattern rejects (it tests the text "undefined").
func isAsciiAlphanumeric(character rune, ok bool) bool {
	return ok && (character >= '0' && character <= '9' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z')
}

// isSafeEscapeLetter is SAFE_ESCAPE_LETTERS.test(escaped) (/^[dswbBnrt]$/).
func isSafeEscapeLetter(character rune) bool {
	return strings.ContainsRune("dswbBnrt", character)
}

// isEscapedPunctuation is ESCAPED_PUNCTUATION.test(escaped) (/^[^\da-z\\]$/i) for one UTF-16 unit: any unit that is
// neither an ASCII letter or digit nor a backslash. A code point beyond the BMP is one unit here (its high surrogate).
func isEscapedPunctuation(character rune) bool {
	return !isAsciiAlphanumeric(character, true) && character != BACKSLASH
}

// runeAt is `source[index]` over the code points of a regex source: ok is false where JavaScript yields undefined.
// A code point beyond the BMP stands for its two UTF-16 units; every comparison below is against an ASCII character,
// which neither unit equals, so the index shift cannot change a result.
func runeAt(source []rune, index int) (character rune, ok bool) {
	if index < 0 || index >= len(source) {
		return 0, false
	}
	return source[index], true
}

func isSafeRangeDash(source []rune, index int) bool {
	before, hasBefore := runeAt(source, index-1)
	after, hasAfter := runeAt(source, index+1)
	if hasBefore && before == '[' || hasAfter && after == ']' {
		return true
	}
	beforeBefore, hasBeforeBefore := runeAt(source, index-2)
	return isAsciiAlphanumeric(before, hasBefore) && isAsciiAlphanumeric(after, hasAfter) && !(hasBeforeBefore && beforeBefore == BACKSLASH)
}

// Regex source that never consumes a backslash: no wildcard, negated class, class escape such as `\D`,
// character-code escape, backreference or range outside letters and digits.
func regexCannotMatchBackslash(text string) bool {
	source := []rune(text)
	inClass := false
	for index := 0; index < len(source); index++ {
		character := source[index]
		if character == BACKSLASH {
			index++
			escaped, hasEscaped := runeAt(source, index)
			if !hasEscaped || !(isSafeEscapeLetter(escaped) || isEscapedPunctuation(escaped)) {
				return false
			}
		} else if inClass {
			previous, hasPrevious := runeAt(source, index-1)
			if character == ']' {
				inClass = false
			} else if character == '^' && hasPrevious && previous == '[' {
				return false
			} else if character == '-' && !isSafeRangeDash(source, index) {
				return false
			}
		} else if character == '[' {
			inClass = true
		} else if character == '.' {
			return false
		} else if character == '(' {
			next, hasNext := runeAt(source, index+1)
			prefix, hasPrefix := runeAt(source, index+2)
			if hasNext && next == '?' && !(hasPrefix && LOOKAHEAD_PREFIXES[prefix]) {
				return false
			}
		}
	}
	return !inClass
}

// splitRegexLiteral is `[text.slice(1, end), text.slice(end + 1)]` with `end = text.lastIndexOf('/')`: the source and
// the flags of a regular expression literal's text. `/` is ASCII, so byte offsets agree with UTF-16 ones.
func splitRegexLiteral(text string) (source string, flags string) {
	end := strings.LastIndex(text, "/")
	if end < 0 {
		// slice(1, -1) of a text with no `/`.
		return jsSliceUntilEnd(text, 1, len(text)-1), text
	}
	source = ""
	if end > 1 {
		source = text[1:end]
	}
	return source, text[end+1:]
}

// jsSliceUntilEnd is text.slice(start, end) for byte offsets inside the text, empty when end <= start.
func jsSliceUntilEnd(text string, start int, end int) string {
	if start >= end || start >= len(text) {
		return ""
	}
	return text[start:min(end, len(text))]
}

func patternKeepsBackslashes(pattern *ast.Node) bool {
	value := unwrap(pattern)
	if ast.IsStringLiteralLike(value) {
		return value.Text() != "" && !strings.ContainsRune(value.Text(), BACKSLASH)
	}
	if !ast.IsRegularExpressionLiteral(value) {
		return false
	}
	source, flags := splitRegexLiteral(value.Text())
	return !strings.Contains(flags, "y") && regexCannotMatchBackslash(source) && !canMatchEmpty(source, flags)
}

// An empty match can fall between the two characters of an escaped backslash pair and split it.
func canMatchEmpty(source string, flags string) bool {
	compiled, err := jsre.Compile(source, flags)
	if err != nil {
		return true
	}
	return compiled.Test("")
}

// A backslash in the replacement is only safe when it escapes the character after it; a bare or doubled one
// can pair up with the escape applied later.
func replacementAddsBareBackslash(replacement string) bool {
	// replacement.replaceAll(/\\[^\\]/g, '').includes(BACKSLASH): a backslash and the one character after it
	// (any character but a backslash) are removed, left to right.
	characters := []rune(replacement)
	for index := 0; index < len(characters); index++ {
		if characters[index] != BACKSLASH {
			continue
		}
		if index+1 < len(characters) && characters[index+1] != BACKSLASH {
			index++
			continue
		}
		return true
	}
	return false
}

func isStringMethodName(nameNode *ast.Node, context *model.SecurityRuleContext) bool {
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

func isKeepingCall(call *ast.Node, name string) bool {
	if KEEPING_METHODS[name] {
		return true
	}
	arguments := argumentsOf(call)
	if !preservingReplaceMethods[name] || len(arguments) != 2 {
		return false
	}
	replacement := unwrap(arguments[1])
	return ast.IsStringLiteralLike(replacement) &&
		!replacementAddsBareBackslash(replacement.Text()) &&
		patternKeepsBackslashes(arguments[0])
}

func sliceOfRoot(expression *ast.Node, root *ast.Symbol, argumentCount int, context *model.SecurityRuleContext) *ast.Node {
	value := unwrap(expression)
	if !ast.IsCallExpression(value) || len(argumentsOf(value)) != argumentCount {
		return nil
	}
	callee := unwrap(expressionOf(value))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "slice" {
		return nil
	}
	receiver := unwrap(expressionOf(callee))
	isRoot := ast.IsIdentifier(receiver) && context.Checker.GetSymbolAtLocation(receiver) == root
	if isRoot && isStringMethodName(callee.Name(), context) {
		return value
	}
	return nil
}

// `value.replace(...)` layers around `inner`, each one keeping backslashes.
func peelKeepingReplaces(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	current := unwrap(expression)
	for ast.IsCallExpression(current) {
		callee := unwrap(expressionOf(current))
		if !ast.IsPropertyAccessExpression(callee) || !preservingReplaceMethods[callee.Name().Text()] {
			return current
		}
		if !isKeepingCall(current, callee.Name().Text()) || !isStringMethodName(callee.Name(), context) {
			return nil
		}
		current = unwrap(expressionOf(callee))
	}
	return current
}

// `value.slice(0, k) + value.slice(k)`: the two halves together hold every character exactly once, so no
// backslash pair is split or dropped.
func isSlicePartition(binary *ast.Node, root *ast.Symbol, context *model.SecurityRuleContext) bool {
	leftCore := peelKeepingReplaces(binary.AsBinaryExpression().Left, context)
	var prefix *ast.Node
	if leftCore != nil {
		prefix = sliceOfRoot(leftCore, root, 2, context)
	}
	suffix := sliceOfRoot(binary.AsBinaryExpression().Right, root, 1, context)
	if prefix == nil || suffix == nil {
		return false
	}
	prefixArguments := argumentsOf(prefix)
	start, split := unwrap(prefixArguments[0]), unwrap(prefixArguments[1])
	suffixStart := unwrap(argumentsOf(suffix)[0])
	if !ast.IsNumericLiteral(start) || start.Text() != "0" || !ast.IsIdentifier(split) || !ast.IsIdentifier(suffixStart) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(split)
	return symbol != nil && symbol == context.Checker.GetSymbolAtLocation(suffixStart)
}

// Whether `expression` is `root` with only trimming, a slice partition, concatenated backslash-free text or
// replacements of text that is not a backslash applied to it.
func keepsBackslashes(expression *ast.Node, root *ast.Symbol, context *model.SecurityRuleContext) bool {
	value := unwrap(expression)
	if ast.IsIdentifier(value) {
		return context.Checker.GetSymbolAtLocation(value) == root
	}
	if ast.IsStringLiteralLike(value) {
		return !strings.ContainsRune(value.Text(), BACKSLASH)
	}
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindPlusToken && isSlicePartition(value, root, context) {
			return true
		}
		return binary.OperatorToken.Kind == ast.KindPlusToken &&
			keepsBackslashes(binary.Left, root, context) &&
			keepsBackslashes(binary.Right, root, context)
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := unwrap(expressionOf(value))
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	return isKeepingCall(value, callee.Name().Text()) &&
		isStringMethodName(callee.Name(), context) &&
		keepsBackslashes(expressionOf(callee), root, context)
}

// returnedExpressions lists the `return` expressions of a function body; a bare `return` is a nil entry.
func returnedExpressions(body *ast.Node) []*ast.Node {
	returned := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			returned = append(returned, tsx.Unreparse(node.Expression()))
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return returned
}

func endsWithReturn(body *ast.Node) bool {
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	return ast.IsReturnStatement(last) || ast.IsThrowStatement(last)
}

// isPlainParameter is `isPlain` of returnsKeptElement and plainMapElement.
func isPlainParameter(parameter *ast.Node) bool {
	declaration := parameter.AsParameterDeclaration()
	return ast.IsIdentifier(parameter.Name()) && declaration.DotDotDotToken == nil && initializerOfDeclaration(parameter) == nil
}

// A map callback whose every result is its element with only backslash-keeping edits.
func returnsKeptElement(callback *ast.Node, context *model.SecurityRuleContext) bool {
	var mapper *ast.Node
	if callback != nil {
		mapper = unwrap(callback)
	}
	if mapper == nil || (!ast.IsArrowFunction(mapper) && !ast.IsFunctionExpression(mapper)) {
		return false
	}
	if ast.HasSyntacticModifier(mapper, ast.ModifierFlagsAsync) {
		return false
	}
	if ast.IsFunctionExpression(mapper) && mapper.AsFunctionExpression().AsteriskToken != nil {
		return false
	}
	parameters := tsx.Parameters(mapper)
	element := at(parameters, 0)
	if element == nil {
		return false
	}
	for _, parameter := range parameters {
		if !isPlainParameter(parameter) {
			return false
		}
	}
	if !ast.IsIdentifier(element.Name()) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(element.Name())
	body := tsx.Unreparse(mapper.Body())
	if symbol == nil || taintpath.IsReassigned(body, symbol, context.Checker, false, nil) {
		return false
	}
	if ast.IsBlock(body) && !endsWithReturn(body) {
		return false
	}
	results := []*ast.Node{body}
	if ast.IsBlock(body) {
		results = returnedExpressions(body)
	}
	if len(results) == 0 {
		return false
	}
	for _, result := range results {
		if result == nil || !keepsBackslashes(result, symbol, context) {
			return false
		}
	}
	return true
}

func isOtherWrite(node *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	if ast.IsIdentifier(node) && node.Text() == symbol.Name && ast.IsAssignmentTarget(node) {
		return context.Checker.GetSymbolAtLocation(node) == symbol
	}
	isUnaryWrite := false
	if ast.IsPrefixUnaryExpression(node) {
		operator := node.AsPrefixUnaryExpression().Operator
		isUnaryWrite = operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	} else if ast.IsPostfixUnaryExpression(node) {
		operator := node.AsPostfixUnaryExpression().Operator
		isUnaryWrite = operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	return isUnaryWrite && taintpath.IsReassigned(node, symbol, context.Checker, false, nil)
}

func isKeptAssignment(node *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	target := unwrap(node.AsBinaryExpression().Left)
	return ast.IsIdentifier(target) &&
		context.Checker.GetSymbolAtLocation(target) == symbol &&
		keepsBackslashes(node.AsBinaryExpression().Right, symbol, context)
}

// A conditional statement whose only writes to the variable are backslash-keeping edits of its own value.
func onlyKeepsBackslashes(statement *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) bool {
	if !ast.IsIfStatement(statement) {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return !taintpath.IsReassigned(node, symbol, context.Checker, false, nil)
		}
		if isKeptAssignment(node, symbol, context) {
			return true
		}
		if isOtherWrite(node, symbol, context) {
			return false
		}
		return !tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return !visit(child) })
	}
	return visit(statement)
}

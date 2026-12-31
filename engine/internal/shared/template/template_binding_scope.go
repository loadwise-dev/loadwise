package template

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// UnknownVueBinding is unknownVueBinding.
const UnknownVueBinding = "*"

var syntaxEntities = map[string]string{
	"amp":     "&",
	"apos":    "'",
	"bsol":    "\\",
	"colon":   ":",
	"dollar":  "$",
	"grave":   "`",
	"gt":      ">",
	"lbrace":  "{",
	"lcub":    "{",
	"lt":      "<",
	"nbsp":    "\u00a0",
	"NewLine": "\n",
	"quot":    "\"",
	"rbrace":  "}",
	"rcub":    "}",
	"sol":     "/",
	"Tab":     "\t",
}
var legacyEntities = jskit.NewSet("amp", "gt", "lt", "nbsp", "quot")

var characterReference = jsre.MustCompile(`&(?:#([xX][0-9a-fA-F]+|\d+);?|([A-Za-z][A-Za-z0-9]*)(;?))`, "g")

// upperCaseLegacyName is `/^(?:AMP|GT|LT|QUOT)$/`. Only ASCII letters and digits reach it, so Go's regexp is exact.
var upperCaseLegacyName = regexp.MustCompile(`^(?:AMP|GT|LT|QUOT)$`)
var hexCodePrefix = regexp.MustCompile(`^[xX]`)

// parenthesizedParameters is `/^\(([\s\S]*)\)$/`: a parenthesized list, taken whole.
func parenthesizedParameters(parameters string) (string, bool) {
	if len(parameters) >= 2 && parameters[0] == '(' && parameters[len(parameters)-1] == ')' {
		return parameters[1 : len(parameters)-1], true
	}
	return "", false
}

var awaitBinding = jsre.MustCompile(`\s(?:then|catch)\s([\s\S]+)`, "")

func bindingNames(pattern string) []string {
	if jskit.Trim(pattern) == "" {
		return nil
	}
	return parameterNames("bindings(" + pattern + ")")
}

// parameterNames: parameters accept annotated destructuring and defaults without turning type names into runtime
// bindings.
func parameterNames(signature string) []string {
	script := parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: "/bindings.ts", Path: "/bindings.ts"},
		"function "+signature+" {}",
		core.ScriptKindTS,
	)
	if script.Statements == nil || len(script.Statements.Nodes) == 0 {
		return nil
	}
	declaration := script.Statements.Nodes[0]
	if !ast.IsFunctionDeclaration(declaration) {
		return nil
	}
	var names []string
	var collect func(name *ast.Node)
	collect = func(name *ast.Node) {
		if ast.IsIdentifier(name) {
			names = append(names, name.Text())
			return
		}
		for _, element := range name.AsBindingPattern().Elements.Nodes {
			// Array binding holes are nameless binding elements; the TypeScript has none of them as binding elements.
			if ast.IsBindingElement(element) && element.Name() != nil {
				collect(element.Name())
			}
		}
	}
	for _, parameter := range tsx.Parameters(declaration) {
		collect(parameter.Name())
	}
	return names
}

// VueScopeNames is vueScopeNames: the names a Vue `v-for` or slot directive binds.
func vueScopeNames(attribute string, value string) []string {
	isLoop := attribute == "v-for"
	isSlot := attribute == "v-slot" || strings.HasPrefix(attribute, "v-slot:") || strings.HasPrefix(attribute, "#")
	if (!isLoop && !isSlot) || value == "" {
		return nil
	}
	expression, complete := DecodeVueExpression(value)
	if !complete {
		return []string{UnknownVueBinding}
	}
	if !isLoop {
		return bindingNames(expression)
	}
	for _, entry := range topLevelTokens(expression) {
		if entry.token != ast.KindInKeyword && entry.token != ast.KindOfKeyword {
			continue
		}
		parameters := jskit.Trim(expression[:entry.start])
		if parameters != "" {
			if inner, ok := parenthesizedParameters(parameters); ok {
				parameters = inner
			}
			return bindingNames(parameters)
		}
	}
	return []string{UnknownVueBinding}
}

type topLevelToken struct {
	token ast.Kind
	start int
	end   int
}

// topLevelTokens is the generator topLevelTokens: the tokens outside any bracket, eagerly collected.
func topLevelTokens(expression string) []topLevelToken {
	tokenScanner := scanner.NewScanner()
	tokenScanner.SetText(expression)
	var tokens []topLevelToken
	depth := 0
	for token := tokenScanner.Scan(); token != ast.KindEndOfFile; token = tokenScanner.Scan() {
		if depth == 0 {
			tokens = append(tokens, topLevelToken{token: token, start: tokenScanner.TokenStart(), end: tokenScanner.TokenEnd()})
		}
		if token == ast.KindOpenParenToken || token == ast.KindOpenBraceToken || token == ast.KindOpenBracketToken {
			depth++
		}
		if token == ast.KindCloseParenToken || token == ast.KindCloseBraceToken || token == ast.KindCloseBracketToken {
			depth = max(0, depth-1)
		}
	}
	return tokens
}

// isJavaScriptSpaceBefore is `/\s/.test(text[index - 1] ?? ”)`.
func isJavaScriptSpaceBefore(text string, index int) bool {
	if index <= 0 || index > len(text) {
		return false
	}
	character, _ := utf8.DecodeLastRuneInString(text[:index])
	return jskit.IsWhitespace(character)
}

// eachBindingPattern returns "" where the TS returns undefined; bindingNames treats both alike.
func eachBindingPattern(expression string) string {
	bindingStart := -1
	for _, entry := range topLevelTokens(expression) {
		if entry.token == ast.KindAsKeyword && isJavaScriptSpaceBefore(expression, entry.start) {
			if isSpace, _ := isJavaScriptSpace(expression, entry.end); isSpace {
				bindingStart = entry.end
			}
		}
		if bindingStart != -1 && entry.token == ast.KindOpenParenToken {
			bindings := jskit.Trim(expression[bindingStart:entry.start])
			if bindings != "" {
				return bindings
			}
		}
	}
	if bindingStart == -1 {
		return ""
	}
	return expression[bindingStart:]
}

func svelteScopeNames(block string, expression string) []string {
	if block == "each" {
		return bindingNames(eachBindingPattern(expression))
	}
	if block == "snippet" {
		return parameterNames(jskit.Trim(expression))
	}
	if block == "await" {
		binding := ""
		if match := awaitBinding.Exec(expression); match != nil {
			binding, _ = match.Group(1)
		}
		return bindingNames(binding)
	}
	if block == "then" || block == "catch" {
		return bindingNames(expression)
	}
	return nil
}

func decodeCodePoint(body string) string {
	var code float64
	if hexCodePrefix.MatchString(body) {
		code, _ = jskit.ParseInt(body[1:], 16)
	} else {
		code, _ = jskit.ToNumber(body)
	}
	if code == 0 || code > 0x10ffff || (code >= 0xd800 && code <= 0xdfff) {
		return "\ufffd"
	}
	return string(rune(int(code)))
}

// DecodeCharacterReferences decodes only one pass, as HTML does. Pass nil for an absent unknownReference.
func DecodeCharacterReferences(value string, unknownReference func()) string {
	if !strings.Contains(value, "&") {
		return value
	}
	return characterReference.Replace(value, func(match *jsre.Match) string {
		reference := match.Groups[0]
		if body, matched := match.Group(1); matched && body != "" {
			return decodeCodePoint(body)
		}
		name, _ := match.Group(2)
		if name == "" {
			return reference
		}
		semicolon, _ := match.Group(3)
		canonical := name
		if upperCaseLegacyName.MatchString(name) {
			canonical = strings.ToLower(name)
		}
		replacement, known := syntaxEntities[canonical]
		if semicolon == "" && (!legacyEntities.Has(canonical) || charAt(value, match.End()) == '=') {
			return reference
		}
		if known {
			return replacement
		}
		if unknownReference != nil {
			unknownReference()
		}
		return reference
	})
}

// DecodeVueExpression is decodeVueExpression; the second result is false where the TS returns undefined.
func DecodeVueExpression(value string) (string, bool) {
	complete := true
	decoded := DecodeCharacterReferences(value, func() {
		complete = false
	})
	if !complete {
		return "", false
	}
	return decoded, true
}

// DecodeSvelteAttributePrefix: Svelte URL analysis only needs named references that can contribute to an active
// scheme. All other names decode to text outside those schemes, or stay literal as an ampersand.
func DecodeSvelteAttributePrefix(value string) string {
	return DecodeCharacterReferences(value, nil)
}

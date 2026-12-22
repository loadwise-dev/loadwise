// The TypeScript indexes UTF-16 units; this port indexes UTF-8 bytes. Every character the scanner reacts to is ASCII,
// so the two walk the same tokens, except that a non-ASCII character is one punctuation token in TypeScript (two for
// a character outside the BMP) and the port emits the same number of tokens. Columns convert back to UTF-16 units.
package filesindex

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var jenkinsfileName = jsre.MustCompile(`^(?:Jenkinsfile(?:\..+)?|.+\.jenkinsfile)$`, "i")
var jenkinsPathSeparator = jsre.MustCompile(`[\\/]`, "")

var shellSteps = jskit.NewSet("sh", "bat", "powershell", "pwsh")

// untrustedEnvironment holds the environment variables whose value the author of a branch, tag or pull request chooses.
var untrustedEnvironment = jskit.NewSet(
	"BRANCH_NAME",
	"CHANGE_AUTHOR",
	"CHANGE_AUTHOR_DISPLAY_NAME",
	"CHANGE_AUTHOR_EMAIL",
	"CHANGE_BRANCH",
	"CHANGE_FORK",
	"CHANGE_TITLE",
	"GIT_BRANCH",
	"TAG_NAME",
)

// secretVariableKeys are the binding arguments that name a variable holding a secret.
var secretVariableKeys = jskit.NewSet("variable", "passwordVariable", "passphraseVariable", "secretKeyVariable")

// pathBindings are the bindings whose `variable` holds a file path, not the secret itself.
var pathBindings = jskit.NewSet("file", "zip")

var (
	environmentReference = jsre.MustCompile(`(?<![\w.$])(?:env\s*\.\s*|env\s*\[\s*['"])?([A-Za-z_]\w*)`, "g")
	parameterReference   = jsre.MustCompile(`(?<![\w.$])params\s*(?:\??\.\s*|\[\s*['"])([A-Za-z_]\w*)`, "g")
	// derivedValue: an expression that compares or converts the value yields a fixed word or a number.
	derivedValue = jsre.MustCompile(`==|!=|=~|\?(?![.:])|\.(?:toInteger|toBoolean|size|length|isEmpty)\s*\(|\binstanceof\b`, "")
	// derivedFromCredential: a ternary nested in brackets can still return the credential.
	derivedFromCredential = jsre.MustCompile(`==|!=|=~|\.(?:toInteger|toBoolean|size|length|isEmpty)\s*\(|\binstanceof\b`, "")
	constrainedParameter  = jsre.MustCompile(`\b(?:booleanParam|choice)\s*\(([^()]*)\)`, "g")
	parameterName         = jsre.MustCompile(`\bname\s*:\s*['"]([\w.-]+)['"]`, "")
	jenkinsWhitespace     = jsre.MustCompile(`\s`, "")
	envOrParamsPrefix     = jsre.MustCompile(`^(?:env|params)\.`, "")
)

const (
	jenkinsMaxNesting     = 16
	maxArgumentTokens     = 2000
	maxScopeDepth         = 64
	jenkinsOpeners        = "([{"
	jenkinsCredentialRule = "jenkinsfile-credential-interpolation"
	jenkinsInjectionRule  = "jenkinsfile-script-injection"
)

type jenkinsInterpolation struct {
	expression string
	offset     int
}

type jenkinsToken struct {
	kind           string
	text           string
	offset         int
	interpolations []jenkinsInterpolation
}

func IsJenkinsfile(file string) bool {
	segments := jenkinsPathSeparator.Split(file)
	return jenkinsfileName.Test(segments[len(segments)-1])
}

// jenkinsSlice is text.slice(start, end) for in-range or overshooting offsets.
func jenkinsSlice(text string, start int, end int) string {
	if end > len(text) {
		end = len(text)
	}
	if start >= end {
		return ""
	}
	return text[start:end]
}

// singleQuotedEnd is the index after a single-quoted string that starts at start; it ends at a line break when
// unterminated.
func singleQuotedEnd(text string, start int) int {
	for index := start + 1; index < len(text); index++ {
		if text[index] == '\\' {
			index++
		} else if text[index] == '\'' || text[index] == '\n' {
			return index + 1
		}
	}
	return len(text)
}

// interpolationEnd is the index after a `${ ... }` expression, honouring nested braces and strings.
func interpolationEnd(text string, start int, nesting int) int {
	braces := 1
	index := start
	for index < len(text) {
		char := text[index]
		if char == '\'' {
			index = singleQuotedEnd(text, index)
			continue
		}
		if char == '"' && nesting < jenkinsMaxNesting {
			index = readGString(text, index, nesting+1).end
			continue
		}
		if char == '{' {
			braces++
		} else if char == '}' {
			braces--
			if braces == 0 {
				return index + 1
			}
		}
		index++
	}
	return index
}

type gString struct {
	end            int
	value          string
	interpolations []jenkinsInterpolation
}

// readGString reads a double-quoted or triple-double-quoted GString and its interpolations.
func readGString(text string, start int, nesting int) gString {
	triple := strings.HasPrefix(text[start:], `"""`)
	interpolations := []jenkinsInterpolation{}
	contentStart := start + 1
	if triple {
		contentStart = start + 3
	}
	index := contentStart
	for index < len(text) {
		char := text[index]
		if triple {
			if strings.HasPrefix(text[index:], `"""`) {
				return gString{end: index + 3, value: jenkinsSlice(text, contentStart, index), interpolations: interpolations}
			}
		} else if char == '"' {
			return gString{end: index + 1, value: jenkinsSlice(text, contentStart, index), interpolations: interpolations}
		}
		if !triple && char == '\n' {
			break
		}
		if char == '\\' {
			index += 2
			continue
		}
		if char == '$' && index+1 < len(text) && text[index+1] == '{' {
			end := interpolationEnd(text, index+2, nesting)
			interpolations = append(interpolations, jenkinsInterpolation{expression: jenkinsSlice(text, index+2, end-1), offset: index})
			index = end
			continue
		}
		if char == '$' {
			if length := shortInterpolationLength(text, index+1); length > 0 {
				interpolations = append(interpolations, jenkinsInterpolation{expression: text[index+1 : index+1+length], offset: index})
				index += 1 + length
				continue
			}
		}
		index++
	}
	return gString{end: index, value: jenkinsSlice(text, contentStart, index), interpolations: interpolations}
}

func isWordByte(char byte) bool {
	return char == '_' || (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9')
}

func isIdentifierStartByte(char byte) bool {
	return char == '_' || (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z')
}

// shortInterpolationLength matches /[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*/y at start and returns the match length, 0 when
// there is none.
func shortInterpolationLength(text string, start int) int {
	if start >= len(text) || !isIdentifierStartByte(text[start]) {
		return 0
	}
	end := start + 1
	for end < len(text) && isWordByte(text[end]) {
		end++
	}
	for end+1 < len(text) && text[end] == '.' && isIdentifierStartByte(text[end+1]) {
		end += 2
		for end < len(text) && isWordByte(text[end]) {
			end++
		}
	}
	return end - start
}

// triviaEnd is the index after whitespace or a comment at index, with false when neither starts there.
func triviaEnd(text string, index int) (int, bool) {
	char := text[index]
	if char == ' ' || char == '\t' || char == '\r' {
		return index + 1, true
	}
	if char != '/' {
		return 0, false
	}
	if index+1 < len(text) && text[index+1] == '/' {
		end := strings.IndexByte(text[index:], '\n')
		if end == -1 {
			return len(text), true
		}
		return index + end, true
	}
	if index+1 >= len(text) || text[index+1] != '*' {
		return 0, false
	}
	end := strings.Index(text[index+2:], "*/")
	if end == -1 {
		return len(text), true
	}
	return index + 2 + end + 2, true
}

// stringToken reads a triple-quoted string, a single-quoted string or an interpolating GString starting at start.
func stringToken(text string, start int) (end int, token jenkinsToken, ok bool) {
	if strings.HasPrefix(text[start:], "'''") {
		close := strings.Index(text[start+3:], "'''")
		end = len(text)
		if close != -1 {
			end = start + 3 + close + 3
		}
		return end, jenkinsToken{kind: "string", text: jenkinsSlice(text, start+3, end-3), offset: start}, true
	}
	if text[start] == '\'' {
		end = singleQuotedEnd(text, start)
		return end, jenkinsToken{kind: "string", text: jenkinsSlice(text, start+1, end-1), offset: start}, true
	}
	if text[start] != '"' {
		return 0, jenkinsToken{}, false
	}
	read := readGString(text, start, 0)
	return read.end, jenkinsToken{kind: "string", text: read.value, offset: start, interpolations: read.interpolations}, true
}

// wordTokens reads an identifier, a number or one punctuation character starting at start. A non-ASCII character
// is one token, and two when it needs a surrogate pair in UTF-16.
func wordTokens(text string, start int) (int, []jenkinsToken) {
	char := text[start]
	kind := "punct"
	if char == '_' || char == '$' || (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') {
		kind = "ident"
	} else if char >= '0' && char <= '9' {
		kind = "number"
	}
	if kind == "punct" {
		if char < utf8.RuneSelf {
			return start + 1, []jenkinsToken{{kind: kind, text: text[start : start+1], offset: start}}
		}
		character, size := utf8.DecodeRuneInString(text[start:])
		tokens := []jenkinsToken{{kind: kind, text: text[start : start+size], offset: start}}
		if character >= 0x10000 {
			tokens = append(tokens, jenkinsToken{kind: kind, text: text[start : start+size], offset: start})
		}
		return start + size, tokens
	}
	end := start
	for end < len(text) {
		part := text[end]
		isPart := isWordByte(part) || part == '$'
		if kind == "number" {
			isPart = isWordByte(part) || part == '.'
		}
		if !isPart {
			break
		}
		end++
	}
	return end, []jenkinsToken{{kind: kind, text: text[start:end], offset: start}}
}

func tokenizeJenkinsfile(text string) []jenkinsToken {
	tokens := []jenkinsToken{}
	index := 0
	if strings.HasPrefix(text, "#!") {
		index = max(strings.IndexByte(text, '\n'), 0)
	}
	for index < len(text) {
		if text[index] == '\n' {
			tokens = append(tokens, jenkinsToken{kind: "newline", text: "\n", offset: index})
			index++
			continue
		}
		if skipped, ok := triviaEnd(text, index); ok {
			index = skipped
			continue
		}
		if end, token, ok := stringToken(text, index); ok {
			tokens = append(tokens, token)
			index = end
			continue
		}
		end, word := wordTokens(text, index)
		tokens = append(tokens, word...)
		index = end
	}
	return tokens
}

type jenkinsStructure struct {
	// closing is the index of the matching closer for each opener index.
	closing map[int]int
	// enclosingBrace is the index of the innermost enclosing `{` for each token, or -1 at the top level.
	enclosingBrace []int
}

func closerOf(opener string) string {
	switch opener {
	case "(":
		return ")"
	case "[":
		return "]"
	}
	return "}"
}

func isOpener(text string) bool {
	return len(text) == 1 && strings.Contains(jenkinsOpeners, text)
}

func structureOf(tokens []jenkinsToken) jenkinsStructure {
	closing := map[int]int{}
	enclosingBrace := make([]int, 0, len(tokens))
	stack := []int{}
	braces := []int{}
	for index, token := range tokens {
		enclosing := -1
		if len(braces) > 0 {
			enclosing = braces[len(braces)-1]
		}
		enclosingBrace = append(enclosingBrace, enclosing)
		if token.kind != "punct" {
			continue
		}
		if isOpener(token.text) {
			stack = append(stack, index)
			if token.text == "{" {
				braces = append(braces, index)
			}
			continue
		}
		if len(stack) == 0 {
			continue
		}
		open := stack[len(stack)-1]
		if closerOf(tokens[open].text) != token.text {
			continue
		}
		stack = stack[:len(stack)-1]
		if token.text == "}" {
			braces = braces[:len(braces)-1]
		}
		closing[open] = index
	}
	return jenkinsStructure{closing: closing, enclosingBrace: enclosingBrace}
}

// tokenAt is tokens[index], nil where JavaScript reads undefined.
func tokenAt(tokens []jenkinsToken, index int) *jenkinsToken {
	if index < 0 || index >= len(tokens) {
		return nil
	}
	return &tokens[index]
}

func isPunct(token *jenkinsToken, text string) bool {
	return token != nil && token.kind == "punct" && token.text == text
}

func nextSignificant(tokens []jenkinsToken, start int) int {
	index := start
	for index < len(tokens) && tokens[index].kind == "newline" {
		index++
	}
	return index
}

type bindCredential func(brace int, name string)

// bindWithCredentials binds the secret variable names of a withCredentials([...]) { } call at index to its body.
func bindWithCredentials(tokens []jenkinsToken, index int, closing map[int]int, bind bindCredential) {
	argumentsEnd, found := closing[index+1]
	if !found || argumentsEnd-index > maxArgumentTokens {
		return
	}
	body := nextSignificant(tokens, argumentsEnd+1)
	if !isPunct(tokenAt(tokens, body), "{") {
		return
	}
	if _, hasClosing := closing[body]; !hasClosing {
		return
	}
	binding := ""
	for inner := index + 2; inner < argumentsEnd; inner++ {
		current := tokens[inner]
		if current.kind == "ident" && isPunct(tokenAt(tokens, inner+1), "(") {
			binding = current.text
		} else if isPunct(&current, "[") {
			binding = ""
		}
		value := tokenAt(tokens, inner+2)
		if current.kind != "ident" || !isPunct(tokenAt(tokens, inner+1), ":") || value == nil || value.kind != "string" {
			continue
		}
		isPathBinding := current.text == "variable" && pathBindings.Has(binding)
		if secretVariableKeys.Has(current.text) && !isPathBinding && len(value.interpolations) == 0 {
			bind(body, value.text)
		}
	}
}

// bindEnvironmentCredentials binds the `NAME = credentials('id')` entries of the environment { } block opening at
// open to brace, the block that holds the environment directive.
func bindEnvironmentCredentials(tokens []jenkinsToken, open int, brace int, closing map[int]int, bind bindCredential) {
	end, found := closing[open]
	if !found {
		return
	}
	cursor := open + 1
	for cursor < end {
		inner := cursor
		cursor++
		current := tokens[inner]
		// A nested block belongs to its own scan, so every token is read once.
		if current.kind == "punct" {
			if nestedEnd, nested := closing[inner]; nested {
				cursor = nestedEnd + 1
				continue
			}
		}
		credentialsToken := tokenAt(tokens, inner+2)
		isCredentialCall := current.kind == "ident" &&
			isPunct(tokenAt(tokens, inner+1), "=") &&
			credentialsToken != nil && credentialsToken.text == "credentials" &&
			isPunct(tokenAt(tokens, inner+3), "(")
		if !isCredentialCall {
			continue
		}
		bind(brace, current.text)
		bind(brace, current.text+"_PSW")
	}
}

// credentialScopes holds the names bound by withCredentials([...]) { } and by `NAME = credentials('id')` in an
// environment block, keyed by the index of the brace whose block can read them (-1 for the whole file).
func credentialScopes(tokens []jenkinsToken, structure jenkinsStructure) map[int]map[string]bool {
	scopes := map[int]map[string]bool{}
	bind := func(brace int, name string) {
		if scopes[brace] == nil {
			scopes[brace] = map[string]bool{}
		}
		scopes[brace][name] = true
	}
	for index, token := range tokens {
		if token.kind != "ident" {
			continue
		}
		if token.text == "withCredentials" && isPunct(tokenAt(tokens, index+1), "(") {
			bindWithCredentials(tokens, index, structure.closing, bind)
			continue
		}
		open := nextSignificant(tokens, index+1)
		if token.text == "environment" && isPunct(tokenAt(tokens, open), "{") {
			bindEnvironmentCredentials(tokens, open, structure.enclosingBrace[index], structure.closing, bind)
		}
	}
	return scopes
}

// credentialVisibility reports whether a credential name is visible at a token: bound for the whole file or by one
// of its enclosing blocks.
func credentialVisibility(index int, scopes map[int]map[string]bool, structure jenkinsStructure) func(name string) bool {
	return func(name string) bool {
		if scopes[-1][name] {
			return true
		}
		brace := structure.enclosingBrace[index]
		for level := 0; brace != -1 && level < maxScopeDepth; level++ {
			if scopes[brace][name] {
				return true
			}
			brace = structure.enclosingBrace[brace]
		}
		return false
	}
}

// scriptStrings are the string tokens a shell step runs: positional arguments and `script:`, not `label:` or others.
func scriptStrings(tokens []jenkinsToken, step int, closing map[int]int) []jenkinsToken {
	parenthesized := isPunct(tokenAt(tokens, step+1), "(")
	start := step + 1
	if parenthesized {
		start = step + 2
	}
	strs := []jenkinsToken{}
	depth := 0
	key := ""
	hasKey := false
	argumentStart := true
	limit := len(tokens)
	if parenthesized {
		if closingIndex, found := closing[step+1]; found {
			limit = closingIndex
		}
	}
	end := min(limit, start+maxArgumentTokens)
	for index := start; index < end; index++ {
		token := tokens[index]
		if !parenthesized && depth == 0 && (token.kind == "newline" || isPunct(&token, ";") || isPunct(&token, "}")) {
			break
		}
		if token.kind == "newline" {
			continue
		}
		if token.kind == "punct" && isOpener(token.text) {
			depth++
		} else if token.kind == "punct" && (token.text == ")" || token.text == "]" || token.text == "}") {
			depth--
		}
		if depth == 0 && isPunct(&token, ",") {
			key, hasKey = "", false
			argumentStart = true
			continue
		}
		if argumentStart && depth == 0 && token.kind == "ident" && isPunct(tokenAt(tokens, index+1), ":") {
			key, hasKey = token.text, true
			index++
			continue
		}
		argumentStart = false
		if token.kind == "string" && (!hasKey || key == "script") {
			strs = append(strs, token)
		}
	}
	return strs
}

func isShellStep(tokens []jenkinsToken, index int) bool {
	token := tokens[index]
	if token.kind != "ident" || !shellSteps.Has(token.text) {
		return false
	}
	previous := tokenAt(tokens, index-1)
	if isPunct(previous, ".") || (previous != nil && previous.text == "def") {
		return false
	}
	next := tokenAt(tokens, index+1)
	return isPunct(next, "(") || (next != nil && next.kind == "string") ||
		(next != nil && next.kind == "ident" && isPunct(tokenAt(tokens, index+2), ":"))
}

func constrainedParameters(text string) map[string]bool {
	names := map[string]bool{}
	for _, match := range constrainedParameter.All(text) {
		body, _ := match.Group(1)
		if found := parameterName.Exec(body); found != nil {
			if name, matched := found.Group(1); matched && name != "" {
				names[name] = true
			}
		}
	}
	return names
}

// quotedEnd is the index after the quoted string that starts at start, honouring backslash escapes.
func quotedEnd(expression string, start int) int {
	for index := start + 1; index < len(expression); index++ {
		if expression[index] == '\\' {
			index++
		} else if expression[index] == expression[start] {
			return index + 1
		}
	}
	return len(expression)
}

// maskLiteralText ignores literal text when looking for operators and references. It preserves quoted property names
// in bracket access, for example params['TARGET'].
func maskLiteralText(expression string) string {
	var masked strings.Builder
	var previous rune
	for index := 0; index < len(expression); {
		character, size := utf8.DecodeRuneInString(expression[index:])
		if character == '\'' || character == '"' {
			end := quotedEnd(expression, index)
			if previous == '[' {
				masked.WriteString(jenkinsSlice(expression, index, end))
			} else {
				masked.WriteString("''")
			}
			index = end
		} else {
			masked.WriteString(expression[index : index+size])
			index += size
		}
		if !jskit.IsWhitespace(character) {
			previous = character
		}
	}
	return masked.String()
}

// ternaryBranches are the two results of a top-level `condition ? first : second`, or a nested conditional and the
// rest of the expression when it is part of a larger value. Strings and brackets are skipped, and `?.`, `?[` and the
// Elvis `?:` are not ternaries.
func ternaryBranches(expression string) (first string, second string, ok bool) {
	depth := 0
	question := -1
	open := 0
	cursor := 0
	groupStart := -1
	hasNested := false
	var nestedFirst, nestedSecond string
	for cursor < len(expression) {
		index := cursor
		cursor++
		char := expression[index]
		switch {
		case char == '\'' || char == '"':
			cursor = quotedEnd(expression, index)
		case char == '(' || char == '[' || char == '{':
			if depth == 0 {
				groupStart = index
			}
			depth++
		case char == ')' || char == ']' || char == '}':
			depth--
			if depth != 0 || hasNested || groupStart < 0 {
				continue
			}
			group := jenkinsSlice(expression, groupStart+1, index)
			if strings.Contains(group, "?") {
				hasNested = true
				nestedFirst = jenkinsSlice(expression, 0, groupStart) + expression[min(cursor, len(expression)):]
				nestedSecond = group
			}
		case depth != 0:
			continue
		case char == '?' && strings.IndexByte(".[:", nextOrDot(expression, cursor)) != -1:
			cursor++
		case char == '?':
			if question < 0 {
				question = index
			}
			open++
		case char == ':' && question >= 0:
			open--
			if open == 0 {
				return expression[question+1 : index], expression[index+1:], true
			}
		}
	}
	return nestedFirst, nestedSecond, hasNested
}

// nextOrDot is `expression[cursor] ?? '.'`.
func nextOrDot(expression string, cursor int) byte {
	if cursor >= len(expression) {
		return '.'
	}
	return expression[cursor]
}

// withoutOuterParentheses is the expression without parentheses around all of it, as in `(a ? b : c)`.
func withoutOuterParentheses(expression string) string {
	trimmed := jskit.Trim(expression)
	if !strings.HasPrefix(trimmed, "(") {
		return trimmed
	}
	depth := 0
	cursor := 0
	for cursor < len(trimmed) {
		index := cursor
		cursor++
		char := trimmed[index]
		if char == '\'' || char == '"' {
			cursor = quotedEnd(trimmed, index)
		} else if char == '(' {
			depth++
		} else if char == ')' {
			depth--
			if depth != 0 {
				continue
			}
			if index == len(trimmed)-1 {
				return trimmed[1 : len(trimmed)-1]
			}
			return trimmed
		}
	}
	return trimmed
}

// resultExpressions are the expressions whose value an interpolation can produce: each result of a ternary, but not
// its condition, which only picks one of them. Splitting stops after jenkinsMaxNesting results.
func resultExpressions(expression string) []string {
	results := []string{}
	pending := []string{maskLiteralText(expression)}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		first, second, branched := "", "", false
		if len(results)+len(pending) < jenkinsMaxNesting {
			first, second, branched = ternaryBranches(withoutOuterParentheses(next))
		}
		if branched {
			pending = append(pending, second, first)
		} else {
			results = append(results, next)
		}
	}
	return results
}

func untrustedReference(expression string, constrained map[string]bool) string {
	if derivedValue.Test(expression) {
		return ""
	}
	for _, match := range parameterReference.All(expression) {
		name, _ := match.Group(1)
		if !constrained[name] {
			return "params." + name
		}
	}
	for _, match := range environmentReference.All(expression) {
		name, _ := match.Group(1)
		if untrustedEnvironment.Has(name) {
			if strings.HasPrefix(match.Groups[0], "env") {
				return "env." + name
			}
			return name
		}
	}
	return ""
}

func boundCredential(expression string, isVisible func(name string) bool) string {
	for _, match := range environmentReference.All(expression) {
		name, _ := match.Group(1)
		if isVisible(name) {
			return name
		}
	}
	return ""
}

// jenkinsPositions turns offsets into lines and columns, with the column in UTF-16 units. It counts on from the last
// offset it was asked about, so a long line full of references is measured once.
type jenkinsPositions struct {
	text       string
	lineStarts []int
	line       int
	offset     int
	column     int
}

func (positions *jenkinsPositions) at(offset int) (line int, column int) {
	low := 0
	high := len(positions.lineStarts) - 1
	for low < high {
		middle := (low + high + 1) >> 1
		if positions.lineStarts[middle] <= offset {
			low = middle
		} else {
			high = middle - 1
		}
	}
	if low+1 != positions.line || offset < positions.offset {
		positions.line, positions.offset, positions.column = low+1, positions.lineStarts[low], 1
	}
	positions.column += tsx.UTF16Len(positions.text[positions.offset:offset])
	positions.offset = offset
	return positions.line, positions.column
}

func init() {
	rule.RegisterDirect(rule.Direct{
		Entry: "checkJenkinsfile", Checker: "sec", Unit: filesIndexUnit, Run: replayCheckJenkinsfile,
		Rules: []string{jenkinsCredentialRule, jenkinsInjectionRule},
	})
}

func replayCheckJenkinsfile(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := DirectTargetText(call)
	if err != nil {
		return nil, err
	}
	return CheckJenkinsfile(text), nil
}

// jenkinsShellStep is one shell step, as its scripts' interpolations are judged.
type jenkinsShellStep struct {
	name        string
	isVisible   func(name string) bool
	constrained map[string]bool
}

// appendFindings adds the risk of each interpolation in one of the step's scripts.
func (step jenkinsShellStep) appendFindings(findings []model.FileFinding, interpolations []jenkinsInterpolation, positions *jenkinsPositions) []model.FileFinding {
	for _, interpolation := range interpolations {
		line, column := positions.at(interpolation.offset)
		results := resultExpressions(interpolation.expression)
		// A derived value such as ${TOKEN.length()} interpolates a number, not the secret.
		secret := ""
		for _, result := range results {
			if derivedFromCredential.Test(result) {
				continue
			}
			if bound := boundCredential(result, step.isVisible); bound != "" {
				secret = bound
				break
			}
		}
		if secret != "" {
			findings = append(findings, rule.EmptyFinding().
				Set("ruleId", jenkinsCredentialRule).Set("line", line).Set("column", column).
				Set("message", "The "+step.name+" step interpolates the credential "+secret+" with Groovy string interpolation, which puts the secret on the process command line and in the step arguments. Use a single-quoted script and let the shell read $"+secret+"."))
			continue
		}
		untrusted := ""
		for _, result := range results {
			if reference := untrustedReference(result, step.constrained); reference != "" {
				untrusted = reference
				break
			}
		}
		if untrusted == "" {
			continue
		}
		findings = append(findings, rule.EmptyFinding().
			Set("ruleId", jenkinsInjectionRule).Set("line", line).Set("column", column).
			Set("message", "The "+step.name+" step interpolates "+untrusted+" into its script with Groovy string interpolation, so a crafted value runs as a shell command. Use a single-quoted script and read the value from the environment, for example '... \"$"+envOrParamsPrefix.Replace(untrusted, func(*jsre.Match) string { return "" })+"\"'."))
	}
	return findings
}

func CheckJenkinsfile(text string) []model.FileFinding {
	tokens := tokenizeJenkinsfile(text)
	structure := structureOf(tokens)
	scopes := credentialScopes(tokens, structure)
	constrained := constrainedParameters(text)
	lineStarts := []int{0}
	for index := strings.IndexByte(text, '\n'); index != -1; {
		lineStarts = append(lineStarts, index+1)
		next := strings.IndexByte(text[index+1:], '\n')
		if next == -1 {
			break
		}
		index += 1 + next
	}
	positions := jenkinsPositions{text: text, lineStarts: lineStarts}
	findings := []model.FileFinding{}
	for index, token := range tokens {
		if !isShellStep(tokens, index) {
			continue
		}
		step := jenkinsShellStep{name: token.text, isVisible: credentialVisibility(index, scopes, structure), constrained: constrained}
		for _, script := range scriptStrings(tokens, index, structure.closing) {
			findings = step.appendFindings(findings, script.interpolations, &positions)
		}
	}
	return findings
}

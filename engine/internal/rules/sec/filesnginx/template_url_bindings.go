// template-javascript-url: a bound value at the start of a Vue or Svelte link, form action or frame source decides its
// scheme, so a `javascript:` URL runs script. Neither framework rewrites these URLs. The markup parser finds the
// elements; their opening tags are re-read here for the raw values.
//
// Offsets are UTF-8 byte offsets into the file text; columns are converted to UTF-16 units where findings leave.
package filesnginx

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesreview"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const templateUrlRule = "template-javascript-url"

// urlAttributeTags are the elements on which each attribute loads or navigates to its URL, as in jsx-javascript-url.
var urlAttributeTags = map[string]*jskit.Set[string]{
	"href":       jskit.NewSet("a", "area"),
	"xlink:href": jskit.NewSet("a"),
	"action":     jskit.NewSet("form"),
	"formaction": jskit.NewSet("button", "input"),
	"src":        jskit.NewSet("iframe", "frame", "embed"),
}

var (
	vueBindingPattern     = jsre.MustCompile(`^(?::|v-bind:)([\w:-]+?)(?:\.[\w-]+)*$`, "i")
	vuePropBindingPattern = jsre.MustCompile(`^\.([\w:-]+?)(?:\.[\w-]+)*$`, "i")
	svelteSpreadStart     = jsre.MustCompile(`^\{\s*\.\.\.`, "")
	svelteShorthand       = jsre.MustCompile(`^\{\s*([\w:-]+)\s*\}$`, "")
	vueObjectBinding      = jsre.MustCompile(`^v-bind(?:\.[\w-]+)*$`, "")
	vueDynamicBinding     = jsre.MustCompile(`^(?::|\.|v-bind:)\[`, "")
	urlAttributeHint      = jsre.MustCompile(`\b(?:href|src|action|formaction)\b`, "i")
	safeCallPattern       = jsre.MustCompile(`^saniti[sz]e|^(?:localePath|localeRoute|switchLocalePath)$`, "i")
	constantNamePattern   = jsre.MustCompile(`^[A-Z][A-Z\d]*(?:_[A-Z\d]+)+$`, "")
	arrayIndexPattern     = jsre.MustCompile(`^[1-9]\d*$`, "")
)

// unreadableTemplateErrors are the parser errors that mean "this template cannot be read", not a bug: stay silent on
// them (UnsupportedVuePreprocessorError and UnterminatedVueComponentError).

// scriptUrlStarts are the URL starts that run script: `javascript:`, legacy `vbscript:`, and an HTML document as a
// data URL (a frame runs its scripts). Other data URLs, such as `data:text/csv,` downloads, do not.
var scriptUrlStarts = []string{"javascript:", "vbscript:", "data:text/html"}

// urlStrippedCodePointLimit: URL parsing drops leading control characters and spaces, and tabs and newlines anywhere.
const urlStrippedCodePointLimit = 0x20

var (
	// prefixKeepingCalls keep the start of their input, so the input still decides the scheme.
	prefixKeepingCalls = jskit.NewSet("String", "decodeURI", "decodeURIComponent", "trim", "toLowerCase")
	// translationCalls: translation lookups (vue-i18n `$t`, n8n `baseText`) return app text for a literal key; a
	// missing key comes back as written, so the key decides the start.
	translationCalls = jskit.NewSet("$t", "t", "baseText")
)

// source is the `Source` union, with sourceUnreadable and sourceNone for the 'unreadable' and undefined results.
type source string

const (
	sourceSafe       source = "safe"
	sourceQuery      source = "query"
	sourceUnknown    source = "unknown"
	sourceUnreadable source = "unreadable"
	sourceNone       source = ""
)

// rawAttribute is the RawAttribute of the TypeScript; hasValue is false where its value is undefined.
type rawAttribute struct {
	name     string
	value    string
	hasValue bool
	offset   int
}

// isJavaScriptSpace reports whether the text holds a `\s` character at the index, and its width.
func spaceWidthAt(text string, index int) int {
	for _, character := range text[index:] {
		if jskit.IsWhitespace(character) {
			return len(string(character))
		}
		return 0
	}
	return 0
}

// skipSpaces is the end of `\s*` sticky-matched at the index.
func skipSpaces(text string, index int) int {
	for index < len(text) {
		width := spaceWidthAt(text, index)
		if width == 0 {
			return index
		}
		index += width
	}
	return index
}

// stickyEndOfWord is the end of `[^\s"'<>/={]+` matched at the index, or the index itself when it does not match.
func stickyEndOfName(text string, index int) int {
	end := index
	for end < len(text) {
		if spaceWidthAt(text, end) != 0 || strings.IndexByte("\"'<>/={", text[end]) >= 0 {
			break
		}
		end++
	}
	return end
}

// isWordByte is `\w`, `:`, `.` or `-` for the tag name pattern `<[\w:.-]+`.
func isTagNameByte(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' ||
		character == '_' || character == ':' || character == '.' || character == '-'
}

// tagNameEnd is the end of `<[\w:.-]+` sticky-matched at the index, or -1.
func tagNameEnd(text string, index int) int {
	if index >= len(text) || text[index] != '<' {
		return -1
	}
	end := index + 1
	for end < len(text) && isTagNameByte(text[end]) {
		end++
	}
	if end == index+1 {
		return -1
	}
	return end
}

// closesOpeningTag is `/\s*\/?>/y`.
func closesOpeningTag(text string, index int) bool {
	cursor := skipSpaces(text, index)
	if cursor < len(text) && text[cursor] == '/' {
		cursor++
	}
	return cursor < len(text) && text[cursor] == '>'
}

// attributeNameEnd is the end of `/\s*(?:[^\s"'<>/={]+|\{)/y`, or -1.
func attributeNameEnd(text string, index int) int {
	cursor := skipSpaces(text, index)
	if end := stickyEndOfName(text, cursor); end > cursor {
		return end
	}
	if cursor < len(text) && text[cursor] == '{' {
		return cursor + 1
	}
	return -1
}

// valueStartAfter is the end of `/\s*=\s*/y`, or -1.
func valueStartAfter(text string, index int) int {
	cursor := skipSpaces(text, index)
	if cursor >= len(text) || text[cursor] != '=' {
		return -1
	}
	return skipSpaces(text, cursor+1)
}

func svelteBraceEnd(text string, open int) int {
	return template.SvelteBraceEnd(text, open, len(text), nil)
}

// attributeValueEnd is where an attribute value starting at `start` ends: a quoted value, a Svelte `{...}` expression
// or unquoted text. -1 when a quote or brace is never closed.
func attributeValueEnd(text string, start int) int {
	if start < len(text) {
		opener := text[start]
		if opener == '{' {
			closeIndex := svelteBraceEnd(text, start)
			if closeIndex == -1 {
				return -1
			}
			return closeIndex + 1
		}
		if opener == '"' || opener == '\'' {
			closeIndex := strings.IndexByte(text[start+1:], opener)
			if closeIndex == -1 {
				return -1
			}
			return start + 1 + closeIndex + 1
		}
	}
	// `/[^\s>]*/y`
	end := start
	for end < len(text) && text[end] != '>' && spaceWidthAt(text, end) == 0 {
		end++
	}
	return end
}

// openingAttributes are the attributes of the opening tag at `start`, with Svelte `{...}` values kept whole. The second
// result is true for the TypeScript's 'unclosed-brace'.
func openingAttributes(text string, start int) ([]*rawAttribute, bool) {
	attributes := []*rawAttribute{}
	index := tagNameEnd(text, start)
	for index != -1 {
		if closesOpeningTag(text, index) {
			return attributes, false
		}
		nameEnd := attributeNameEnd(text, index)
		if nameEnd == -1 {
			return []*rawAttribute{}, false
		}
		offset := skipSpaces(text, index)
		if text[offset] == '{' {
			closeIndex := svelteBraceEnd(text, offset)
			if closeIndex == -1 {
				return nil, true
			}
			attributes = append(attributes, &rawAttribute{name: text[offset : closeIndex+1], offset: offset})
			index = closeIndex + 1
			continue
		}
		name := text[offset:nameEnd]
		valueStart := valueStartAfter(text, nameEnd)
		valueEnd := -1
		if valueStart != -1 {
			valueEnd = attributeValueEnd(text, valueStart)
		}
		if valueStart != -1 && valueEnd == -1 {
			if valueStart < len(text) && text[valueStart] == '{' {
				return nil, true
			}
			return []*rawAttribute{}, false
		}
		attribute := &rawAttribute{name: name, offset: offset}
		if valueStart != -1 {
			attribute.value = text[valueStart:valueEnd]
			attribute.hasValue = true
			index = valueEnd
		} else {
			index = nameEnd
		}
		attributes = append(attributes, attribute)
	}
	return []*rawAttribute{}, false
}

func unquoted(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		return value[1 : len(value)-1]
	}
	return value
}

// openSchemePrefix says whether a constant start leaves the URL open to what follows: `'java'` can still become
// `javascript:`, and after `javascript:` or `data:text/html` the rest is script. `/`, `#`, `?` or `https://` settle
// it. The second result is false where the TypeScript returns undefined.
func openSchemePrefix(prefix string) (string, bool) {
	first := 0
	for first < len(prefix) && prefix[first] <= urlStrippedCodePointLimit {
		first++
	}
	stripped := strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(prefix[first:])
	start := jskit.ToLowerCase(stripped)
	for _, scriptStart := range scriptUrlStarts {
		if strings.HasPrefix(start, scriptStart) {
			return scriptStart, true
		}
	}
	for _, scriptStart := range scriptUrlStarts {
		if strings.HasPrefix(scriptStart, start) {
			return start, true
		}
	}
	return "", false
}

// parseExpression is `ts.createSourceFile('binding.ts', `(${expression});`, ...)` reduced to its expression; nil where
// the TypeScript returns undefined.
func parseExpression(expression string) *ast.Node {
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/binding.ts", Path: tspath.Path("/binding.ts")}, "("+expression+");", core.ScriptKindTS)
	if len(parsed.Diagnostics()) > 0 || len(parsed.Statements.Nodes) != 1 {
		return nil
	}
	statement := parsed.Statements.Nodes[0]
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	return statement.AsExpressionStatement().Expression
}

func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// rootAndPath is rootAndPath of the TypeScript; the identifier is nil where it returns undefined.
func rootAndPath(node *ast.Node) (*ast.Node, []string) {
	var path []string
	current := skipOuterExpressions(node)
	for ast.IsPropertyAccessExpression(current) || ast.IsCallExpression(current) {
		if ast.IsCallExpression(current) {
			current = skipOuterExpressions(current.AsCallExpression().Expression)
			continue
		}
		path = append([]string{current.Name().Text()}, path...)
		current = skipOuterExpressions(current.AsPropertyAccessExpression().Expression)
	}
	if ast.IsIdentifier(current) {
		return current, path
	}
	return nil, nil
}

func bindingDeclaresIdentifier(binding *ast.Node, target string) bool {
	if binding == nil {
		return false
	}
	if ast.IsIdentifier(binding) {
		return binding.Text() == target
	}
	if ast.IsObjectBindingPattern(binding) {
		for _, element := range binding.AsBindingPattern().Elements.Nodes {
			if bindingDeclaresIdentifier(element.Name(), target) {
				return true
			}
		}
		return false
	}
	for _, element := range binding.AsBindingPattern().Elements.Nodes {
		if ast.IsOmittedExpression(element) || element.Name() == nil {
			continue
		}
		if bindingDeclaresIdentifier(element.Name(), target) {
			return true
		}
	}
	return false
}

func variableListDeclaresIdentifier(list *ast.Node, target string) bool {
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if bindingDeclaresIdentifier(declaration.Name(), target) {
			return true
		}
	}
	return false
}

func statementDeclaresIdentifier(statement *ast.Node, target string) bool {
	if ast.IsVariableStatement(statement) {
		return variableListDeclaresIdentifier(statement.AsVariableStatement().DeclarationList, target)
	}
	if ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement) {
		name := statement.Name()
		return name != nil && name.Text() == target
	}
	return false
}

func scopeDeclaresIdentifier(node *ast.Node, target string) bool {
	if ast.IsFunctionLike(node) {
		for _, parameter := range tsx.Parameters(node) {
			if bindingDeclaresIdentifier(parameter.Name(), target) {
				return true
			}
		}
		if ast.IsFunctionExpression(node) || ast.IsFunctionDeclaration(node) {
			name := node.Name()
			return name != nil && name.Text() == target
		}
		return false
	}
	if ast.IsBlock(node) {
		for _, statement := range node.AsBlock().Statements.Nodes {
			if statementDeclaresIdentifier(statement, target) {
				return true
			}
		}
		return false
	}
	if ast.IsForStatement(node) || ast.IsForOfStatement(node) || ast.IsForInStatement(node) {
		initializer := node.Initializer()
		return initializer != nil && ast.IsVariableDeclarationList(initializer) && variableListDeclaresIdentifier(initializer, target)
	}
	if ast.IsCatchClause(node) {
		declaration := node.AsCatchClause().VariableDeclaration
		return declaration != nil && bindingDeclaresIdentifier(declaration.Name(), target)
	}
	return false
}

func isShadowedInExpression(identifier *ast.Node) bool {
	target := identifier.Text()
	for current := identifier.Parent; current != nil; current = current.Parent {
		if scopeDeclaresIdentifier(current, target) {
			return true
		}
	}
	return false
}

func setHas(set *jskit.Set[string], value string) bool {
	return set != nil && set.Has(value)
}

func isShadowed(identifier *ast.Node, shadowed *jskit.Set[string]) bool {
	return (shadowed != nil && (shadowed.Has(identifier.Text()) || shadowed.Has(template.UnknownVueBinding))) ||
		isShadowedInExpression(identifier)
}

// readsQuery: `$route.query.next`, `route.query.next` after `const route = useRoute()`, and SvelteKit
// `$page.url.searchParams.get('next')` / `page.url.searchParams.get('next')`.
func readsQuery(node *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) bool {
	root, path := rootAndPath(node)
	if root == nil || isShadowed(root, shadowed) {
		return false
	}
	if evidence.IsSvelte {
		joined := strings.Join(path, ".")
		return setHas(evidence.SveltePageNames, root.Text()) &&
			(joined == "url.searchParams.get" || joined == "url.searchParams.getAll")
	}
	isRoute := root.Text() == "$route" || setHas(evidence.RouteNames, root.Text())
	return isRoute && len(path) > 0 && path[0] == "query"
}

// calleeName is the name of a call's callee; the second result is false where the TypeScript returns undefined.
func calleeName(call *ast.Node) (string, bool) {
	callee := skipOuterExpressions(call.AsCallExpression().Expression)
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

func combine(sources ...source) source {
	for _, current := range sources {
		if current == sourceQuery {
			return sourceQuery
		}
	}
	for _, current := range sources {
		if current != sourceSafe {
			return sourceUnknown
		}
	}
	return sourceSafe
}

// literalAlternatives are the constant starts an expression can have; the second result is false where the
// TypeScript returns undefined.
func literalAlternatives(expression *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) ([]string, bool) {
	alternatives := []string{}
	pending := []*ast.Node{expression}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		value := skipOuterExpressions(next)
		if piece, found := literalPrefixPiece(value, evidence, shadowed); found {
			alternatives = append(alternatives, piece)
		} else if ast.IsConditionalExpression(value) {
			conditional := value.AsConditionalExpression()
			pending = append(pending, conditional.WhenTrue, conditional.WhenFalse)
		} else {
			return nil, false
		}
	}
	return alternatives, true
}

func openPrefixes(prefixes []string, literals []string) []string {
	open := jskit.NewSet[string]()
	// Keep only canonical prefixes of the recognized schemes. This bounds the number of live branches.
	for _, literal := range literals {
		for _, prefix := range prefixes {
			if next, found := openSchemePrefix(prefix + literal); found {
				open.Add(next)
			}
		}
	}
	return open.Values()
}

func anyNonEmpty(values []string) bool {
	for _, value := range values {
		if value != "" {
			return true
		}
	}
	return false
}

func sourceAfterPrefixes(prefixes []string, value *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) source {
	current := leadingSource(value, evidence, shadowed)
	if anyNonEmpty(prefixes) {
		return combine(sourceUnknown, current)
	}
	return current
}

// settledSource: an empty SvelteKit base leaves the written text to decide the scheme, so a complete script scheme at
// the end of a constant expression is still a script URL.
func settledSource(prefixes []string) source {
	for _, prefix := range prefixes {
		for _, scriptStart := range scriptUrlStarts {
			if prefix == scriptStart {
				return sourceUnknown
			}
		}
	}
	return sourceSafe
}

// literalPrefixPiece: a configured base or assets prefix starts with a slash, but the default can be empty. The second
// result is false where the TypeScript returns undefined.
func literalPrefixPiece(value *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) (string, bool) {
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if ast.IsIdentifier(value) && setHas(evidence.SvelteBaseNames, value.Text()) && !isShadowed(value, shadowed) {
		return "", true
	}
	return "", false
}

func templateSource(node *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) source {
	expression := node.AsTemplateExpression()
	prefixes := openPrefixes([]string{""}, []string{expression.Head.Text()})
	for _, spanNode := range expression.TemplateSpans.Nodes {
		span := spanNode.AsTemplateSpan()
		if len(prefixes) == 0 {
			return sourceSafe
		}
		literals, found := literalAlternatives(span.Expression, evidence, shadowed)
		if !found {
			return sourceAfterPrefixes(prefixes, span.Expression, evidence, shadowed)
		}
		prefixes = openPrefixes(openPrefixes(prefixes, literals), []string{span.Literal.Text()})
	}
	return settledSource(prefixes)
}

func concatenationSource(node *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) source {
	pending := []*ast.Node{node}
	prefixes := []string{""}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		inner := skipOuterExpressions(next)
		if ast.IsBinaryExpression(inner) && inner.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
			binary := inner.AsBinaryExpression()
			pending = append(pending, binary.Right, binary.Left)
			continue
		}
		literals, found := literalAlternatives(inner, evidence, shadowed)
		if !found {
			return sourceAfterPrefixes(prefixes, inner, evidence, shadowed)
		}
		prefixes = openPrefixes(prefixes, literals)
		if len(prefixes) == 0 {
			return sourceSafe
		}
	}
	return settledSource(prefixes)
}

// leadingSource is what decides the start of the bound value: a constant start, a route query read, or something
// unknown.
func leadingSource(node *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) source {
	value := skipOuterExpressions(node)
	if ast.IsStringLiteralLike(value) {
		return sourceSafe
	}
	if ast.IsTemplateExpression(value) {
		return templateSource(value, evidence, shadowed)
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return combine(
			leadingSource(conditional.WhenTrue, evidence, shadowed),
			leadingSource(conditional.WhenFalse, evidence, shadowed),
		)
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		return concatenationSource(value, evidence, shadowed)
	}
	if ast.IsBinaryExpression(value) {
		return combine(leadingSource(value.AsBinaryExpression().Left, evidence, shadowed), sourceUnknown)
	}
	if readsQuery(value, evidence, shadowed) {
		return sourceQuery
	}
	if ast.IsCallExpression(value) {
		return callSource(value, evidence, shadowed)
	}
	if ast.IsIdentifier(value) &&
		setHas(evidence.PathHelpers, value.Text()) &&
		!setHas(evidence.SvelteAssetNames, value.Text()) &&
		!isShadowed(value, shadowed) {
		return sourceSafe
	}
	if isConstantOrRouterLink(value) {
		return sourceSafe
	}
	return sourceUnknown
}

// isConstantOrRouterLink: `DOCS_URL` or `links.PRICING_URL` names a module constant, and `router.resolve(to).href` an
// in-app route.
func isConstantOrRouterLink(value *ast.Node) bool {
	name := ""
	if ast.IsIdentifier(value) {
		name = value.Text()
	} else if ast.IsPropertyAccessExpression(value) {
		name = value.Name().Text()
	}
	if constantNamePattern.Test(name) && !strings.HasSuffix(name, "\n") {
		return true
	}
	if !ast.IsPropertyAccessExpression(value) || name != "href" {
		return false
	}
	receiver := skipOuterExpressions(value.AsPropertyAccessExpression().Expression)
	if !ast.IsCallExpression(receiver) {
		return false
	}
	callee, found := calleeName(receiver)
	return found && callee == "resolve"
}

func callSource(call *ast.Node, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) source {
	name, found := calleeName(call)
	if !found {
		return sourceUnknown
	}
	if safeCallPattern.Test(name) && !strings.HasSuffix(name, "\n") {
		return sourceSafe
	}
	callExpression := call.AsCallExpression()
	callee := skipOuterExpressions(callExpression.Expression)
	var firstArgument *ast.Node
	if callExpression.Arguments != nil && len(callExpression.Arguments.Nodes) > 0 {
		firstArgument = callExpression.Arguments.Nodes[0]
	}
	if ast.IsIdentifier(callee) && setHas(evidence.PathHelpers, callee.Text()) && !isShadowed(callee, shadowed) {
		if setHas(evidence.SvelteAssetNames, callee.Text()) {
			if firstArgument != nil {
				return leadingSource(firstArgument, evidence, shadowed)
			}
			return sourceUnknown
		}
		return sourceSafe
	}
	if translationCalls.Has(name) {
		if firstArgument != nil {
			return leadingSource(firstArgument, evidence, shadowed)
		}
		return sourceUnknown
	}
	receiver := firstArgument
	if ast.IsPropertyAccessExpression(callExpression.Expression) {
		receiver = callExpression.Expression.AsPropertyAccessExpression().Expression
	}
	if prefixKeepingCalls.Has(name) && receiver != nil {
		return leadingSource(receiver, evidence, shadowed)
	}
	return sourceUnknown
}

// svelteSource: Svelte decodes literal text chunks independently from their interpolations.
func svelteSource(value string, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) source {
	text := unquoted(value)
	if !strings.Contains(text, "{") {
		return sourceNone
	}
	prefixes := []string{""}
	start := 0
	for open := strings.Index(text, "{"); open != -1; {
		prefixes = openPrefixes(prefixes, []string{template.DecodeSvelteAttributePrefix(text[start:open])})
		if len(prefixes) == 0 {
			return sourceSafe
		}
		closeIndex := svelteBraceEnd(text, open)
		var expression *ast.Node
		if closeIndex != -1 {
			expression = parseExpression(text[open+1 : closeIndex])
		}
		if expression == nil {
			return sourceUnreadable
		}
		literals, found := literalAlternatives(expression, evidence, shadowed)
		if !found {
			return sourceAfterPrefixes(prefixes, expression, evidence, shadowed)
		}
		prefixes = openPrefixes(prefixes, literals)
		start = closeIndex + 1
		next := strings.Index(text[start:], "{")
		if next == -1 {
			break
		}
		open = start + next
	}
	if start < len(text) {
		prefixes = openPrefixes(prefixes, []string{template.DecodeSvelteAttributePrefix(text[start:])})
	}
	return settledSource(prefixes)
}

func vueSource(value string, evidence filesreview.ComponentEvidence, shadowed *jskit.Set[string]) source {
	decoded, complete := template.DecodeVueExpression(unquoted(value))
	if !complete {
		return sourceNone
	}
	expression := parseExpression(decoded)
	if expression == nil {
		return sourceNone
	}
	return leadingSource(expression, evidence, shadowed)
}

// urlBinding is the `{ name, value }` of an attribute that binds a URL; ok is false where the TypeScript returns
// undefined.
func urlBinding(attribute *rawAttribute, isSvelte bool) (name string, value string, ok bool) {
	if isSvelte {
		if match := svelteShorthand.Exec(attribute.name); match != nil {
			shorthand, _ := match.Group(1)
			return jskit.ToLowerCase(shorthand), "{" + shorthand + "}", true
		}
		if !attribute.hasValue {
			return "", "", false
		}
		return jskit.ToLowerCase(attribute.name), attribute.value, true
	}
	// `.href` is the Vue shorthand for `v-bind:href.prop`, so it sets the DOM property that navigates all the same.
	match := vueBindingPattern.Exec(attribute.name)
	if match == nil {
		match = vuePropBindingPattern.Exec(attribute.name)
	}
	if match == nil {
		return "", "", false
	}
	bound, _ := match.Group(1)
	if bound == "" || !attribute.hasValue {
		return "", "", false
	}
	return jskit.ToLowerCase(bound), attribute.value, true
}

type definitionKind int

const (
	definitionData definitionKind = iota
	definitionMethod
	definitionAccessor
)

// literalDefinition is one own property of a literal attribute spread as the spread reads it: a data property carries
// its value, a method copies as a function, and an accessor calls the getter its last definition keeps.
type literalDefinition struct {
	kind       definitionKind
	value      *ast.Node
	getter     bool
	rawKey     string
	firstIndex int
}

// literalKeyName is the key a property name stands for; the second result is false where the TypeScript returns
// undefined.
func literalKeyName(name *ast.Node) (string, bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) {
		return name.Text(), true
	}
	// A numeric key names the same own property as its decimal string, so `{ 0: value }` is readable.
	if ast.IsNumericLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

func isArrayIndexKey(key string) bool {
	if key != "0" && !(arrayIndexPattern.Test(key) && !strings.HasSuffix(key, "\n")) {
		return false
	}
	number, ok := jskit.ToNumber(key)
	return ok && number < 0xffffffff
}

// literalSpreadProperties is what a literal spread supplies: the URL values it copies and every URL key it defines,
// whichever value kind supplies it.
type literalSpreadProperties struct {
	properties  *jskit.Map[string, *ast.Node]
	definedKeys *jskit.Set[string]
}

func spreadPropertiesOf(expression *ast.Node) *literalSpreadProperties {
	object := skipOuterExpressions(expression)
	if !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	definitions := jskit.NewMap[string, literalDefinition]()
	for _, property := range object.AsObjectLiteralExpression().Properties.Nodes {
		var kind definitionKind
		var value *ast.Node
		switch {
		case ast.IsMethodDeclaration(property):
			kind = definitionMethod
		case ast.IsGetAccessorDeclaration(property) || ast.IsSetAccessorDeclaration(property):
			kind = definitionAccessor
		case ast.IsPropertyAssignment(property):
			kind = definitionData
			value = property.AsPropertyAssignment().Initializer
		case ast.IsShorthandPropertyAssignment(property):
			kind = definitionData
			value = property.Name()
		default:
			return nil
		}
		key, found := literalKeyName(property.Name())
		if !found {
			return nil
		}
		previous, hadPrevious := definitions.Get(key)
		// A key keeps the position of its first definition, which orders the own keys the spread reads. The last
		// definition supplies the value: a data property or method replaces an accessor, while a getter and setter
		// pair stays one accessor property, and a later getter or setter replaces only its own half.
		replacedGetter := hadPrevious && previous.kind == definitionAccessor && previous.getter
		firstIndex := definitions.Len()
		if hadPrevious {
			firstIndex = previous.firstIndex
		}
		definitions.Set(key, literalDefinition{
			kind:       kind,
			value:      value,
			getter:     kind == definitionAccessor && (ast.IsGetAccessorDeclaration(property) || replacedGetter),
			rawKey:     key,
			firstIndex: firstIndex,
		})
	}
	// A spread calls a surviving getter as it reads the key, so a getter that runs before a URL property can replace
	// its value before the spread copies it. Array-index keys are read first, in ascending order, then the string keys.
	indexGetterRead := false
	var stringGetterIndexes []int
	definitions.Each(func(key string, definition literalDefinition) {
		if definition.kind != definitionAccessor || !definition.getter {
			return
		}
		if isArrayIndexKey(key) {
			indexGetterRead = true
		} else {
			stringGetterIndexes = append(stringGetterIndexes, definition.firstIndex)
		}
	})
	result := &literalSpreadProperties{properties: jskit.NewMap[string, *ast.Node](), definedKeys: jskit.NewSet[string]()}
	rawKeyByNormalized := jskit.NewMap[string, string]()
	failed := false
	definitions.Each(func(key string, definition literalDefinition) {
		if failed {
			return
		}
		normalized := jskit.ToLowerCase(key)
		if _, isUrlAttribute := urlAttributeTags[normalized]; !isUrlAttribute {
			return
		}
		// Different spellings of the same attribute can have framework-specific precedence.
		if previousRawKey, found := rawKeyByNormalized.Get(normalized); found && previousRawKey != definition.rawKey {
			failed = true
			return
		}
		rawKeyByNormalized.Set(normalized, definition.rawKey)
		// The spread writes every key it defines, so a later spread replaces an earlier explicit attribute even when
		// the value it copies is not a URL: a method copies as a function and a setter-only accessor reads as
		// undefined.
		result.definedKeys.Add(normalized)
		// A method copies as a function and a setter-only accessor reads as undefined, so neither supplies a URL.
		if definition.kind == definitionMethod || (definition.kind == definitionAccessor && !definition.getter) {
			return
		}
		getterRead := definition.kind == definitionAccessor || indexGetterRead
		for _, index := range stringGetterIndexes {
			if index < definition.firstIndex {
				getterRead = true
			}
		}
		if getterRead {
			result.properties.Set(normalized, nil)
		} else {
			result.properties.Set(normalized, definition.value)
		}
	})
	if failed {
		return nil
	}
	return result
}

// spreadOf is the single literal spread of an element and what it supplies.
type spreadOf struct {
	attribute *rawAttribute
	*literalSpreadProperties
}

func literalSpread(attributes []*rawAttribute, isSvelte bool) *spreadOf {
	var spreads []*rawAttribute
	for _, attribute := range attributes {
		if (isSvelte && svelteSpreadStart.Test(attribute.name)) || (!isSvelte && vueObjectBinding.Test(attribute.name)) {
			spreads = append(spreads, attribute)
		}
	}
	if len(spreads) != 1 {
		return nil
	}
	attribute := spreads[0]
	text := ""
	if isSvelte {
		stripped := svelteSpreadStart.Replace(attribute.name, func(*jsre.Match) string { return "" })
		text = stripped[:len(stripped)-1]
	} else if attribute.hasValue {
		if decoded, complete := template.DecodeVueExpression(unquoted(attribute.value)); complete {
			text = decoded
		}
	}
	if text == "" {
		return nil
	}
	expression := parseExpression(text)
	if expression == nil {
		return nil
	}
	properties := spreadPropertiesOf(expression)
	if properties == nil {
		return nil
	}
	return &spreadOf{attribute: attribute, literalSpreadProperties: properties}
}

// bindsVueProp reports whether the attribute is a Vue prop binding of the name.
func bindsVueProp(attribute *rawAttribute, name string) bool {
	if !attribute.hasValue {
		return false
	}
	match := vuePropBindingPattern.Exec(attribute.name)
	if match == nil {
		return false
	}
	bound, _ := match.Group(1)
	return jskit.ToLowerCase(bound) == name
}

func spreadCanBeOverridden(attributes []*rawAttribute, spread *rawAttribute, name string, isSvelte bool) bool {
	for _, attribute := range attributes {
		if attribute == spread || (isSvelte && attribute.offset < spread.offset) {
			continue
		}
		if !isSvelte && vueDynamicBinding.Test(attribute.name) {
			return true
		}
		if !isSvelte && bindsVueProp(attribute, name) {
			return true
		}
		if jskit.ToLowerCase(attribute.name) == name {
			return true
		}
		if bindingName, _, found := urlBinding(attribute, isSvelte); found && bindingName == name {
			return true
		}
	}
	return false
}

// elementUrlContext is one element's attributes and the file evidence the URL checks read for it.
type elementUrlContext struct {
	element    *template.MarkupElement
	attributes []*rawAttribute
	evidence   filesreview.ComponentEvidence
	starts     []int
	units      *secmisc.UnitText
	noteSkip   func(reason string)
}

// spreadCoversAttribute: Svelte applies attributes in source order, so a literal spread written after an attribute
// replaces its value, even when the spread defines the key as a method or a setter-only accessor instead of a URL
// value.
func spreadCoversAttribute(spread *spreadOf, attribute *rawAttribute, name string, isSvelte bool) bool {
	return isSvelte && spread != nil && spread.attribute.offset > attribute.offset && spread.definedKeys.Has(name)
}

func directUrlFindings(context *elementUrlContext) []model.FileFinding {
	spread := literalSpread(context.attributes, context.evidence.IsSvelte)
	findings := []model.FileFinding{}
	for _, attribute := range context.attributes {
		name, value, bound := urlBinding(attribute, context.evidence.IsSvelte)
		if !bound {
			continue
		}
		if tags, found := urlAttributeTags[name]; !found || !tags.Has(context.element.TagName) {
			continue
		}
		if spreadCoversAttribute(spread, attribute, name, context.evidence.IsSvelte) {
			continue
		}
		var resolved source
		if context.evidence.IsSvelte {
			resolved = svelteSource(value, context.evidence, context.element.ScopedNames)
		} else {
			resolved = vueSource(value, context.evidence, context.element.ScopedNames)
		}
		if resolved == sourceUnreadable {
			if context.noteSkip != nil {
				context.noteSkip("Svelte URL binding contains an unreadable expression.")
			}
			continue
		}
		if resolved != sourceNone && resolved != sourceSafe {
			findings = append(findings, context.finding(attribute, name, resolved))
		}
	}
	return findings
}

func spreadUrlFindings(spread *spreadOf, context *elementUrlContext) []model.FileFinding {
	findings := []model.FileFinding{}
	spread.properties.Each(func(name string, expression *ast.Node) {
		if tags, found := urlAttributeTags[name]; !found || !tags.Has(context.element.TagName) {
			return
		}
		if spreadCanBeOverridden(context.attributes, spread.attribute, name, context.evidence.IsSvelte) {
			return
		}
		resolved := sourceUnknown
		if expression != nil {
			resolved = leadingSource(expression, context.evidence, context.element.ScopedNames)
		}
		if resolved != sourceSafe {
			findings = append(findings, context.finding(spread.attribute, name, resolved))
		}
	})
	return findings
}

// elementUrlFindings are the URL bindings of one element: its written attributes plus the URL properties of a single
// literal spread.
// The context's attributes are read here, from the source text.
func elementUrlFindings(context *elementUrlContext, text string) []model.FileFinding {
	lineStart := context.starts[context.element.Line-1]
	start := context.units.ByteOffset(context.units.UnitOffset(0, lineStart) + context.element.Column - 1)
	attributes, unclosedBrace := openingAttributes(text, start)
	if unclosedBrace {
		if context.evidence.IsSvelte && context.noteSkip != nil {
			context.noteSkip("Unclosed Svelte attribute expression prevents URL binding analysis.")
		}
		return []model.FileFinding{}
	}
	context.attributes = attributes
	spread := literalSpread(attributes, context.evidence.IsSvelte)
	if spread == nil {
		return directUrlFindings(context)
	}
	return append(directUrlFindings(context), spreadUrlFindings(spread, context)...)
}

// urlElements are the intrinsic elements of the tree in document order, skipping `v-pre` subtrees.
func urlElements(elements []*template.MarkupElement) []*template.MarkupElement {
	var collected []*template.MarkupElement
	for _, element := range elements {
		if element.VuePre {
			continue
		}
		if element.IsIntrinsic {
			collected = append(collected, element)
		}
		collected = append(collected, urlElements(element.Children)...)
	}
	return collected
}

func (context *elementUrlContext) finding(attribute *rawAttribute, name string, resolved source) model.FileFinding {
	origin := "A bound value"
	if resolved == sourceQuery {
		origin = "The route query"
	}
	lineIndex := tsx.LineIndex(context.starts, attribute.offset)
	lineStart := context.starts[lineIndex]
	column := context.units.UnitOffset(0, attribute.offset) - context.units.UnitOffset(0, lineStart) + 1
	finding := rule.EmptyFinding().Set("ruleId", templateUrlRule).Set("line", lineIndex+1).Set("column", column).
		Set("message", origin+" decides the scheme of `"+name+"`, so a `javascript:` URL runs script when the link or form is used (XSS). Allow only http(s) or relative URLs before binding it.")
	finding.SetIf(resolved == sourceUnknown, "contextualReason", "The value source could not be traced from the template, so it may already be a safe URL.")
	return finding
}

// readDocument reads the markup of the file; nil where the TypeScript returns undefined. An error that means "this
// template cannot be read" is noted and turns into nil; any other panic goes on.
func readDocument(fileSystem vfs.FS, file string, text string, noteSkip func(reason string), observers *template.TemplateObservers) (document *template.MarkupDocument) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		message := ""
		switch unreadable := recovered.(type) {
		case *template.TemplateBraceBudgetError:
			message = unreadable.Error()
		case *template.TemplateNestingLimitError:
			message = unreadable.Error()
		case *coreautofocustemplate.UnsupportedVuePreprocessorError:
			message = unreadable.Error()
		case *coreautofocustemplate.UnterminatedVueComponentError:
			message = unreadable.Error()
		default:
			panic(recovered)
		}
		if noteSkip != nil {
			noteSkip(message)
		}
		document = nil
	}()
	if strings.HasSuffix(jskit.ToLowerCase(file), ".vue") {
		return coreautofocustemplate.ReadVueTemplate(file, text, &coreautofocustemplate.VueTemplateOptions{ReportMalformed: true})
	}
	return coreautofocustemplate.MarkupDocument(fileSystem, file, text, observers)
}

// CheckTemplateUrlBindings is checkTemplateUrlBindings. noteSkip is nil when undefined; fileSystem serves the sibling
// reads of markupDocument.
func CheckTemplateUrlBindings(fileSystem vfs.FS, file string, text string, noteSkip func(reason string)) (findings []model.FileFinding) {
	if !urlAttributeHint.Test(text) {
		return []model.FileFinding{}
	}
	// A Svelte component that imports `$app/*` needs its script blocks for the path-helper evidence, so collect them
	// during the markup parse the URL checks already need instead of tokenizing the file a second time.
	scriptBlocks := []filesreview.SvelteScriptBlock{}
	collectsScripts := strings.HasSuffix(jskit.ToLowerCase(file), ".svelte") && strings.Contains(text, "$app/")
	observers := &template.TemplateObservers{
		OnBudgetExceeded: func(reason string) {
			// Earlier links remain reviewable, but a later script could shadow an imported helper.
			scriptBlocks = scriptBlocks[:0]
			if noteSkip != nil {
				noteSkip(reason)
			}
		},
	}
	if collectsScripts {
		observers.Script = filesreview.SvelteScriptObserver(&scriptBlocks)
	}
	document := readDocument(fileSystem, file, text, noteSkip, observers)
	if document == nil {
		return []model.FileFinding{}
	}
	var collected []filesreview.SvelteScriptBlock
	if collectsScripts {
		collected = scriptBlocks
	}
	evidence := filesreview.TemplateUrlEvidenceComponentEvidence(file, text, collected)
	starts := tsx.NewlineStarts(text)
	units := secmisc.NewUnitText(text)
	findings = []model.FileFinding{}
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		budget, isBudget := recovered.(*template.TemplateBraceBudgetError)
		if !isBudget {
			panic(recovered)
		}
		if noteSkip != nil {
			noteSkip(budget.Error())
		}
	}()
	for _, element := range urlElements(document.Roots) {
		context := &elementUrlContext{element: element, evidence: evidence, starts: starts, units: units, noteSkip: noteSkip}
		findings = append(findings, elementUrlFindings(context, text)...)
	}
	return findings
}

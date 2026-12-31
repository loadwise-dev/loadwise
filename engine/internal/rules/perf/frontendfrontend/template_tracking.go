package frontendfrontend

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendjsx"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var member = jsre.MustCompile(`^([$\w]+)\.([$A-Z_a-z][$\w]*)$`, "")
var vueAlias = jsre.MustCompile(`^\s*(?:\(\s*([$A-Z_a-z][$\w]*)(?:\s*,\s*[$A-Z_a-z][$\w]*){0,2}\s*\)|([$A-Z_a-z][$\w]*))\s+(?:in|of)\s+\S`, "")
var angularAlias = jsre.MustCompile(`^\s*let\s+([$A-Z_a-z][$\w]*)\s+of\s+([$A-Z_a-z][$\w]*)(?=\s*(?:;|$))`, "")
var vueIdBindings = jskit.NewSet(":id", "v-bind:id")
var angularAttributeIdBindings = jskit.NewSet("[attr.id]")
var angularIdBindings = jskit.NewSet("[id]", "[attr.id]")

// attributeWindow is the `text.slice(end, end + 100)` that must reach the end of the opening tag.
const attributeWindow = 100

// attributeNameStop holds the characters a name stops at besides whitespace: `[^\s"'<>/=]`.
const attributeNameStop = "\"'<>/="

// unquotedValueStop holds the characters an unquoted value stops at besides whitespace: `[^\s"'=<>\x60]`.
const unquotedValueStop = "\"'=<>`"

func isWordByte(character byte) bool {
	return character == '_' || (character >= '0' && character <= '9') || (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// skipWhitespace is `\s*` at a byte offset.
func skipWhitespace(text string, position int) int {
	for position < len(text) {
		character, size := utf8.DecodeRuneInString(text[position:])
		if !jskit.IsWhitespace(character) {
			break
		}
		position += size
	}
	return position
}

// skipUntilStop consumes the characters that are neither whitespace nor one of the stop characters: `[^\s<stop>]*`.
func skipUntilStop(text string, position int, stops string) int {
	for position < len(text) {
		character, size := utf8.DecodeRuneInString(text[position:])
		if jskit.IsWhitespace(character) || (character < utf8.RuneSelf && strings.IndexByte(stops, byte(character)) != -1) {
			break
		}
		position += size
	}
	return position
}

// scanTag is the sticky `/<[\w:.-]+/y` at `start`: the end of the match, or -1.
func scanTag(text string, start int) int {
	if start < 0 || start >= len(text) || text[start] != '<' {
		return -1
	}
	position := start + 1
	for position < len(text) && (isWordByte(text[position]) || text[position] == ':' || text[position] == '.' || text[position] == '-') {
		position++
	}
	if position == start+1 {
		return -1
	}
	return position
}

// scanAttribute is the sticky `/\s+([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>\x60]+)))?/y` at
// `position`; ok is false when it does not match there. A value that cannot be matched leaves the group out, so the
// attribute keeps only its name.
func scanAttribute(text string, position int) (attribute frontendjsx.Attribute, ok bool) {
	nameStart := skipWhitespace(text, position)
	if nameStart == position {
		return attribute, false
	}
	nameEnd := skipUntilStop(text, nameStart, attributeNameStop)
	if nameEnd == nameStart {
		return attribute, false
	}
	attribute = frontendjsx.Attribute{Name: text[nameStart:nameEnd], Start: nameStart, End: nameEnd}
	assignment := skipWhitespace(text, nameEnd)
	if assignment >= len(text) || text[assignment] != '=' {
		return attribute, true
	}
	valueStart := skipWhitespace(text, assignment+1)
	if valueStart >= len(text) {
		return attribute, true
	}
	switch quote := text[valueStart]; quote {
	case '"', '\'':
		closing := strings.IndexByte(text[valueStart+1:], quote)
		if closing == -1 {
			return attribute, true
		}
		value := text[valueStart+1 : valueStart+1+closing]
		attribute.Value = &value
		attribute.End = valueStart + 1 + closing + 1
	default:
		valueEnd := skipUntilStop(text, valueStart, unquotedValueStop)
		if valueEnd == valueStart {
			return attribute, true
		}
		value := text[valueStart:valueEnd]
		attribute.Value = &value
		attribute.End = valueEnd
	}
	return attribute, true
}

// closesOpeningTag is `/^\s*\/?>/.test(text.slice(end, end + 100))`.
func closesOpeningTag(text string, end int) bool {
	units := 0
	position := end
	for position < len(text) && units < attributeWindow {
		character, size := utf8.DecodeRuneInString(text[position:])
		if !jskit.IsWhitespace(character) {
			break
		}
		position += size
		units++
	}
	if position >= len(text) || units >= attributeWindow {
		return false
	}
	if text[position] == '/' {
		position++
		units++
	}
	return position < len(text) && units < attributeWindow && text[position] == '>'
}

// elementStart is `starts[element.line - 1] + element.column - 1` as a byte offset: the column counts UTF-16 units.
func elementStart(text string, element *template.MarkupElement, starts []int) int {
	lineStart := 0
	if element.Line-1 >= 0 && element.Line-1 < len(starts) {
		lineStart = min(starts[element.Line-1], len(text))
	}
	return lineStart + tsx.ByteOffset(text[lineStart:], element.Column-1)
}

func openingAttributes(document *template.MarkupDocument, element *template.MarkupElement, starts []int) []frontendjsx.Attribute {
	text := document.Text
	start := elementStart(text, element, starts)
	tagEnd := scanTag(text, start)
	if tagEnd == -1 {
		return nil
	}
	var attributes []frontendjsx.Attribute
	position := tagEnd
	for {
		attribute, ok := scanAttribute(text, position)
		if !ok {
			break
		}
		attributes = append(attributes, attribute)
		position = attribute.End
	}
	end := tagEnd
	if len(attributes) > 0 {
		end = attributes[len(attributes)-1].End
	}
	if closesOpeningTag(text, end) {
		return attributes
	}
	return nil
}

// ReadAttributes: the Vue rules each read every opening tag, so parse each one once per scan.
func attributeReader(document *template.MarkupDocument, starts []int) frontendjsx.ReadAttributes {
	parsed := map[*template.MarkupElement][]frontendjsx.Attribute{}
	return func(element *template.MarkupElement) []frontendjsx.Attribute {
		attributes, cached := parsed[element]
		if !cached {
			attributes = openingAttributes(document, element, starts)
			parsed[element] = attributes
		}
		return attributes
	}
}

// identity is the `{ binding, property }` object of explicitIdentity.
type identity struct {
	binding  string
	property string
}

func attributesNamed(attributes []frontendjsx.Attribute, names *jskit.Set[string]) []frontendjsx.Attribute {
	var named []frontendjsx.Attribute
	for _, attribute := range attributes {
		if names.Has(attribute.Name) {
			named = append(named, attribute)
		}
	}
	return named
}

// explicitIdentity returns nil where the TS returns undefined. alias is "" for an undefined alias.
func explicitIdentity(attributes []frontendjsx.Attribute, names *jskit.Set[string], alias string) *identity {
	if alias == "" {
		return nil
	}
	ids := attributesNamed(attributes, names)
	if len(ids) != 1 || ids[0].Value == nil {
		return nil
	}
	binding := jskit.Trim(*ids[0].Value)
	if binding == "" {
		return nil
	}
	match := member.Exec(binding)
	if match == nil {
		return nil
	}
	if match.Groups[1] == alias {
		return &identity{binding: match.Groups[0], property: match.Groups[2]}
	}
	return nil
}

// lineStarts: the offsets (bytes) where each line begins, breaking at `\r\n`, `\r` and `\n`.
func lineStarts(text string) []int {
	starts := []int{0}
	for index := 0; index < len(text); index++ {
		switch text[index] {
		case '\r':
			if index+1 < len(text) && text[index+1] == '\n' {
				index++
			}
			starts = append(starts, index+1)
		case '\n':
			starts = append(starts, index+1)
		}
	}
	return starts
}

// loopPreview is the `{ binding, end }` preview of a `v-for` loop; end is a byte offset.
type loopPreview struct {
	binding string
	end     int
}

// vueLoop is one value yielded by vueLoops.
type vueLoop struct {
	line    int
	column  int
	preview *loopPreview

	statefulRows bool
}

var keyAttribute = jsre.MustCompile(`^(?::|v-bind:)key(?:\.|$)`, "")
var spreadBinding = jsre.MustCompile(`^v-bind(?:\.|$)|^(?::|v-bind:)\[`, "")

// locate is the `{ line, column }` of a byte offset that starts searching at the element's own line: the line moves
// down while the next line still starts at or before the offset. The column counts UTF-16 units.
func locate(text string, starts []int, firstLine int, offset int) frontendjsx.LineColumn {
	line := firstLine
	for line < len(starts) && starts[line] <= offset {
		line++
	}
	lineStart := 0
	if line-1 >= 0 && line-1 < len(starts) {
		lineStart = starts[line-1]
	}
	column := offset - lineStart + 1
	if lineStart <= offset && offset <= len(text) {
		column = tsx.UTF16Len(text[lineStart:offset]) + 1
	}
	return frontendjsx.LineColumn{Line: line, Column: column}
}

// vueLoopIdentity is the identity field a plain element's v-for alias offers as a key, if any.
func vueLoopIdentity(element *template.MarkupElement, attributes []frontendjsx.Attribute, loopValue *string) *identity {
	var match *jsre.Match
	if loopValue != nil {
		match = vueAlias.Exec(*loopValue)
	}
	if !element.IsIntrinsic ||
		element.TagName == "template" ||
		element.TagName == "component" ||
		element.HasSpreadAttributes ||
		match == nil {
		return nil
	}
	alias, hasAlias := match.Group(1)
	if !hasAlias {
		alias, _ = match.Group(2)
	}
	return explicitIdentity(attributes, vueIdBindings, alias)
}

func vueLoops(text string, elements []*template.MarkupElement, readAttributes frontendjsx.ReadAttributes, starts []int, numeric *jskit.Set[string]) []vueLoop {
	var found []vueLoop
	for _, element := range elements {
		if element.VuePre {
			continue
		}
		attributes := readAttributes(element)
		var loops []frontendjsx.Attribute
		hasKey := false
		mayBindKey := false
		for _, attribute := range attributes {
			if attribute.Name == "v-for" {
				loops = append(loops, attribute)
			}
			if attribute.Name == "key" || keyAttribute.Test(attribute.Name) {
				hasKey = true
			}
			if spreadBinding.Test(attribute.Name) {
				mayBindKey = true
			}
		}
		if len(loops) == 1 && !hasKey && !mayBindKey {
			loop := loops[0]
			loopIdentity := vueLoopIdentity(element, attributes, loop.Value)
			position := locate(text, starts, element.Line, loop.Start)
			var preview *loopPreview
			if loopIdentity != nil {
				preview = &loopPreview{binding: loopIdentity.binding, end: loop.End}
			}
			found = append(found, vueLoop{line: position.Line, column: position.Column, preview: preview, statefulRows: !repeatsFixedList(loop.Value, numeric) && holdsComponentState(element)})
		}
		found = append(found, vueLoops(text, element.Children, readAttributes, starts, numeric)...)
	}
	return found
}

// The left side of `v-for`: `item`, `(item, index)`, `{ id, name }` or `({ id }, index)`.
var vueLoopTarget = jsre.MustCompile(`^\s*(\([^)]*\)|\{[^}]*\}|\[[^\]]*\]|[$A-Z_a-z][$\w]*)\s+(?:in|of)\s`, "")

// repeatsFixedList reports `n in 5`, `n in [1, 2]` or a const number: such rows never move, so they keep their state.
func repeatsFixedList(loop *string, numeric *jskit.Set[string]) bool {
	if loop == nil {
		return false
	}
	target := vueLoopTarget.Exec(*loop)
	if target == nil {
		return false
	}
	source := jskit.Trim((*loop)[target.Index+len(target.Groups[0]):])
	return collections.IsFixedList(source) || numeric.Has(source)
}

// A binding name, not a destructured property key (`{ id: key }` binds `key`).
var bindingName = jsre.MustCompile(`(?<![$\w])[$A-Z_a-z][$\w]*(?![$\w])(?!\s*:)`, "g")
var quotedText = jsre.MustCompile("'(?:\\\\[\\s\\S]|[^'\\\\])*'|\"(?:\\\\[\\s\\S]|[^\"\\\\])*\"|`(?:\\\\[\\s\\S]|[^`\\\\])*`", "g")
var quotedTextRules = []jsre.Closable{
	jsre.EscapedQuote('\'', '@', false), jsre.EscapedQuote('"', '@', false), jsre.EscapedQuote('`', '@', false),
}

// A destructuring default such as `= fallback` in `{ id: rowId = fallback }`: it reads a name and binds none.
var destructuringDefault = jsre.MustCompile(`=[^,)\]}]*`, "g")

// The parameters of an arrow callback: `item =>` or `(item, index) =>`.
var arrowParameters = jsre.MustCompile(`(\([^()]*\)|(?<![$\w])[$A-Z_a-z][$\w]*)\s*=>`, "g")

// Angular and Vue use the same delimiters. Stop at an unmatched opening instead of retrying every later opening.
func InterpolationExpressions(markup string) []string {
	expressions := []string{}
	start := strings.Index(markup, "{{")
	for start != -1 {
		end := strings.Index(markup[start+2:], "}}")
		if end == -1 {
			break
		}
		end += start + 2
		expressions = append(expressions, markup[start+2:end])
		next := strings.Index(markup[end+2:], "{{")
		if next == -1 {
			start = -1
		} else {
			start = end + 2 + next
		}
	}
	return expressions
}

func attributePosition(text string, element *template.MarkupElement, attribute frontendjsx.Attribute, starts []int) frontendjsx.LineColumn {
	return locate(text, starts, element.Line, attribute.Start)
}

// Where an arrow callback body that starts at `start` ends: the first unmatched closer or top-level comma.
func callbackEnd(text string, start int) int {
	depth := 0
	for index := start; index < len(text); index++ {
		character := text[index]
		if strings.IndexByte("([{", character) != -1 {
			depth++
		} else if strings.IndexByte(")]}", character) != -1 && depthAtClose(&depth) {
			return index
		} else if character == ',' && depth == 0 {
			return index
		}
	}
	return len(text)
}

// depthAtClose is `depth-- === 0`: true when the depth was zero, and the depth drops either way.
func depthAtClose(depth *int) bool {
	wasZero := *depth == 0
	*depth--
	return wasZero
}

// Blanks out callbacks such as `other.some(item => item.active)` whose parameter shadows `alias`: their reads of
// that name are not the loop variable. Blanking instead of cutting keeps the later match offsets valid.
func withoutShadowingCallbacks(expression string, alias string) string {
	result := expression
	for _, match := range arrowParameters.All(expression) {
		if !slices.Contains(bindingNames(match.Groups[1]), alias) {
			continue
		}
		end := callbackEnd(expression, match.Index+len(match.Groups[0]))
		result = result[:match.Index] + strings.Repeat(" ", end-match.Index) + result[end:]
	}
	return result
}

// bindingNames is `text.match(bindingName) ?? []`.
func bindingNames(text string) []string {
	var names []string
	for _, match := range bindingName.All(text) {
		names = append(names, match.Groups[0])
	}
	return names
}

// A key such as `item` in `{ item: true }` names a property and reads nothing; the shorthand `{ item }` is a read.
var objectKeyBefore = jsre.MustCompile(`[{,]\s*$`, "")
var objectKeyAfter = jsre.MustCompile(`^\s*:`, "")
var loopVariableRead = jsre.MustCompile(`(?<![.\w$])[$A-Z_a-z][$\w]*(?![\w$])`, "g")

func isObjectKey(text string, start int, length int) bool {
	return objectKeyBefore.Test(text[:start]) && objectKeyAfter.Test(text[start+length:])
}

func readsLoopVariable(loop frontendjsx.Attribute, condition frontendjsx.Attribute) bool {
	var target *jsre.Match
	if loop.Value != nil {
		target = vueLoopTarget.Exec(*loop.Value)
	}
	if target == nil || condition.Value == nil || *condition.Value == "" {
		return false
	}
	withoutDefaults := destructuringDefault.Replace(target.Groups[1], func(match *jsre.Match) string { return "" })
	aliases := bindingNames(withoutDefaults)
	expression := quotedText.ReplaceClosable(*condition.Value, func(*jsre.Match) string { return "''" }, quotedTextRules...)
	for _, alias := range aliases {
		if !strings.Contains(expression, alias) {
			continue
		}
		visible := withoutShadowingCallbacks(expression, alias)
		for _, match := range loopVariableRead.All(visible) {
			if match.Groups[0] == alias && !isObjectKey(visible, match.Index, len(alias)) {
				return true
			}
		}
	}
	return false
}

// `<li v-for="order in orders" v-if="order.paid">`: a per-item filter on the loop element itself.
func vueFilteredLoops(text string, elements []*template.MarkupElement, readAttributes frontendjsx.ReadAttributes, starts []int) []frontendjsx.LineColumn {
	var found []frontendjsx.LineColumn
	for _, element := range elements {
		if element.VuePre {
			continue
		}
		attributes := readAttributes(element)
		var loops []frontendjsx.Attribute
		var condition *frontendjsx.Attribute
		for index, attribute := range attributes {
			if attribute.Name == "v-for" {
				loops = append(loops, attribute)
			}
			if condition == nil && attribute.Name == "v-if" {
				condition = &attributes[index]
			}
		}
		if len(loops) == 1 && condition != nil && readsLoopVariable(loops[0], *condition) {
			found = append(found, attributePosition(text, element, *condition, starts))
		}
		found = append(found, vueFilteredLoops(text, element.Children, readAttributes, starts)...)
	}
	return found
}

const vueRule = "vue-v-for-missing-key"

// A child component or a form control inside a row keeps its own state, which Vue reuses by position without a key.
func holdsComponentState(element *template.MarkupElement) bool {
	for _, child := range element.Children {
		if !child.IsIntrinsic && child.TagName != "template" || collections.IsFormControl(child.TagName) || holdsComponentState(child) {
			return true
		}
	}
	return false
}

const vueFilterRule = "vue-v-if-with-v-for"

// vueTracking is the `{ findings, document? }` result of scanVueTracking; document is nil when undefined.
type vueTracking struct {
	findings []*rule.Finding
	document *template.MarkupDocument
}

func scanVueTracking(file string, text string) vueTracking {
	numeric := frontendjsx.ReadVueNumericConstants(file, text)
	scopes := frontendjsx.VueLoopScopes{}
	var options *coreautofocustemplate.VueTemplateOptions
	if numeric.Len() > 0 {
		options = &coreautofocustemplate.VueTemplateOptions{Observers: &template.TemplateObservers{
			VueLoopScope: func(element *template.MarkupElement, names []*jskit.Set[string]) { scopes[element] = names },
		}}
	}
	document := coreautofocustemplate.ReadVueTemplate(file, text, options)
	if document == nil {
		return vueTracking{findings: []*rule.Finding{}}
	}
	starts := lineStarts(text)
	readAttributes := attributeReader(document, starts)
	findings := []*rule.Finding{}
	for _, loop := range vueLoops(text, document.Roots, readAttributes, starts, numeric) {
		finding := rule.NewFinding(file, loop.line, loop.column, vueRule,
			"This `v-for` has no `key`. Use a stable unique item identifier so Vue can reuse the matching nodes when the list changes.")
		if loop.statefulRows {
			finding.Set("confidence", "confirmed")
			finding.Set("confidenceReason", evidence.UnkeyedStatefulRows)
		}
		findings = append(findings, finding)
	}
	for _, position := range vueFilteredLoops(text, document.Roots, readAttributes, starts) {
		findings = append(findings, rule.NewFinding(file, position.Line, position.Column, vueFilterRule,
			"This `v-if` filters the items of the `v-for` on the same element. Vue 2 re-checks every item of the whole list on every render; Vue 3 evaluates the `v-if` before the loop, where the loop variable does not exist. Loop over a `computed` list that is already filtered, or move the `v-if` to an inner element."))
	}
	at := func(element *template.MarkupElement, attribute frontendjsx.Attribute) frontendjsx.LineColumn {
		return attributePosition(text, element, attribute, starts)
	}
	findings = append(findings, frontendjsx.VueIndexKeyFindings(text, document, at, frontendjsx.VueKeySources{ReadAttributes: readAttributes, Numeric: numeric, Scopes: scopes})...)
	return vueTracking{findings: coreautofocustemplate.WithReviewedReasons(text, findings), document: document}
}

var angularDeclarations = jsre.MustCompile(`(?:\b(?:as|let)\s+|(?:^|\s)(?:#|ref-|let-)|@for\s*\(\s*)([$A-Z_a-z][$\w]*)`, "g")

func AngularLocalNames(templateText string) map[string]bool {
	// The markup view flattens structural containers. Treat a possible declaration anywhere
	// in the template as ambiguous instead of assigning the component field's type to it.
	names := map[string]bool{}
	for _, match := range angularDeclarations.All(templateText) {
		names[match.Groups[1]] = true
	}
	return names
}

var encodedIdentifiers = jsre.MustCompile(`&#(?:\d|x[\da-f])|&(?:Tab|NewLine|num|dollar|lowbar|UnderBar);`, "i")
var trailingSemicolon = jsre.MustCompile(`;\s*$`, "")

// trackingCandidate is the `{ list, property, end, separator }` object of angularTrackingCandidate.
type trackingCandidate struct {
	list      string
	property  string
	end       int
	separator string
}

// angularTrackingCandidate returns nil where the TS returns undefined. The end is a UTF-16 offset.
func angularTrackingCandidate(templateText string, expression string) *trackingCandidate {
	// Encoded identifiers, prefixes or whitespace can hide template declarations from this scan.
	if encodedIdentifiers.Test(templateText) {
		return nil
	}
	locals := AngularLocalNames(templateText)
	document := template.TemplateDocument("", templateText, template.DialectAngular, nil)
	starts := lineStarts(templateText)
	var matches []trackingCandidate
	for _, element := range template.WalkElements(document.Roots) {
		attributes := openingAttributes(document, element, starts)
		var loop *frontendjsx.Attribute
		for index, attribute := range attributes {
			if attribute.Name == "*ngFor" {
				loop = &attributes[index]
				break
			}
		}
		if loop == nil || loop.Value == nil || *loop.Value == "" || jskit.Trim(*loop.Value) != expression {
			continue
		}
		alias := angularAlias.Exec(*loop.Value)
		if alias == nil || locals[alias.Groups[2]] {
			continue
		}
		bindings := angularAttributeIdBindings
		if element.IsIntrinsic {
			bindings = angularIdBindings
		}
		loopIdentity := explicitIdentity(attributes, bindings, alias.Groups[1])
		if loopIdentity == nil {
			continue
		}
		separator := "; "
		if trailingSemicolon.Test(*loop.Value) {
			separator = " "
		}
		matches = append(matches, trackingCandidate{
			list:      alias.Groups[2],
			property:  loopIdentity.property,
			end:       tsx.UTF16Len(document.Text[:loop.End]) - 1,
			separator: separator,
		})
	}
	if len(matches) == 1 {
		return &matches[0]
	}
	return nil
}

func ScanVueTracking(file, text string) ([]*rule.Finding, *template.MarkupDocument) {
	result := scanVueTracking(file, text)
	return result.findings, result.document
}

// angular-track-by-index: `@for (item of items; track $index) { <input [(ngModel)]="item.name"> }`. Tracking by
// position makes Angular reuse each row's view for whatever item now sits there, so form input, bound values and leave
// animations stay with the position. Reported only when the rows hold such state and the list is not fixed.
package frontendfrontend2

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendfrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Every offset in this file is a byte offset into the UTF-8 template. The delimiters the scanner looks for are all
// ASCII, which no byte of a multi-byte character can equal, so the walk visits the same delimiters as the TS walk over
// UTF-16 units. The sticky patterns BLOCK_HEADER, BLOCK_BRACE, TAG_NAME and ATTRIBUTE of the TS are matched by hand
// below, because jsre ignores the `y` flag and would scan on to a later match; each helper names the pattern it ports.
var loopSource = jsre.MustCompile(`^([$A-Z_a-z][$\w]*)\s+of\s+(\S[\s\S]*)$`, "")
var trackClause = jsre.MustCompile(`^track\s+([$A-Z_a-z][$\w]*)$`, "")
var letAlias = jsre.MustCompile(`^([$A-Z_a-z][$\w]*)\s*=\s*\$index$`, "")
var statefulAttribute = jsre.MustCompile(`^(?:\[\(ngModel\)\]|formControlName|\[formControl(?:Name)?\]|@[a-z][\w$-]*|\[@[a-z][\w$-]*\])$`, "i")

// blockKeywords are the alternatives of BLOCK_HEADER in order; "else if" stands for `else\s+if`.
var blockKeywords = []string{"for", "if", "else if", "switch", "case", "defer", "placeholder", "loading"}

// skipWhitespace is `\s*` matched at index: the index after the whitespace.
func skipWhitespace(text string, index int) int {
	for index < len(text) {
		character, size := utf8.DecodeRuneInString(text[index:])
		if !jskit.IsWhitespace(character) {
			break
		}
		index += size
	}
	return index
}

// blockHeaderAt is BLOCK_HEADER matched at index: /(?<![\w$@.])@(for|if|else\s+if|switch|case|defer|placeholder|loading)\s*\(/y.
// It returns the matched keyword and the offset of the opening parenthesis.
func blockHeaderAt(text string, index int) (block string, open int, ok bool) {
	if index > 0 {
		switch before := text[index-1]; {
		case before >= 'a' && before <= 'z', before >= 'A' && before <= 'Z', before >= '0' && before <= '9',
			before == '_', before == '$', before == '@', before == '.':
			return "", 0, false
		}
	}
	if index >= len(text) || text[index] != '@' {
		return "", 0, false
	}
	position := index + 1
	for _, keyword := range blockKeywords {
		end := position
		if keyword == "else if" {
			if !strings.HasPrefix(text[position:], "else") {
				continue
			}
			afterElse := position + len("else")
			afterSpace := skipWhitespace(text, afterElse)
			if afterSpace == afterElse || !strings.HasPrefix(text[afterSpace:], "if") {
				continue
			}
			end = afterSpace + len("if")
		} else {
			if !strings.HasPrefix(text[position:], keyword) {
				continue
			}
			end = position + len(keyword)
		}
		parenthesis := skipWhitespace(text, end)
		if parenthesis < len(text) && text[parenthesis] == '(' {
			return text[position:end], parenthesis, true
		}
	}
	return "", 0, false
}

// tagMatch is the match of TAG_NAME: `tag[1]` is closing, `tag[2]` is name and lastIndex is end.
type tagMatch struct {
	closing string
	name    string
	end     int
}

// tagNameAt is TAG_NAME matched at index: /<(\/?)([a-z][^\s/>]*)/iy.
func tagNameAt(text string, index int) (tagMatch, bool) {
	if index >= len(text) || text[index] != '<' {
		return tagMatch{}, false
	}
	position := index + 1
	closing := ""
	if position < len(text) && text[position] == '/' {
		closing = "/"
		position++
	}
	if position >= len(text) || !(text[position] >= 'a' && text[position] <= 'z' || text[position] >= 'A' && text[position] <= 'Z') {
		return tagMatch{}, false
	}
	nameStart := position
	position++
	for position < len(text) {
		character, size := utf8.DecodeRuneInString(text[position:])
		if jskit.IsWhitespace(character) || character == '/' || character == '>' {
			break
		}
		position += size
	}
	return tagMatch{closing: closing, name: text[nameStart:position], end: position}, true
}

// attributeValueEnd is `"[^"]*"|'[^']*'|[^\s>]+` matched at index: the offset after the value.
func attributeValueEnd(text string, index int) (int, bool) {
	if index < len(text) && (text[index] == '"' || text[index] == '\'') {
		if closing := strings.IndexByte(text[index+1:], text[index]); closing != -1 {
			return index + 1 + closing + 1, true
		}
	}
	position := index
	for position < len(text) {
		character, size := utf8.DecodeRuneInString(text[position:])
		if jskit.IsWhitespace(character) || character == '>' {
			break
		}
		position += size
	}
	return position, position > index
}

// attributeAt is ATTRIBUTE matched at index: /\s+([^\s=/>]+)(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?/y. It returns the
// name (group 1) and the offset after the match.
func attributeAt(text string, index int) (name string, end int, ok bool) {
	nameStart := skipWhitespace(text, index)
	if nameStart == index {
		return "", 0, false
	}
	position := nameStart
	for position < len(text) {
		character, size := utf8.DecodeRuneInString(text[position:])
		if jskit.IsWhitespace(character) || character == '=' || character == '/' || character == '>' {
			break
		}
		position += size
	}
	if position == nameStart {
		return "", 0, false
	}
	name = text[nameStart:position]
	end = position
	equals := skipWhitespace(text, position)
	if equals < len(text) && text[equals] == '=' {
		if valueEnd, found := attributeValueEnd(text, skipWhitespace(text, equals+1)); found {
			end = valueEnd
		}
	}
	return name, end, true
}

func hasStatefulAttribute(text string, start int, end int) bool {
	position := start
	for position < end {
		name, next, ok := attributeAt(text, position)
		if !ok || name == "" {
			return false
		}
		position = next
		if statefulAttribute.Test(name) {
			return true
		}
	}
	return false
}

func statefulTag(text string, tag tagMatch, start int, end int) bool {
	return tag.closing == "" && (collections.IsFormControl(jskit.ToLowerCase(tag.name)) || hasStatefulAttribute(text, start, end))
}

// loopBlock is `{ end, opensBody, trackedHeader? }`; an empty trackedHeader is the TS undefined.
type loopBlock struct {
	end           int
	opensBody     bool
	trackedHeader string
}

// blockAt returns nil where the TS returns undefined.
func blockAt(text string, index int) *loopBlock {
	block, open, ok := blockHeaderAt(text, index)
	if !ok {
		return nil
	}
	headerEnd := collections.ClosingBracketBytes(text, open)
	if headerEnd == -1 {
		return &loopBlock{end: -1, opensBody: false}
	}
	// BLOCK_BRACE: /\s*\{/y
	brace := skipWhitespace(text, headerEnd)
	if brace >= len(text) || text[brace] != '{' {
		return &loopBlock{end: headerEnd, opensBody: false}
	}
	end := brace + 1
	if block != "for" {
		return &loopBlock{end: end, opensBody: true}
	}
	header := text[open+1 : headerEnd-1]
	trackedHeader := ""
	if tracksIndex(header) {
		trackedHeader = jskit.Trim(header)
	}
	return &loopBlock{end: end, opensBody: true, trackedHeader: trackedHeader}
}

// Comment markers inside attributes and binding expressions are literal text.
func withoutAngularComments(text string) string {
	if !strings.Contains(text, "<!--") {
		return text
	}
	var result strings.Builder
	start := 0
	for cursor := 0; cursor >= 0 && cursor < len(text); {
		switch {
		case strings.HasPrefix(text[cursor:], "<!--"):
			result.WriteString(text[start:cursor])
			cursor = template.HtmlCommentEnd(text, cursor)
			if cursor == -1 {
				return result.String()
			}
			start = cursor
		case text[cursor] == '<':
			if tag, ok := tagNameAt(text, cursor); ok {
				cursor = coreautofocustemplate.OpeningTagEnd(text, tag.end)
			} else {
				cursor++
			}
		case strings.HasPrefix(text[cursor:], "{{"):
			cursor = collections.ClosingBracketBytes(text, cursor)
		case strings.HasPrefix(text[cursor:], "@let") && skipWhitespace(text, cursor+4) > cursor+4:
			// Match the declaration boundary used by letDeclaration.
			if end := strings.IndexByte(text[cursor:], ';'); end >= 0 {
				cursor += end + 1
			} else {
				cursor = len(text)
			}
		case text[cursor] == '@':
			if _, open, ok := blockHeaderAt(text, cursor); ok {
				cursor = collections.ClosingBracketBytes(text, open)
			} else {
				cursor++
			}
		default:
			cursor++
		}
	}
	if start == 0 {
		return text
	}
	result.WriteString(text[start:])
	return result.String()
}

// The `track $index` loops of a template, as the header text written between the parentheses.
func indexTrackedLoops(template string) []string {
	text := withoutAngularComments(template)
	type trackedLoop struct {
		header   string
		stateful bool
	}
	type openLoop struct {
		loop         *trackedLoop
		statefulTags int
	}
	loops := []*trackedLoop{}
	openLoops := map[int]openLoop{}
	depth := 0
	statefulTags := 0
	// Count actual opening tags in one pass, including within nested loop bodies, without interpreting attribute values
	// or interpolations as markup.
	cursor := 0
	for cursor < len(text) {
		index := cursor
		cursor++
		character := text[index]
		if strings.HasPrefix(text[index:], "{{") {
			end := collections.ClosingBracketBytes(text, index)
			if end == -1 {
				break
			}
			cursor = end
			continue
		}
		if character == '<' {
			tag, ok := tagNameAt(text, index)
			if !ok {
				continue
			}
			end := coreautofocustemplate.OpeningTagEnd(text, tag.end)
			if end == -1 {
				break
			}
			if statefulTag(text, tag, tag.end, end) {
				statefulTags++
			}
			cursor = end
			continue
		}
		if character == '@' {
			block := blockAt(text, index)
			if block == nil {
				continue
			}
			if block.end == -1 {
				break
			}
			cursor = block.end
			if block.opensBody {
				depth++
			}
			if block.trackedHeader == "" {
				continue
			}
			loop := &trackedLoop{header: block.trackedHeader}
			loops = append(loops, loop)
			openLoops[depth] = openLoop{loop: loop, statefulTags: statefulTags}
			continue
		}
		if character == '{' {
			depth++
		} else if character == '}' && depth > 0 {
			if entry, found := openLoops[depth]; found {
				entry.loop.stateful = statefulTags > entry.statefulTags
				delete(openLoops, depth)
			}
			depth--
		}
	}
	headers := []string{}
	for _, loop := range loops {
		if loop.stateful {
			headers = append(headers, loop.header)
		}
	}
	return headers
}

// addIndexAliases adds the names that the assignments of a `let` clause give to $index.
func addIndexAliases(assignments string, indexAliases *jskit.Set[string]) {
	for _, alias := range collections.SplitTopLevel(assignments, ",") {
		aliasMatch := letAlias.Exec(alias)
		if aliasMatch == nil {
			continue
		}
		if name, _ := aliasMatch.Group(1); name != "" {
			indexAliases.Add(name)
		}
	}
}

func tracksIndex(header string) bool {
	parts := collections.SplitTopLevel(header, ";")
	if len(parts) == 0 {
		return false
	}
	loop, clauses := parts[0], parts[1:]
	match := loopSource.Exec(loop)
	if match == nil {
		return false
	}
	item, _ := match.Group(1)
	source, _ := match.Group(2)
	if item == "" || source == "" || collections.IsUnusedAlias(item) || collections.IsFixedList(source) {
		return false
	}
	indexAliases := jskit.NewSet("$index")
	for _, clause := range clauses {
		if !strings.HasPrefix(clause, "let ") {
			continue
		}
		addIndexAliases(clause[len("let "):], indexAliases)
	}
	for _, clause := range clauses {
		name := ""
		if clauseMatch := trackClause.Exec(clause); clauseMatch != nil {
			name, _ = clauseMatch.Group(1)
		}
		if indexAliases.Has(name) {
			return true
		}
	}
	return false
}

func reportIndexTracking(property *ast.Node, loops []string, context *rule.Context, url string) {
	more := ""
	if len(loops) > 1 {
		more = " (and " + strconv.Itoa(len(loops)-1) + " more in this template)"
	}
	location := ""
	if url != "" {
		location = " in `" + frontendfrontend.CONTROL_CHARACTERS.Replace(url, func(match *jsre.Match) string { return " " }) + "`"
	}
	loop := frontendfrontend.CONTROL_CHARACTERS.Replace(loops[0], func(match *jsre.Match) string { return " " })
	context.Report(
		property,
		"angular-track-by-index",
		"`@for ("+loop+")`"+location+more+" tracks rows by position, so when items are inserted, removed or reordered Angular reuses each row's view for a different item: form input, bound values and animations stay with the position instead of the item. Track a stable identifier such as `track item.id`.",
		"",
		nil,
	)
}

func checkForTrackIndex(metadata *ast.Node, template *frontendfrontend.ExternalTemplate, context *rule.Context) {
	inline := frontendfrontend.MetadataProperty(metadata, "template")
	inlineText := ""
	if inline != nil {
		inlineText, _ = frontendfrontend.StringValueOf(inline.Initializer())
	}
	inlineLoops := []string{}
	if inlineText != "" {
		inlineLoops = indexTrackedLoops(inlineText)
	}
	if inline != nil && len(inlineLoops) > 0 {
		reportIndexTracking(inline, inlineLoops, context, "")
	}
	external := frontendfrontend.MetadataProperty(metadata, "templateUrl")
	externalLoops := []string{}
	if external != nil && template != nil {
		externalLoops = indexTrackedLoops(template.Text)
	}
	if external != nil && template != nil && len(externalLoops) > 0 {
		reportIndexTracking(external, externalLoops, context, template.Url)
	}
}

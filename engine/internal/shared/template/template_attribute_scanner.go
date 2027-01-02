// Reads the attributes of one start tag, and the template statements that can stand among them, into the element
// model: plain attributes, spreads, conditional directives and the names a binding element introduces.
package template

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// sliceText is `text.slice(start, end)` for byte offsets: an empty string when the range is empty or reversed.
func sliceText(text string, start int, end int) string {
	if start < 0 {
		start = 0
	}
	if end > len(text) {
		end = len(text)
	}
	if start >= end {
		return ""
	}
	return text[start:end]
}

func endsAttributeName(text string, index int) bool {
	character := charAt(text, index)
	if isWhitespace(character) || character == '=' || character == '>' {
		return true
	}
	return character == '/' && charAt(text, index+1) == '>'
}

// attributeScanner is AttributeScanner.
type attributeScanner struct {
	dialect   TemplateDialect
	source    *TemplateSource
	scanBrace func(open int) int
	// collectRawHtml and collectVueLoops: `<li v-for="item in items">` is recorded only when the caller consumes the
	// per-loop scopes.
	collectRawHtml         bool
	collectVueLoops        bool
	onAttribute            func(name string, start int, end int, tagName string)
	onSvelteUndefinedClick func(attribute *MarkupAttribute)
}

// parse reads the attributes from `from` to the end of the tag, or to the region end when the tag never closes.
func (s *attributeScanner) parse(from int, tagName string) parsedAttributes {
	parsed := parsedAttributes{
		attributes:          []*MarkupAttribute{},
		hasSpreadAttributes: false,
		isConditional:       false,
		isSelfClosing:       false,
		next:                s.source.End,
	}
	index := from
	for index < s.source.End {
		character := charAt(s.source.Text, index)
		if isWhitespace(character) {
			index++
		} else if character == '>' {
			parsed.next = index + 1
			return parsed
		} else if character == '/' && charAt(s.source.Text, index+1) == '>' {
			parsed.isSelfClosing = true
			parsed.next = index + 2
			return parsed
		} else if character == '/' {
			index++
		} else {
			index = s.readAttribute(index, &parsed, tagName)
		}
	}
	return parsed
}

// readAttribute reads one attribute (or template statement inside the tag) at `index` into `parsed`; returns the next
// offset.
func (s *attributeScanner) readAttribute(index int, parsed *parsedAttributes, tagName string) int {
	serverEnd := s.skipServerMarkerInTag(index)
	if serverEnd != -1 {
		parsed.hasSpreadAttributes = true
		return serverEnd
	}
	if s.dialect == DialectSvelte && charAt(s.source.Text, index) == '{' {
		return s.readSvelteTagBrace(index, parsed, tagName)
	}
	rawName, nameEnd := s.readAttributeName(index)
	if nameEnd == index {
		return index + 1
	}
	if s.dialect == DialectVue && rawName == "v-pre" {
		parsed.vuePre = true
	}
	value, hasValue, isBraced, next := s.readAttributeValue(nameEnd)
	if s.onAttribute != nil {
		s.onAttribute(rawName, index, next, tagName)
	}
	// A native image loses its alt attribute when the binding evaluates to null.
	// A plain alt="null" is text, and a component can interpret null itself.
	if tagName == "img" && s.isImageAltBinding(rawName, isBraced) && jskit.Trim(value) == "null" {
		return next
	}
	s.recordScopeNames(parsed, index, rawName, value, hasValue)
	s.record(parsed, index, normalizeAttribute(s.dialect, rawName, value, isBraced))
	return next
}

func (s *attributeScanner) isImageAltBinding(rawName string, isBraced bool) bool {
	if s.dialect == DialectVue {
		switch rawName {
		case ":alt", "v-bind:alt", ":alt.attr", "v-bind:alt.attr":
			return true
		}
	}
	return s.dialect == DialectSvelte && rawName == "alt" && isBraced
}

func (s *attributeScanner) readAttributeName(index int) (rawName string, nameEnd int) {
	nameEnd = index
	for nameEnd < s.source.End && !endsAttributeName(s.source.Text, nameEnd) {
		nameEnd++
	}
	return sliceText(s.source.Text, index, nameEnd), nameEnd
}

// recordScopeNames: Vue directives and Svelte `let:` declarations bind names the element's subtree can use.
func (s *attributeScanner) recordScopeNames(parsed *parsedAttributes, index int, rawName string, value string, hasValue bool) {
	if s.dialect == DialectVue {
		if rawName == "v-for" && s.collectVueLoops {
			parsed.vueLoop = true
		}
		if rawName == "v-html" && value != "" && s.collectRawHtml {
			var expression *string
			if decoded, complete := DecodeVueExpression(value); complete {
				expression = &decoded
			}
			parsed.rawHtml = append(parsed.rawHtml, rawHtmlAttribute{expression: expression, offset: index})
		} else {
			names := vueScopeNames(rawName, value)
			if len(names) > 0 {
				parsed.scopedNames = append(parsed.scopedNames, names...)
			}
		}
	} else if s.dialect == DialectSvelte && strings.HasPrefix(rawName, "let:") {
		pattern := rawName[4:]
		if hasValue {
			pattern = value
		}
		parsed.scopedNames = append(parsed.scopedNames, bindingNames(pattern)...)
	}
}

func (s *attributeScanner) skipServerMarkerInTag(index int) int {
	if s.dialect != DialectHTML {
		return -1
	}
	for _, marker := range serverTagMarkers {
		opener, closer := marker[0], marker[1]
		if !strings.HasPrefix(s.source.Text[min(index, len(s.source.Text)):], opener) {
			continue
		}
		close := s.source.indexWithin(closer, index+len(opener))
		if close == -1 {
			return s.source.End
		}
		return close + len(closer)
	}
	return -1
}

func isIdentifierLike(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if !isWordCharacter(text[index]) && text[index] != '$' {
			return false
		}
	}
	return true
}

func (s *attributeScanner) readSvelteTagBrace(index int, parsed *parsedAttributes, tagName string) int {
	close := s.scanBrace(index)
	if close == -1 {
		return s.source.End
	}
	inner := jskit.Trim(sliceText(s.source.Text, index+1, close-1))
	if strings.HasPrefix(inner, "...") {
		s.record(parsed, index, spread)
		if s.onAttribute != nil {
			s.onAttribute("...", index, close, tagName)
		}
	} else if isAttachTag(inner) {
		s.record(parsed, index, normalizedAttribute{kind: normalizedAttributeKind, name: "@attach", value: MarkupAttributeValue{Kind: MarkupValueDynamic}})
	} else if isIdentifierLike(inner) {
		if s.onAttribute != nil {
			s.onAttribute(inner, index, close, tagName)
		}
		s.record(parsed, index, normalizedAttribute{kind: normalizedAttributeKind, name: jskit.ToLowerCase(inner), value: MarkupAttributeValue{Kind: MarkupValueDynamic}})
	}
	return close
}

// isAttachTag is `/^@attach\s/.test(inner)`.
func isAttachTag(inner string) bool {
	if !strings.HasPrefix(inner, "@attach") {
		return false
	}
	isSpace, _ := isJavaScriptSpace(inner, len("@attach"))
	return isSpace
}

func (s *attributeScanner) quotedValueEnd(start int, quote byte) int {
	if s.dialect != DialectSvelte {
		close := s.source.indexWithin(string(quote), start)
		if close == -1 {
			return s.source.End
		}
		return close
	}
	cursor := start
	for cursor < s.source.End && charAt(s.source.Text, cursor) != quote {
		if charAt(s.source.Text, cursor) == '{' {
			cursor = s.scanBrace(cursor)
			if cursor == -1 {
				return s.source.End
			}
		} else {
			cursor++
		}
	}
	return cursor
}

// readAttributeValue returns the value, whether the attribute has one (the TS `undefined` otherwise), whether it is a
// Svelte braced value, and the offset after it.
func (s *attributeScanner) readAttributeValue(afterName int) (value string, hasValue bool, isBraced bool, next int) {
	text := s.source.Text
	index := afterName
	for isWhitespace(charAt(text, index)) {
		index++
	}
	if charAt(text, index) != '=' {
		return "", false, false, afterName
	}
	index++
	for isWhitespace(charAt(text, index)) {
		index++
	}
	opener := charAt(text, index)
	if opener == '"' || opener == '\'' {
		valueEnd := s.quotedValueEnd(index+1, opener)
		return sliceText(text, index+1, valueEnd), true, false, min(valueEnd+1, s.source.End)
	}
	if opener == '{' && s.dialect == DialectSvelte {
		close := s.scanBrace(index)
		valueEnd := close
		if close == -1 {
			valueEnd = s.source.End
		}
		sliceEnd := close - 1
		if close == -1 {
			sliceEnd = valueEnd
		}
		return sliceText(text, index+1, sliceEnd), true, true, valueEnd
	}
	valueEnd := index
	for valueEnd < s.source.End && !isWhitespace(charAt(text, valueEnd)) && charAt(text, valueEnd) != '>' {
		valueEnd++
	}
	// In HTML a slash immediately following an unquoted value is part of that value.
	closesTag := s.dialect != DialectHTML && charAt(text, valueEnd) == '>' && charAt(text, valueEnd-1) == '/' && valueEnd-1 > index
	if closesTag {
		return sliceText(text, index, valueEnd-1), true, false, valueEnd - 1
	}
	return sliceText(text, index, valueEnd), true, false, valueEnd
}

func (s *attributeScanner) record(parsed *parsedAttributes, nameOffset int, normalized normalizedAttribute) {
	switch normalized.kind {
	case normalizedSpreadKind:
		parsed.hasSpreadAttributes = true
		// A later attribute spread can replace the written tab order. An event map cannot.
		if parsed.tabindex != nil && normalized.name != "v-on" {
			parsed.tabindex.Value = MarkupAttributeValue{Kind: MarkupValueDynamic}
			parsed.tabindex = nil
		}
	case normalizedConditionalKind:
		parsed.isConditional = true
		if normalized.externalThen {
			parsed.externalThen = true
		}
		if normalized.visibilityDirective != "" {
			position := s.source.lineAndColumn(nameOffset)
			parsed.attributes = append(parsed.attributes, &MarkupAttribute{
				Name:   normalized.visibilityDirective,
				Value:  MarkupAttributeValue{Kind: MarkupValueDynamic},
				Line:   position.Line,
				Column: position.Column,
			})
		}
	case normalizedAttributeKind, normalizedSvelteUndefinedKind:
		position := s.source.lineAndColumn(nameOffset)
		var attribute *MarkupAttribute
		if normalized.kind == normalizedAttributeKind {
			attribute = &MarkupAttribute{
				Name:            normalized.name,
				Value:           normalized.value,
				NonActivating:   normalized.nonActivating,
				CapturePhase:    normalized.capturePhase,
				PreventsDefault: normalized.preventsDefault,
				TwoWayBinding:   normalized.twoWayBinding,
				Line:            position.Line,
				Column:          position.Column,
			}
		} else {
			attribute = &MarkupAttribute{Name: "onclick", Value: MarkupAttributeValue{Kind: MarkupValueDynamic}, Line: position.Line, Column: position.Column}
		}
		parsed.attributes = append(parsed.attributes, attribute)
		if attribute.Name == "tabindex" {
			parsed.tabindex = attribute
		}
		if normalized.kind == normalizedSvelteUndefinedKind && s.onSvelteUndefinedClick != nil {
			s.onSvelteUndefinedClick(attribute)
		}
	}
}

// Port of node_modules/yaml/dist/compose/{resolve-props,resolve-end,util-contains-newline,util-empty-scalar-position,util-map-includes}.js
// (npm yaml 2.9.1).
package yamlkit

import "strings"

// errorHandler is the `onError` of the composer: the position, the code, the message and whether it is a warning.
type errorHandler func(pos [2]int, code ErrorCode, message string, warning bool)

// offsetPos is the error position the composer derives from a bare offset.
func offsetPos(offset int) [2]int { return [2]int{offset, offset + 1} }

// tokenPos is `getErrorPos(token)`: tokens with a string `source` span it, the others one unit.
func tokenPos(token *Token) [2]int {
	switch token.Type {
	case TypeDocument, TypeBlockMap, TypeBlockSeq, TypeFlowCollection:
		return [2]int{token.Offset, token.Offset + 1}
	}
	return [2]int{token.Offset, token.Offset + UTF16Length(token.Source)}
}

func tokenEnd(token *Token) int { return token.Offset + UTF16Length(token.Source) }

// props is the result of resolveProps.
type props struct {
	comma            *Token
	found            *Token
	spaceBefore      bool
	comment          string
	hasNewline       bool
	anchor           *Token
	tag              *Token
	newlineAfterProp *Token
	end              int
	start            int
}

type propsOptions struct {
	flow           string
	indicator      TokenType
	next           *Token
	offset         int
	parentIndent   int
	startOnNewline bool
}

func resolveProps(tokens []*Token, options propsOptions, onError errorHandler) props {
	spaceBefore := false
	atNewline := options.startOnNewline
	hasSpace := options.startOnNewline
	var comment strings.Builder
	var commentSep []byte
	hasNewline := false
	requireSpace := false
	var tab, anchor, tag, newlineAfterProp, comma, found *Token
	start, hasStart := 0, false
	flow := options.flow != ""
	for _, token := range tokens {
		if requireSpace {
			if token.Type != TypeSpace && token.Type != TypeNewline && token.Type != TypeComma {
				onError(offsetPos(token.Offset), CodeMissingChar, "Tags and anchors must be separated from the next token by white space", false)
			}
			requireSpace = false
		}
		if tab != nil {
			if atNewline && token.Type != TypeComment && token.Type != TypeNewline {
				onError(tokenPos(tab), CodeTabAsIndent, "Tabs are not allowed as indentation", false)
			}
			tab = nil
		}
		switch {
		case token.Type == TypeSpace:
			// At the doc level, tabs at line start may be parsed
			// as leading white space rather than indentation.
			// In a flow collection, only the parser handles indent.
			if !flow && (options.indicator != TypeDocStart || options.next == nil || options.next.Type != TypeFlowCollection) &&
				strings.Contains(token.Source, "\t") {
				tab = token
			}
			hasSpace = true
		case token.Type == TypeComment:
			if !hasSpace {
				onError(tokenPos(token), CodeMissingChar, "Comments must be separated from other tokens by white space characters", false)
			}
			commentBody := token.Source[1:]
			if commentBody == "" {
				commentBody = " "
			}
			if comment.Len() > 0 {
				comment.Write(commentSep)
			}
			comment.WriteString(commentBody)
			commentSep = commentSep[:0]
			atNewline = false
		case token.Type == TypeNewline:
			if atNewline {
				if comment.Len() > 0 {
					comment.WriteString(token.Source)
				} else if found == nil || options.indicator != TypeSeqItemInd {
					spaceBefore = true
				}
			} else {
				commentSep = append(commentSep, token.Source...)
			}
			atNewline = true
			hasNewline = true
			if anchor != nil || tag != nil {
				newlineAfterProp = token
			}
			hasSpace = true
		case token.Type == TypeAnchor:
			if anchor != nil {
				onError(tokenPos(token), CodeMultipleAnchors, "A node can have at most one anchor", false)
			}
			if strings.HasSuffix(token.Source, ":") {
				onError(offsetPos(token.Offset+UTF16Length(token.Source)-1), CodeBadAlias, "Anchor ending in : is ambiguous", true)
			}
			anchor = token
			if !hasStart {
				start, hasStart = token.Offset, true
			}
			atNewline = false
			hasSpace = false
			requireSpace = true
		case token.Type == TypeTag:
			if tag != nil {
				onError(tokenPos(token), CodeMultipleTags, "A node can have at most one tag", false)
			}
			tag = token
			if !hasStart {
				start, hasStart = token.Offset, true
			}
			atNewline = false
			hasSpace = false
			requireSpace = true
		case token.Type == options.indicator:
			// Could here handle preceding comments differently
			if anchor != nil || tag != nil {
				onError(tokenPos(token), CodeBadPropOrder, "Anchors and tags must be after the "+token.Source+" indicator", false)
			}
			if found != nil {
				where := options.flow
				if where == "" {
					where = "collection"
				}
				onError(tokenPos(token), CodeUnexpectedToken, "Unexpected "+token.Source+" in "+where, false)
			}
			found = token
			atNewline = options.indicator == TypeSeqItemInd || options.indicator == TypeExplicitKeyInd
			hasSpace = false
		case token.Type == TypeComma && flow:
			if comma != nil {
				onError(tokenPos(token), CodeUnexpectedToken, "Unexpected , in "+options.flow, false)
			}
			comma = token
			atNewline = false
			hasSpace = false
		default:
			onError(tokenPos(token), CodeUnexpectedToken, "Unexpected "+string(token.Type)+" token", false)
			atNewline = false
			hasSpace = false
		}
	}
	end := options.offset
	if len(tokens) > 0 {
		last := tokens[len(tokens)-1]
		end = last.Offset + UTF16Length(last.Source)
	}
	next := options.next
	if requireSpace && next != nil && next.Type != TypeSpace && next.Type != TypeNewline && next.Type != TypeComma &&
		(next.Type != TypeScalar || next.Source != "") {
		onError(offsetPos(next.Offset), CodeMissingChar, "Tags and anchors must be separated from the next token by white space", false)
	}
	if tab != nil && ((atNewline && tab.Indent <= options.parentIndent) ||
		(next != nil && (next.Type == TypeBlockMap || next.Type == TypeBlockSeq))) {
		onError(tokenPos(tab), CodeTabAsIndent, "Tabs are not allowed as indentation", false)
	}
	if !hasStart {
		start = end
	}
	return props{
		comma: comma, found: found, spaceBefore: spaceBefore, comment: comment.String(), hasNewline: hasNewline,
		anchor: anchor, tag: tag, newlineAfterProp: newlineAfterProp, end: end, start: start,
	}
}

// resolveEnd is `resolveEnd(end, offset, reqSpace, onError)`; the first result is the comment.
func resolveEnd(end []*Token, offset int, requireSpace bool, onError errorHandler) (string, int) {
	var comment strings.Builder
	if end != nil {
		hasSpace := false
		var separator []byte
		for _, token := range end {
			switch token.Type {
			case TypeSpace:
				hasSpace = true
			case TypeComment:
				if requireSpace && !hasSpace {
					onError(tokenPos(token), CodeMissingChar, "Comments must be separated from other tokens by white space characters", false)
				}
				commentBody := token.Source[1:]
				if commentBody == "" {
					commentBody = " "
				}
				if comment.Len() > 0 {
					comment.Write(separator)
				}
				comment.WriteString(commentBody)
				separator = separator[:0]
			case TypeNewline:
				if comment.Len() > 0 {
					separator = append(separator, token.Source...)
				}
				hasSpace = true
			default:
				onError(tokenPos(token), CodeUnexpectedToken, "Unexpected "+string(token.Type)+" at node end", false)
			}
			offset += UTF16Length(token.Source)
		}
	}
	return comment.String(), offset
}

// containsNewline is `containsNewline(key)`; a nil key and the JS null are false.
func containsNewline(key *Token) bool {
	if key == nil {
		return false
	}
	switch key.Type {
	case TypeAlias, TypeScalar, TypeDoubleQuoted, TypeSingleQuoted:
		if strings.Contains(key.Source, "\n") {
			return true
		}
		for _, token := range key.End {
			if token.Type == TypeNewline {
				return true
			}
		}
		return false
	case TypeFlowCollection:
		for _, item := range key.Items {
			for _, token := range item.Start {
				if token.Type == TypeNewline {
					return true
				}
			}
			for _, token := range item.Sep {
				if token.Type == TypeNewline {
					return true
				}
			}
			if containsNewline(item.Key) || containsNewline(item.Value) {
				return true
			}
		}
		return false
	}
	return true
}

// emptyScalarPosition is `emptyScalarPosition(offset, before, pos)`; pos -1 stands for null.
func emptyScalarPosition(offset int, before []*Token, pos int) int {
	if before == nil {
		return offset
	}
	if pos < 0 {
		pos = len(before)
	}
	for index := pos - 1; index >= 0; index-- {
		token := before[index]
		switch token.Type {
		case TypeSpace, TypeComment, TypeNewline:
			offset -= UTF16Length(token.Source)
			continue
		}
		// Technically, an empty scalar is immediately after the last non-empty
		// node, but it's more useful to place it after any whitespace.
		index++
		for index < len(before) && before[index].Type == TypeSpace {
			offset += UTF16Length(before[index].Source)
			index++
		}
		break
	}
	return offset
}

// seenKeys remembers the scalar keys of one map, so that `mapIncludes(ctx, items, search)` stays linear in the number
// of keys. The zero value is ready to use.
type seenKeys struct {
	values map[any]struct{}
	// few holds the first keys: most maps are too small to be worth a hash table.
	few []any
}

const maxListedKeys = 16

// includes reports whether an equal key was seen before, and records this one.
func (seen *seenKeys) includes(options *Options, search Node) bool {
	scalar := AsScalar(search)
	if !options.UniqueKeys || scalar == nil {
		return false
	}
	switch scalar.Value.(type) {
	case nil, bool, float64, string:
	default:
		// Symbols, dates and buffers compare by identity in JavaScript.
		return false
	}
	if seen.values == nil {
		for _, value := range seen.few {
			if value == scalar.Value {
				return true
			}
		}
		if len(seen.few) < maxListedKeys {
			seen.few = append(seen.few, scalar.Value)
			return false
		}
		seen.values = make(map[any]struct{}, 2*maxListedKeys)
		for _, value := range seen.few {
			seen.values[value] = struct{}{}
		}
	}
	if _, found := seen.values[scalar.Value]; found {
		return true
	}
	seen.values[scalar.Value] = struct{}{}
	return false
}

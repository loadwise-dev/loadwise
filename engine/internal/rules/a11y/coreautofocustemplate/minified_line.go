package coreautofocustemplate

import "strings"

// withoutStylesAndComments is text without comments and the bodies of closed style elements, whose line breaks stay. An
// embedded font says nothing about whether a person writes the elements around it. A script on one long line stays,
// since a page that carries a bundle is usually build output itself. So does whatever never closes, so that a broken
// page is still measured whole.
func withoutStylesAndComments(text string) string {
	var kept strings.Builder
	copied := 0
	drop := func(start, end int) {
		kept.WriteString(text[copied:start])
		kept.WriteString(strings.Repeat("\n", strings.Count(text[start:end], "\n")))
		copied = end
	}
	for index := 0; index < len(text); {
		open := strings.IndexByte(text[index:], '<')
		if open < 0 {
			break
		}
		index += open
		if strings.HasPrefix(text[index:], "<!--") {
			length := strings.Index(text[index+2:], "-->")
			if length < 0 {
				break
			}
			end := index + 2 + length + len("-->")
			drop(index, end)
			index = end
			continue
		}
		name := tagName(text[index+1:])
		if name == "" {
			index++
			continue
		}
		bodyStart := startTagEnd(text, index+1+len(name))
		if bodyStart < 0 {
			break
		}
		index = bodyStart
		if !strings.EqualFold(name, "script") && !strings.EqualFold(name, "style") {
			continue
		}
		bodyEnd := rawTextEnd(text, bodyStart, name)
		if bodyEnd < 0 {
			break
		}
		if strings.EqualFold(name, "style") {
			drop(bodyStart, bodyEnd)
		}
		index = bodyEnd
	}
	kept.WriteString(text[copied:])
	return kept.String()
}

// tagName is the element name text starts with, or "" when no letter opens one.
func tagName(text string) string {
	if text == "" || !isASCIILetter(text[0]) {
		return ""
	}
	end := 1
	for end < len(text) && isAttributeNameByte(text[end]) {
		end++
	}
	return text[:end]
}

func isASCIILetter(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// startTagEnd is the offset after the `>` of the start tag read from index, or -1. A quote opens a value only after
// `=`, so an apostrophe in an unquoted value does not swallow the elements that follow.
func startTagEnd(text string, index int) int {
	for ; index < len(text); index++ {
		switch text[index] {
		case '>':
			return index + 1
		case '=':
			valueEnd := quotedValueEnd(text, index+1)
			if valueEnd < 0 {
				return -1
			}
			index = valueEnd - 1
		}
	}
	return -1
}

// quotedValueEnd is the offset after the value that follows `=` when it is quoted, index when it is not, and -1 when
// its quote never closes.
func quotedValueEnd(text string, index int) int {
	quoteStart := index
	for quoteStart < len(text) && strings.IndexByte(" \t\r\n\f", text[quoteStart]) >= 0 {
		quoteStart++
	}
	if quoteStart == len(text) || text[quoteStart] != '"' && text[quoteStart] != '\'' {
		return index
	}
	length := strings.IndexByte(text[quoteStart+1:], text[quoteStart])
	if length < 0 {
		return -1
	}
	return quoteStart + length + 2
}

// rawTextEnd is the offset of the end tag that closes the script or style body starting at index, or -1.
func rawTextEnd(text string, index int, name string) int {
	for {
		closer := strings.Index(text[index:], "</")
		if closer < 0 {
			return -1
		}
		index += closer
		nameEnd := index + 2 + len(name)
		if nameEnd < len(text) && strings.EqualFold(text[index+2:nameEnd], name) && !isAttributeNameByte(text[nameEnd]) {
			return index
		}
		index += 2
	}
}

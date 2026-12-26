package coreautofocustemplate

import "strings"

// withoutQuotedValues is line without the quoted value of each attribute: what replacing
// `((?:^|[ \t])[\w:.-]+[ \t]*=[ \t]*)(?:"[^"]*"|'[^']*')` by its group leaves. A regular expression takes longer to
// read the long lines of a generated page than everything else the page needs.
func withoutQuotedValues(line string) string {
	var kept strings.Builder
	copied := 0
	// unclosed remembers a quote with no other after it, so that a line of them is not read to its end for each.
	unclosed := map[byte]bool{}
	for start := 0; start < len(line); {
		nameStart := start
		if isLineSpace(line[start]) {
			nameStart++
		} else if start > 0 {
			start = nextLineSpace(line, start)
			continue
		}
		valueStart := quotedValueStart(line, nameStart)
		if valueStart < 0 || unclosed[line[valueStart]] {
			start = max(nameStart, 1)
			continue
		}
		length := strings.IndexByte(line[valueStart+1:], line[valueStart])
		if length < 0 {
			unclosed[line[valueStart]] = true
			start = max(nameStart, 1)
			continue
		}
		kept.WriteString(line[copied:valueStart])
		copied = valueStart + 1 + length + 1
		start = copied
	}
	kept.WriteString(line[copied:])
	return kept.String()
}

// quotedValueStart is the offset of the quote that opens the value of the attribute named at nameStart, or -1.
func quotedValueStart(line string, nameStart int) int {
	index := nameStart
	for index < len(line) && isAttributeNameByte(line[index]) {
		index++
	}
	if index == nameStart {
		return -1
	}
	index = skipLineSpaces(line, index)
	if index == len(line) || line[index] != '=' {
		return -1
	}
	index = skipLineSpaces(line, index+1)
	if index == len(line) || line[index] != '"' && line[index] != '\'' {
		return -1
	}
	return index
}

func isAttributeNameByte(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
		character >= '0' && character <= '9' || character == '_' || character == ':' || character == '.' || character == '-'
}

func isLineSpace(character byte) bool { return character == ' ' || character == '\t' }

func skipLineSpaces(line string, index int) int {
	for index < len(line) && isLineSpace(line[index]) {
		index++
	}
	return index
}

// nextLineSpace is the offset of the next space or tab from index, or the length of the line.
func nextLineSpace(line string, index int) int {
	if next := strings.IndexAny(line[index:], " \t"); next >= 0 {
		return index + next
	}
	return len(line)
}

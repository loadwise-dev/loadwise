// Port of node_modules/yaml/dist/errors.js (npm yaml 2.9.1).
package yamlkit

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

// ErrorName is the `name` of a YAMLError.
type ErrorName string

const (
	ErrorNameParse   ErrorName = "YAMLParseError"
	ErrorNameWarning ErrorName = "YAMLWarning"
)

// ErrorCode is the `code` of a YAMLError.
type ErrorCode string

const (
	CodeAliasProps         ErrorCode = "ALIAS_PROPS"
	CodeBadAlias           ErrorCode = "BAD_ALIAS"
	CodeBadDirective       ErrorCode = "BAD_DIRECTIVE"
	CodeBadDQEscape        ErrorCode = "BAD_DQ_ESCAPE"
	CodeBadIndent          ErrorCode = "BAD_INDENT"
	CodeBadPropOrder       ErrorCode = "BAD_PROP_ORDER"
	CodeBadScalarStart     ErrorCode = "BAD_SCALAR_START"
	CodeBlockAsImplicitKey ErrorCode = "BLOCK_AS_IMPLICIT_KEY"
	CodeBlockInFlow        ErrorCode = "BLOCK_IN_FLOW"
	CodeDuplicateKey       ErrorCode = "DUPLICATE_KEY"
	CodeImpossible         ErrorCode = "IMPOSSIBLE"
	CodeKeyOver1024Chars   ErrorCode = "KEY_OVER_1024_CHARS"
	CodeMissingChar        ErrorCode = "MISSING_CHAR"
	CodeMultilineImplicit  ErrorCode = "MULTILINE_IMPLICIT_KEY"
	CodeMultipleAnchors    ErrorCode = "MULTIPLE_ANCHORS"
	CodeMultipleDocs       ErrorCode = "MULTIPLE_DOCS"
	CodeMultipleTags       ErrorCode = "MULTIPLE_TAGS"
	CodeNonStringKey       ErrorCode = "NON_STRING_KEY"
	CodeTabAsIndent        ErrorCode = "TAB_AS_INDENT"
	CodeTagResolveFailed   ErrorCode = "TAG_RESOLVE_FAILED"
	CodeUnexpectedToken    ErrorCode = "UNEXPECTED_TOKEN"
	CodeBadCollectionType  ErrorCode = "BAD_COLLECTION_TYPE"
	CodeResourceExhaustion ErrorCode = "RESOURCE_EXHAUSTION"
)

// YAMLError is YAMLParseError (Name ErrorNameParse) and YAMLWarning (Name ErrorNameWarning).
type YAMLError struct {
	Name    ErrorName
	Code    ErrorCode
	Message string
	// Pos is the start and end offset, UTF-16 code units.
	Pos [2]int
	// LinePos is set by the pretty-error pass, when the document was parsed with a line counter.
	LinePos    [2]LinePosition
	HasLinePos bool
}

// Error is the JS `error.message`.
func (yamlError *YAMLError) Error() string { return yamlError.Message }

func newParseError(pos [2]int, code ErrorCode, message string) *YAMLError {
	return &YAMLError{Name: ErrorNameParse, Code: code, Message: message, Pos: pos}
}

func newWarning(pos [2]int, code ErrorCode, message string) *YAMLError {
	return &YAMLError{Name: ErrorNameWarning, Code: code, Message: message, Pos: pos}
}

// prettifyError is `prettifyError(src, lc)(error)`: it adds the position and a source excerpt to the message.
func prettifyError(source []uint16, lineCounter *LineCounter, yamlError *YAMLError) {
	if yamlError.Pos[0] == -1 {
		return
	}
	yamlError.LinePos = [2]LinePosition{lineCounter.LinePos(yamlError.Pos[0]), lineCounter.LinePos(yamlError.Pos[1])}
	yamlError.HasLinePos = true
	line := yamlError.LinePos[0].Line
	col := yamlError.LinePos[0].Column
	yamlError.Message += " at line " + strconv.Itoa(line) + ", column " + strconv.Itoa(col)
	columnIndex := col - 1
	lineStarts := lineCounter.LineStarts
	startOf := func(index int) int {
		if index < 0 || index >= len(lineStarts) {
			return -1
		}
		return lineStarts[index]
	}
	lineUnits := utf16Substring(source, startOf(line-1), startOf(line))
	end := len(lineUnits)
	for end > 0 && (lineUnits[end-1] == '\n' || lineUnits[end-1] == '\r') {
		end--
	}
	lineUnits = lineUnits[:end]
	// Trim to max 80 chars, keeping col position near the middle
	if columnIndex >= 60 && len(lineUnits) > 80 {
		trimStart := min(columnIndex-39, len(lineUnits)-79)
		// One unit more than is kept, so that the check below still sees a line that goes on.
		lineUnits = append([]uint16{'…'}, utf16Substring(lineUnits, trimStart, trimStart+80)...)
		columnIndex -= trimStart - 1
	}
	if len(lineUnits) > 80 {
		lineUnits = append(append([]uint16{}, utf16Substring(lineUnits, 0, 79)...), '…')
	}
	// Include previous line in context if pointing at line start
	if line > 1 && onlySpaces(utf16Substring(lineUnits, 0, max(columnIndex, 0))) {
		// Regexp won't match if start is trimmed
		previous := utf16Substring(source, startOf(line-2), startOf(line-1))
		if len(previous) > 80 {
			previous = append(append([]uint16{}, utf16Substring(previous, 0, 79)...), '…', '\n')
		}
		lineUnits = append(append([]uint16{}, previous...), lineUnits...)
	}
	if !onlySpaces(lineUnits) {
		count := 1
		endPosition := yamlError.LinePos[1]
		if endPosition.Line == line && endPosition.Column > col {
			count = max(1, min(endPosition.Column-col, 80-columnIndex))
		}
		pointer := strings.Repeat(" ", max(columnIndex, 0)) + strings.Repeat("^", count)
		yamlError.Message += ":\n\n" + string(utf16.Decode(lineUnits)) + "\n" + pointer + "\n"
	}
}

func onlySpaces(units []uint16) bool {
	for _, unit := range units {
		if unit != ' ' {
			return false
		}
	}
	return true
}

// utf16Substring is `text.substring(start, end)` on UTF-16 units; a negative bound stands for an undefined one
// (start 0, end the length), as the lookups of lineStarts do.
func utf16Substring(units []uint16, start, end int) []uint16 {
	if start < 0 {
		start = 0
	}
	if end < 0 {
		end = len(units)
	}
	start = min(start, len(units))
	end = min(end, len(units))
	if start > end {
		start, end = end, start
	}
	return units[start:end]
}

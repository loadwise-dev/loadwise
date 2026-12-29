package a11ycore

import (
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A TypeScript escape consumes one cooked UTF-16 unit except for line continuations (zero)
// and a braced Unicode code point outside the BMP (two). CRLF in a template cooks to LF.
var (
	sourceEscape = jsre.MustCompile(
		`\\(?:\r\n|u\{[\da-fA-F]+\}|u[\da-fA-F]{4}|x[\da-fA-F]{2}|[0-3][0-7]{0,2}|[4-7][0-7]?|[\s\S])|\r\n?`, "g")
	lineContinuation = jsre.MustCompile(`^\\[\r\n\u2028\u2029]`, "")
)

// The template parser of this port reads the cooked text as a Go string, so the positions it asks for are byte
// offsets of that string, not UTF-16 offsets. The TS counts one entry per cooked UTF-16 unit; this counts one per
// cooked UTF-8 byte.
//
// cookedWidth is the number of cooked bytes the escape spelling stands for. nextSpelling is the spelling that follows
// it directly (a low surrogate escape completes the pair a high surrogate escape starts).
func cookedWidth(spelling string, nextSpelling string) int {
	if lineContinuation.Test(spelling) {
		return 0
	}
	if len(spelling) < 2 || spelling[0] != '\\' {
		// `\r\n` or `\r` cook to one line feed.
		return 1
	}
	switch {
	case spelling[1] == 'u' && len(spelling) > 2 && spelling[2] == '{':
		codePoint, _ := jskit.ParseInt(spelling[3:len(spelling)-1], 16)
		return codePointWidth(codePoint)
	case spelling[1] == 'u':
		codeUnit, _ := jskit.ParseInt(spelling[2:], 16)
		return codeUnitWidth(codeUnit, nextSpelling)
	case spelling[1] == 'x':
		codeUnit, _ := jskit.ParseInt(spelling[2:], 16)
		return codePointWidth(codeUnit)
	case spelling[1] >= '0' && spelling[1] <= '7':
		codeUnit, _ := jskit.ParseInt(spelling[1:], 8)
		return codePointWidth(codeUnit)
	}
	_, size := utf8.DecodeRuneInString(spelling[1:])
	return size
}

// codePointWidth is the UTF-8 length of the code point.
func codePointWidth(codePoint float64) int {
	switch {
	case codePoint < 0x80:
		return 1
	case codePoint < 0x800:
		return 2
	case codePoint < 0x10000:
		return 3
	}
	return 4
}

// codeUnitWidth is the width of a `\uXXXX` escape. A high surrogate followed by a low surrogate escape is one four-byte
// character, counted on the high one; a low surrogate that completes a pair counts for nothing.
func codeUnitWidth(codeUnit float64, nextSpelling string) int {
	if codeUnit >= 0xD800 && codeUnit < 0xDC00 && isLowSurrogateEscape(nextSpelling) {
		return 4
	}
	return codePointWidth(codeUnit)
}

// isLowSurrogateEscape reports whether the spelling is `\uDC00` to `\uDFFF`.
func isLowSurrogateEscape(spelling string) bool {
	if len(spelling) != 6 || spelling[0] != '\\' || spelling[1] != 'u' {
		return false
	}
	codeUnit, isNumber := jskit.ParseInt(spelling[2:], 16)
	return isNumber && codeUnit >= 0xDC00 && codeUnit < 0xE000
}

// angularLiteralDocument returns nil where the TS returns undefined.
func angularLiteralDocument(file string, sourceFile *ast.SourceFile, literal *ast.Node) *template.MarkupDocument {
	start := tsx.Start(sourceFile, literal) + 1
	end := literal.End() - 1
	if start < 0 || start > end || end > len(sourceFile.Text()) {
		return nil
	}
	raw := sourceFile.Text()[start:end]
	if raw == literal.Text() {
		return template.TemplateDocument(file, sourceFile.Text(), template.DialectAngular, &template.TemplateDocumentOptions{Start: start, End: &end})
	}

	sourceOffsets := []int{}
	rawOffset := 0
	escapes := sourceEscape.All(raw)
	for index, escape := range escapes {
		for rawOffset < escape.Index {
			sourceOffsets = append(sourceOffsets, start+rawOffset)
			rawOffset++
		}
		spelling := escape.Groups[0]
		nextSpelling := ""
		if index+1 < len(escapes) && escapes[index+1].Index == escape.End() {
			nextSpelling = escapes[index+1].Groups[0]
		}
		width := cookedWidth(spelling, nextSpelling)
		if isLowSurrogateEscape(spelling) && index > 0 && highSurrogateEscapeBefore(escapes, index) {
			width = 0
		}
		for unit := 0; unit < width; unit++ {
			sourceOffsets = append(sourceOffsets, start+rawOffset)
		}
		rawOffset += len(spelling)
	}
	for rawOffset < len(raw) {
		sourceOffsets = append(sourceOffsets, start+rawOffset)
		rawOffset++
	}
	// Invalid/unfinished literals can appear in editor buffers. Suppress uncertain locations.
	if len(sourceOffsets) != len(literal.Text()) {
		return nil
	}
	sourceOffsets = append(sourceOffsets, end)
	positionAt := func(cookedOffset int) template.LineColumn {
		zeroBasedLine, character := tsx.ECMALineAndCharacter(sourceFile, sourceOffsets[cookedOffset])
		return template.LineColumn{Line: zeroBasedLine + 1, Column: character + 1}
	}
	document := template.MappedAngularDocument(file, literal.Text(), positionAt)
	// The positions are those of the source file, so the text that rules read at them must be too.
	document.Text = sourceFile.Text()
	return document
}

// highSurrogateEscapeBefore reports whether the escape before escapes[index] is a high surrogate that ends where
// escapes[index] starts, so the two cook to one character. Go-only helper of the byte-based offsets.
func highSurrogateEscapeBefore(escapes []*jsre.Match, index int) bool {
	previous := escapes[index-1]
	if previous.End() != escapes[index].Index {
		return false
	}
	spelling := previous.Groups[0]
	if len(spelling) != 6 || spelling[0] != '\\' || spelling[1] != 'u' {
		return false
	}
	codeUnit, isNumber := jskit.ParseInt(spelling[2:], 16)
	return isNumber && codeUnit >= 0xD800 && codeUnit < 0xDC00
}

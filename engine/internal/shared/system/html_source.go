package system

import (
	"bytes"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The bounded read of an HTML file. A file over the 1 MiB limit is read again without its data islands: the text of
// `<script type="application/json">` style blocks and the payload of long `data:` attribute values. Those bytes are not
// markup, so no finding can point into them. Every newline stays, and a removal never shifts later text on its own line,
// so every line and column outside the removed bytes is unchanged. Byte offsets after a removal do shift.

const (
	maxHTMLSourceBytes     = 8 * 1024 * 1024
	minDataURIPayloadBytes = 1024
)

func isHTMLSpace(contents []byte, index int) bool {
	if index < 0 || index >= len(contents) {
		return false
	}
	switch contents[index] {
	case ' ', '\t', '\n', '\f', '\r':
		return true
	}
	return false
}

func isASCIILetter(contents []byte, index int) bool {
	if index < 0 || index >= len(contents) {
		return false
	}
	character := contents[index]
	return character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z'
}

func isTagNameByte(contents []byte, index int) bool {
	if isASCIILetter(contents, index) {
		return true
	}
	return index < len(contents) && (contents[index] >= '0' && contents[index] <= '9' || contents[index] == '-')
}

func byteAt(contents []byte, index int) int {
	if index < 0 || index >= len(contents) {
		return -1
	}
	return int(contents[index])
}

func indexFrom(contents []byte, needle []byte, from int) int {
	if from > len(contents) {
		return -1
	}
	found := bytes.Index(contents[from:], needle)
	if found == -1 {
		return -1
	}
	return from + found
}

// lowerASCII is `bytes.toString('latin1', start, end).toLowerCase()` as far as the ASCII names it is compared with go:
// Latin-1 lowercasing never turns another byte into ASCII.
func lowerASCII(contents []byte, start int, end int) string {
	end = min(end, len(contents))
	if start >= end {
		return ""
	}
	lowered := make([]byte, end-start)
	for index, character := range contents[start:end] {
		if character >= 'A' && character <= 'Z' {
			character += 'a' - 'A'
		}
		lowered[index] = character
	}
	return string(lowered)
}

type htmlStartTag struct {
	end      int
	typ      string
	hasType  bool
	dataURIs [][2]int
}

// readHTMLStartTag is the start tag whose name ends at `at`, or false when its `>` or a quote never closes.
func readHTMLStartTag(contents []byte, at int) (htmlStartTag, bool) {
	tag := htmlStartTag{end: -1}
	index := at
	for {
		for isHTMLSpace(contents, index) || byteAt(contents, index) == '/' {
			index++
		}
		if index >= len(contents) {
			return tag, false
		}
		if contents[index] == '>' {
			tag.end = index + 1
			return tag, true
		}
		nameStart := index
		index++
		for index < len(contents) && !isHTMLSpace(contents, index) && contents[index] != '/' && contents[index] != '>' && contents[index] != '=' {
			index++
		}
		name := lowerASCII(contents, nameStart, index)
		for isHTMLSpace(contents, index) {
			index++
		}
		if byteAt(contents, index) != '=' {
			continue
		}
		index++
		for isHTMLSpace(contents, index) {
			index++
		}
		quote := byteAt(contents, index)
		var valueStart, valueEnd int
		if quote == '"' || quote == '\'' {
			valueStart = index + 1
			valueEnd = indexFrom(contents, []byte{byte(quote)}, valueStart)
			if valueEnd == -1 {
				return tag, false
			}
			index = valueEnd + 1
			tag.addDataURI(contents, valueStart, valueEnd)
		} else {
			valueStart = index
			for index < len(contents) && !isHTMLSpace(contents, index) && contents[index] != '>' {
				index++
			}
			valueEnd = index
		}
		if name == "type" && !tag.hasType {
			tag.typ = lowerASCII(contents, valueStart, valueEnd)
			tag.hasType = true
		}
	}
}

// addDataURI records the payload of a quoted value that is a data URI.
func (tag *htmlStartTag) addDataURI(contents []byte, valueStart int, valueEnd int) {
	if lowerASCII(contents, valueStart, min(valueStart+5, valueEnd)) != "data:" {
		return
	}
	if comma := bytes.IndexByte(contents[valueStart:valueEnd], ','); comma != -1 {
		tag.dataURIs = append(tag.dataURIs, [2]int{valueStart + comma + 1, valueEnd})
	}
}

// rawTextEnd is the offset of the end tag `</name` that closes a raw text element, or -1.
func rawTextEnd(contents []byte, name string, from int) int {
	for index := indexFrom(contents, []byte("</"), from); index != -1; index = indexFrom(contents, []byte("</"), index+2) {
		after := index + 2 + len(name)
		if lowerASCII(contents, index+2, after) == name &&
			(after >= len(contents) || isHTMLSpace(contents, after) || contents[after] == '/' || contents[after] == '>') {
			return index
		}
	}
	return -1
}

// isDataBlockType is whether the script type marks a data block the browser never runs.
func isDataBlockType(typ string, hasType bool) bool {
	if !hasType {
		return false
	}
	essence, _, _ := strings.Cut(typ, ";")
	essence = strings.Trim(essence, " \t\n\f\r")
	return essence == "application/json" || essence == "text/json" ||
		strings.HasPrefix(essence, "application/") && strings.HasSuffix(essence, "+json")
}

// quietLineTail is whether the rest of the line from `at` holds only spaces after an optional tag end.
func quietLineTail(contents []byte, at int, allowTagEnd bool) bool {
	index := at
	if allowTagEnd {
		for index < len(contents) && contents[index] != '\n' && isHTMLSpace(contents, index) {
			index++
		}
		if byteAt(contents, index) == '/' {
			index++
		}
		if byteAt(contents, index) == '>' {
			index++
		}
	}
	for ; index < len(contents) && contents[index] != '\n'; index++ {
		if !isHTMLSpace(contents, index) {
			return false
		}
	}
	return true
}

// removableSpan is the span of [start, end) to drop. When later text shares the span's last line, that line's part of
// the span stays, so the text keeps its column.
func removableSpan(contents []byte, start int, end int, quietTail bool) ([2]int, bool) {
	if quietTail {
		return [2]int{start, end}, end > start
	}
	lastNewline := -1
	if end > 0 {
		lastNewline = bytes.LastIndexByte(contents[:end], '\n')
	}
	return [2]int{start, lastNewline + 1}, lastNewline >= start
}

var htmlRawTextElements = map[string]bool{"script": true, "style": true, "textarea": true, "title": true}

// htmlDataSpans is the spans of data the analysis never reads, in source order.
func htmlDataSpans(contents []byte) [][2]int {
	var spans [][2]int
	index := 0
	for index < len(contents) {
		open := indexFrom(contents, []byte{'<'}, index)
		if open == -1 {
			break
		}
		if bytes.HasPrefix(contents[open:], []byte("<!--")) {
			close := indexFrom(contents, []byte("-->"), open+4)
			if close == -1 {
				break
			}
			index = close + 3
			continue
		}
		nameEnd := open + 1
		if !isASCIILetter(contents, nameEnd) {
			index = open + 1
			continue
		}
		for isTagNameByte(contents, nameEnd) {
			nameEnd++
		}
		tag, ok := readHTMLStartTag(contents, nameEnd)
		if !ok {
			break
		}
		for _, uri := range tag.dataURIs {
			payloadStart, quote := uri[0], uri[1]
			if quote-payloadStart < minDataURIPayloadBytes {
				continue
			}
			if span, ok := removableSpan(contents, payloadStart, quote, quietLineTail(contents, quote+1, true)); ok {
				spans = append(spans, span)
			}
		}
		index = tag.end
		name := lowerASCII(contents, open+1, nameEnd)
		if !htmlRawTextElements[name] {
			continue
		}
		close := rawTextEnd(contents, name, tag.end)
		if close == -1 {
			break
		}
		if name == "script" && isDataBlockType(tag.typ, tag.hasType) {
			closeEnd := indexFrom(contents, []byte{'>'}, close)
			quiet := closeEnd != -1 && quietLineTail(contents, closeEnd+1, false)
			if span, ok := removableSpan(contents, tag.end, close, quiet); ok {
				spans = append(spans, span)
			}
		}
		index = close
	}
	return spans
}

// CompactHTMLDataBlocks is the HTML without its data islands, keeping each newline in place; nil when nothing fits
// within `limit`.
func CompactHTMLDataBlocks(contents []byte, size int, limit int) []byte {
	if size > maxHTMLSourceBytes || len(contents) > maxHTMLSourceBytes {
		return nil
	}
	spans := htmlDataSpans(contents)
	if len(spans) == 0 {
		return nil
	}
	compact := make([]byte, 0, min(len(contents), limit+1))
	kept := 0
	for _, span := range spans {
		compact = append(compact, contents[kept:span[0]]...)
		for _, character := range contents[span[0]:span[1]] {
			if character == '\n' {
				compact = append(compact, '\n')
			}
		}
		kept = span[1]
		if len(compact) > limit {
			return nil
		}
	}
	compact = append(compact, contents[kept:]...)
	if len(compact) > limit {
		return nil
	}
	return compact
}

// ReadHTMLSource is the file's UTF-8 text; a file over the limit is read without its data islands when that fits.
func ReadHTMLSource(fileSystem vfs.FS, file string) (string, error) {
	contents, err := ReadBoundedSourceBytes(fileSystem, file, "HTML", CompactHTMLDataBlocks)
	if err != nil {
		return "", err
	}
	return decodeUTF8Lossy(contents), nil
}

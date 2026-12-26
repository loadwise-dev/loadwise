package relmisc

import (
	"io"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

const chunkBytes = 64 * 1024
const maxImageSourceBytes = 8 * 1024 * 1024

// The pattern matches ASCII only, so the Latin-1 text it reads can stay raw bytes except for the regex input.
var imageAttribute = jsre.MustCompile(`^(?<prefix>[ \t]*[\w:-]+[ \t]*=[ \t]*(?<quote>["'])data:image\/[\w.+-]+;base64,)[A-Za-z0-9+/]*(?<closing>={0,2}\k<quote>[ \t]*\r?)?$`, "")

// latin1Text gives the regex one character per byte, as chunk.toString('latin1') does in JavaScript.
func latin1Text(text string) string {
	for index := 0; index < len(text); index++ {
		if text[index] >= 0x80 {
			runes := make([]rune, len(text))
			for position := 0; position < len(text); position++ {
				runes[position] = rune(text[position])
			}
			return string(runes)
		}
	}
	return text
}

// imageGroups is `imageAttribute.exec(text)?.groups`: the prefix, and the closing group when it took part.
func imageGroups(text string) (prefix string, closing string, hasClosing bool, matched bool) {
	match := imageAttribute.Exec(latin1Text(text))
	if match == nil {
		return "", "", false, false
	}
	prefix, _ = match.Named("prefix")
	closing, closingMatched := match.Named("closing")
	// An optional group that matched an empty string is a falsy `closing` in the TS.
	return prefix, closing, closingMatched && closing != "", true
}

// Keep all code and newlines. Only the payload of a quoted, single-line image
// attribute can be removed without shifting any executable source positions.
// descriptor is the reader of the opened file; the second result is false where the TS returns undefined.
func CompactInlineImages(descriptor io.Reader, size int, limit int) ([]byte, bool) {
	if size > maxImageSourceBytes {
		return nil, false
	}
	chunk := make([]byte, chunkBytes)
	var source strings.Builder
	pending := ""
	shortened := false
	offset := 0
	for offset < size {
		want := min(chunkBytes, size-offset)
		count, _ := io.ReadFull(descriptor, chunk[:want])
		if count == 0 {
			return nil, false
		}
		offset += count
		// Latin-1 keeps one character per byte, even across a split UTF-8 code point.
		block := pending + string(chunk[:count])
		lineStart := strings.LastIndex(block, "\n") + 1
		if lineStart != 0 {
			if shortened && !closesImage(block[:strings.Index(block, "\n")]) {
				return nil, false
			}
			source.WriteString(block[:lineStart])
			shortened = false
		}
		pending = block[lineStart:]
		prefix, _, hasClosing, matched := imageGroups(pending)
		if matched && !hasClosing && len(pending) >= chunkBytes/2 {
			pending = prefix
			shortened = true
		}
		if source.Len()+len(pending) > limit {
			return nil, false
		}
	}
	if shortened {
		_, _, hasClosing, _ := imageGroups(pending)
		if !hasClosing {
			return nil, false
		}
	}
	return []byte(source.String() + pending), true
}

// closesImage reports whether the image attribute on the line has its closing quote.
func closesImage(line string) bool {
	_, _, hasClosing, _ := imageGroups(line)
	return hasClosing
}

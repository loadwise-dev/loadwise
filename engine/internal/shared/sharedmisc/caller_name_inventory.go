package sharedmisc

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

const (
	identifierStart     = 1
	identifierCharacter = 2
	callSuffix          = 4
	maxCallLookahead    = 512
)

// identifierClass classifies every byte once, because CallerNames reads the full text of every project file.
var identifierClass = func() (classes [256]uint8) {
	for character := range classes {
		switch {
		case character == '_' || character == '$' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z':
			classes[character] = identifierStart | identifierCharacter
		case character >= '0' && character <= '9':
			classes[character] = identifierCharacter
		}
	}
	for _, symbol := range "(<?!)/" {
		classes[symbol] = callSuffix
	}
	return classes
}()

// isIdentifierCharacter is `[\w$]`.
func isIdentifierCharacter(character byte) bool {
	return identifierClass[character]&identifierCharacter != 0
}

func isIdentifierStart(character byte) bool {
	return identifierClass[character]&identifierStart != 0
}

// skipSpace returns the offset after the JavaScript white space (`\s`) that starts at `offset`.
func skipSpace(text string, offset int) int {
	// Most closers and optional calls have punctuation immediately after
	// them. Keep this check small enough to inline at both call sites.
	if offset >= len(text) || text[offset] > ' ' && text[offset] < utf8.RuneSelf {
		return offset
	}
	return skipCallWhitespace(text, offset)
}

func skipCallWhitespace(text string, offset int) int {
	for offset < len(text) {
		if text[offset] == ' ' {
			offset++
			continue
		}
		if text[offset] > ' ' && text[offset] < utf8.RuneSelf {
			break
		}
		character, size := utf8.DecodeRuneInString(text[offset:])
		if !jskit.IsWhitespace(character) {
			break
		}
		offset += size
	}
	return offset
}

// Start at the first non-space character following a name.
func followsCallSyntax(text string, offset int) (match, wrapped bool) {
	if text[offset] == ')' {
		wrapped = true
		offset = skipSpace(text, offset+1)
	}
	if offset+1 < len(text) && text[offset] == '?' && text[offset+1] == '.' {
		offset = skipSpace(text, offset+2)
	}
	if offset == len(text) {
		return false, false
	}
	switch text[offset] {
	case '(', '<':
		return true, wrapped
	case '/':
		return offset+1 < len(text) && (text[offset+1] == '/' || text[offset+1] == '*') && followsWrappedCall(text, offset), true
	case '!':
		if offset+1 == len(text) || text[offset+1] == '=' {
			return false, true
		}
		return text[offset+1] == '(' || followsWrappedCall(text, offset), true
	case ')':
		return followsWrappedCall(text, offset), true
	}
	return false, false
}

// Bound repeated lookahead inside comment-heavy text. At the bound keep
// the candidate so the graph can verify it against the actual call.
func followsWrappedCall(text string, offset int) bool {
	end := min(len(text), offset+maxCallLookahead)
	// Block comments end on an ASCII delimiter even when their text contains
	// Unicode. The outer inventory still visits names inside the comment.
	if strings.HasPrefix(text[offset:end], "/*") {
		closeAt := strings.Index(text[offset+len("/*"):end], "*/")
		if closeAt < 0 {
			return end < len(text)
		}
		offset += len("/*") + closeAt + len("*/")
		for offset < end && text[offset] == ' ' {
			offset++
		}
	} else if strings.HasPrefix(text[offset:end], "//") {
		// Leave Unicode line separators to the scanner.
		line := text[offset:end]
		if newline := strings.IndexByte(line, '\n'); newline >= 0 {
			line = line[:newline]
		}
		if carriage := strings.IndexByte(line, '\r'); carriage >= 0 {
			line = line[:carriage]
		}
		if strings.IndexByte(line, "\u2028"[0]) < 0 {
			offset += len(line)
		}
	}
	for offset < end {
		if text[offset] != '!' && text[offset] != ')' && text[offset] != '(' {
			offset = scanner.SkipTrivia(text[:end], offset)
		}
		if offset >= end || end < len(text) && end-offset < utf8.UTFMax {
			break
		}
		switch text[offset] {
		case '(', '<':
			return true
		case '!', ')':
		case '?':
			if offset+1 >= len(text) || text[offset+1] != '.' {
				return false
			}
			offset++
		default:
			return false
		}
		offset++
	}
	return end < len(text)
}

// CallerInventory keeps the first occurrence of each candidate in source order.
type CallerInventory struct {
	order   []string
	wrapped map[string]bool
}

func (names CallerInventory) Len() int {
	return len(names.order)
}

func (names CallerInventory) Has(name string) bool {
	_, found := names.wrapped[name]
	return found
}

// WrappedOnly requires syntax verification before counting a file against
// the caller limit. A later ordinary call clears this flag.
func (names CallerInventory) WrappedOnly(name string) bool {
	return names.wrapped[name]
}

func (names CallerInventory) Values() []string {
	return slices.Clone(names.order)
}

// CallerNames collects distinct candidates without parsing the file.
func CallerNames(_ string, text string) CallerInventory {
	names := CallerInventory{order: []string{}}
	// A wrapper can hide a call's opening punctuation beyond the bounded
	// lookahead. If the entire file lacks it, no call needs verification.
	if strings.IndexByte(text, '(') < 0 && strings.IndexByte(text, '<') < 0 {
		return names
	}
	names.wrapped = make(map[string]bool)
	// Inspect punctuation in source order. Only a possible call needs its
	// preceding word, and a lookahead must not skip names inside comments.
	for offset := 1; offset < len(text); offset++ {
		if identifierClass[text[offset]] != callSuffix {
			continue
		}
		// Most closing parentheses end a call. Reject a delimiter
		// before walking back to its last argument.
		if offset+1 < len(text) {
			next := text[offset+1]
			switch text[offset] {
			case ')':
				if next > ' ' && next < utf8.RuneSelf && identifierClass[next] != callSuffix {
					continue
				}
			case '!':
				if next == '=' {
					continue
				}
			case '/':
				if next != '*' && next != '/' {
					continue
				}
			}
		}
		end := offset
		for end > 0 && text[end-1] == ' ' {
			end--
		}
		if end > 0 && (text[end-1] < ' ' || text[end-1] >= utf8.RuneSelf) {
			end = len(jskit.TrimEnd(text[:end]))
		}
		if end == 0 || !isIdentifierCharacter(text[end-1]) {
			continue
		}
		// A closing parenthesis, comment or assertion can only add
		// a wrapped candidate. Check the name before verifying its suffix.
		deferred := text[offset] == ')' || text[offset] == '/' || text[offset] == '!'
		wrapped := deferred
		if text[offset] == '?' {
			var match bool
			match, wrapped = followsCallSyntax(text, offset)
			if !match {
				continue
			}
		}
		start := end - 1
		for start > 0 && isIdentifierCharacter(text[start-1]) {
			start--
		}
		// Leading digits were never part of the captured name.
		for start < end && !isIdentifierStart(text[start]) {
			start++
		}
		if start == end {
			continue
		}
		name := text[start:end]
		previouslyWrapped, seen := names.wrapped[name]
		if seen {
			if previouslyWrapped && !wrapped {
				names.wrapped[name] = false
			}
			continue
		}
		if deferred {
			if match, _ := followsCallSyntax(text, offset); !match {
				continue
			}
		}
		names.wrapped[name] = wrapped
		names.order = append(names.order, name)
	}
	return names
}

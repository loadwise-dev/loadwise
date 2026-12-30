package contracts

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// position is a 1-based line and a 1-based column in UTF-16 code units.
type position struct {
	line, column int
}

// jsonNode is a value of a JSON text and the byte offset where it starts; objects keep every property in source
// order, so a repeated name finds its first occurrence as the TypeScript JSON parser does.
type jsonNode struct {
	start    int
	names    []string
	children []*jsonNode
	array    bool
}

// child is a property by name or an array element by Number(segment).
func (n *jsonNode) child(segment string) *jsonNode {
	if n.array {
		number, ok := jskit.ToNumber(segment)
		if !ok || number != math.Trunc(number) || number < 0 || number >= float64(len(n.children)) {
			return nil
		}
		return n.children[int(number)]
	}
	for index, name := range n.names {
		if name == segment {
			return n.children[index]
		}
	}
	return nil
}

// newJSONLocator maps a path of keys to where its value starts, falling back to the deepest key that exists. The
// text has already passed JSON.parse.
func newJSONLocator(text string) func(segments []string) position {
	scanner := jsonScanner{text: text}
	root := scanner.value()
	if root == nil {
		return func([]string) position { return position{line: 1, column: 1} }
	}
	lines := newLineIndex(text)
	return func(segments []string) position {
		node := root
		for _, segment := range segments {
			child := node.child(segment)
			if child == nil {
				break
			}
			node = child
		}
		return lines.position(node.start)
	}
}

// lineIndex finds a position by the line starts, so locating every finding does not count the lines of the whole
// document again.
type lineIndex struct {
	text   string
	starts []int
}

func newLineIndex(text string) lineIndex {
	starts := []int{0}
	for offset := range len(text) {
		if text[offset] == '\n' {
			starts = append(starts, offset+1)
		}
	}
	return lineIndex{text: text, starts: starts}
}

func (l lineIndex) position(offset int) position {
	line, found := slices.BinarySearch(l.starts, offset)
	if !found {
		line--
	}
	return position{line: line + 1, column: utf16Length(l.text[l.starts[line]:offset]) + 1}
}

type jsonScanner struct {
	text   string
	offset int
}

func (s *jsonScanner) skipSpace() {
	for s.offset < len(s.text) {
		switch s.text[s.offset] {
		case ' ', '\t', '\n', '\r':
			s.offset++
		default:
			return
		}
	}
}

func (s *jsonScanner) value() *jsonNode {
	s.skipSpace()
	if s.offset >= len(s.text) {
		return nil
	}
	node := &jsonNode{start: s.offset}
	switch s.text[s.offset] {
	case '{':
		s.offset++
		for {
			s.skipSpace()
			if s.offset >= len(s.text) || s.text[s.offset] == '}' {
				s.offset++
				return node
			}
			if s.text[s.offset] == ',' {
				s.offset++
				continue
			}
			name := s.stringValue()
			s.skipSpace()
			s.offset++ // the colon
			node.names = append(node.names, name)
			node.children = append(node.children, s.value())
		}
	case '[':
		node.array = true
		s.offset++
		for {
			s.skipSpace()
			if s.offset >= len(s.text) || s.text[s.offset] == ']' {
				s.offset++
				return node
			}
			if s.text[s.offset] == ',' {
				s.offset++
				continue
			}
			node.children = append(node.children, s.value())
		}
	case '"':
		s.stringValue()
	default:
		for s.offset < len(s.text) && !strings.ContainsRune(",]} \t\n\r", rune(s.text[s.offset])) {
			s.offset++
		}
	}
	return node
}

// stringValue reads the string literal at the offset and returns its text.
func (s *jsonScanner) stringValue() string {
	start := s.offset
	s.offset++
	for s.offset < len(s.text) && s.text[s.offset] != '"' {
		if s.text[s.offset] == '\\' {
			s.offset++
		}
		s.offset++
	}
	s.offset++
	end := min(s.offset, len(s.text))
	var text string
	if err := json.Unmarshal([]byte(s.text[start:end]), &text); err != nil || !utf8.ValidString(text) {
		return s.text[start:end]
	}
	return text
}

package editorsetup

// A JSONC document with the offsets of its values, for the files an editor reads with comments and trailing commas and
// that Loadwise edits in place. Offsets are bytes of the original text, so the mask here keeps the byte length
// (template.MaskJsonComments keeps UTF-16 units instead).

import (
	"errors"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	commentsAndStrings = lazyregexp.MustCompile(`"(?:\\(?s:.)|[^"\\])*(?:"|\\?$)|//[^\r\n]*|/\*(?s:.*?)(?:\*/|$)`)
	jsoncTokens        = lazyregexp.MustCompile(`"(?:\\(?s:.)|[^"\\\r\n])*"|[{}\[\]:,]|[^ \t\r\n{}\[\]:,"]+|[^ \t\r\n]`)
)

var errJsonc = errors.New("invalid JSONC")

// maskComments blanks comments and a leading byte order mark; an unterminated block comment fails.
func maskComments(source string) (string, error) {
	failed := false
	masked := commentsAndStrings.ReplaceAllStringFunc(source, func(token string) string {
		if strings.HasPrefix(token, `"`) {
			return token
		}
		if strings.HasPrefix(token, "/*") && (len(token) < len("/**/") || !strings.HasSuffix(token, "*/")) {
			failed = true
		}
		blanked := []byte(token)
		for index, character := range blanked {
			if character != '\r' && character != '\n' {
				blanked[index] = ' '
			}
		}
		return string(blanked)
	})
	if failed {
		return "", errJsonc
	}
	if rest, marked := strings.CutPrefix(masked, "\uFEFF"); marked {
		masked = strings.Repeat(" ", len("\uFEFF")) + rest
	}
	return masked, nil
}

type jsoncMember struct {
	name  string
	value *jsoncNode
}

type jsoncNode struct {
	kind       string // "object", "array", "string" or "other"
	start, end int
	value      jsv.Value
	// members are the properties of an object and the elements of an array, in source order.
	members []jsoncMember
}

type jsoncReader struct {
	source string
	tokens [][]int
	next   int
}

func (reader *jsoncReader) peek() string {
	if reader.next >= len(reader.tokens) {
		return ""
	}
	return reader.source[reader.tokens[reader.next][0]:reader.tokens[reader.next][1]]
}

func (reader *jsoncReader) take() (text string, start int, err error) {
	if reader.next >= len(reader.tokens) {
		return "", 0, errJsonc
	}
	found := reader.tokens[reader.next]
	reader.next++
	return reader.source[found[0]:found[1]], found[0], nil
}

func (reader *jsoncReader) expect(text string) error {
	if found, _, err := reader.take(); err != nil || found[:1] != text {
		return errJsonc
	}
	return nil
}

func (reader *jsoncReader) property(depth int) (jsoncMember, error) {
	token, _, err := reader.take()
	if err != nil {
		return jsoncMember{}, errJsonc
	}
	value, err := jsv.Parse(token)
	name, isString := value.(string)
	if err != nil || !isString {
		return jsoncMember{}, errJsonc
	}
	if err := reader.expect(":"); err != nil {
		return jsoncMember{}, err
	}
	node, err := reader.node(depth)
	return jsoncMember{name, node}, err
}

const maximumJsoncDepth = 1000

func (reader *jsoncReader) node(depth int) (*jsoncNode, error) {
	text, start, err := reader.take()
	if err != nil || depth > maximumJsoncDepth {
		return nil, errJsonc
	}
	if text != "{" && text != "[" {
		value, err := jsv.Parse(text)
		if err != nil {
			return nil, errJsonc
		}
		kind := "other"
		if _, isString := value.(string); isString {
			kind = "string"
		}
		return &jsoncNode{kind: kind, start: start, end: start + len(text), value: value}, nil
	}
	node := &jsoncNode{kind: "array", start: start}
	closing := "]"
	if text == "{" {
		node.kind, closing = "object", "}"
	}
	for reader.peek() != closing {
		var member jsoncMember
		if node.kind == "object" {
			member, err = reader.property(depth + 1)
		} else {
			member.value, err = reader.node(depth + 1)
		}
		if err != nil {
			return nil, err
		}
		node.members = append(node.members, member)
		if reader.peek() != closing {
			if err := reader.expect(","); err != nil {
				return nil, err
			}
		}
	}
	_, end, err := reader.take()
	if err != nil {
		return nil, err
	}
	node.end = end + 1
	if node.kind == "object" {
		object := jsv.NewObject()
		for _, member := range node.members {
			object.Set(member.name, member.value.value)
		}
		node.value = object
		return node, nil
	}
	items := make([]any, len(node.members))
	for index, member := range node.members {
		items[index] = member.value.value
	}
	node.value = items
	return node, nil
}

// parseJsonc is nil for invalid JSONC. A file holding only comments reads as an empty object.
func parseJsonc(source string) *jsoncNode {
	masked, err := maskComments(source)
	if err != nil {
		return nil
	}
	reader := &jsoncReader{source: masked, tokens: jsoncTokens.FindAllStringIndex(masked, -1)}
	if len(reader.tokens) == 0 {
		return &jsoncNode{kind: "other", value: jsv.NewObject()}
	}
	root, err := reader.node(0)
	if err != nil || reader.next != len(reader.tokens) {
		return nil
	}
	return root
}

// propertiesNamed are the members of an object node with this name.
func propertiesNamed(node *jsoncNode, name string) []*jsoncNode {
	found := []*jsoncNode{}
	if node == nil || node.kind != "object" {
		return found
	}
	for _, member := range node.members {
		if member.name == name {
			found = append(found, member.value)
		}
	}
	return found
}

// normalizeValue turns a parsed value into maps, so reflect.DeepEqual compares it as isDeepStrictEqual does.
func normalizeValue(value jsv.Value) any {
	switch typed := value.(type) {
	case *jsv.Object:
		object := map[string]any{}
		for _, key := range typed.Keys() {
			object[key] = normalizeValue(typed.Get(key))
		}
		return object
	case []any:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = normalizeValue(item)
		}
		return items
	case int:
		return float64(typed)
	}
	return value
}

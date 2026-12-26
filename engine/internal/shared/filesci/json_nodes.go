package filesci

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Reads a JSON configuration file (vercel.json, package.json) into plain values that keep the line
// of each string. The TypeScript JSON parser tolerates comments and recovers from syntax errors.

// The configuration these checks read is a few levels deep. A file nested deeper than this is
// skipped, which keeps the recursive parser off the call stack limit.
const maxDepth = 64

// JsonValueKind is the `kind` of a JsonValue.
type JsonValueKind string

const (
	JsonObject JsonValueKind = "object"
	JsonArray  JsonValueKind = "array"
	JsonString JsonValueKind = "string"
	JsonOther  JsonValueKind = "other"
)

// JsonValue is the JsonValue union: Kind says which of the other fields is set (object: Entries; array: Items;
// string: Value, Line and Column). A nil *JsonValue is `undefined`.
type JsonValue struct {
	Kind    JsonValueKind
	Entries *jskit.Map[string, *JsonValue]
	Items   []*JsonValue
	Value   string
	Line    int
	Column  int
}

// other is the shared `{ kind: 'other' }`.
var other = &JsonValue{Kind: JsonOther}

// The bracket depth outside strings and comments, read in one pass. The compiler's JSON parser
// recurses per level, so deeper text would exhaust the call stack before conversion starts. The
// parser also accepts comments and single-quoted strings, so brackets inside them are skipped, and
// the depth never drops below zero so leading closers cannot cancel the openers that follow.
func nestingDepth(text string) int {
	depth := 0
	deepest := 0
	index := 0
	for index < len(text) {
		character := text[index]
		if character == '"' || character == '\'' {
			index = stringClose(text, index, character)
		} else if strings.HasPrefix(text[index:], "//") {
			index = jsonNodesLineEnd(text, index)
		} else if strings.HasPrefix(text[index:], "/*") {
			index = blockCommentEnd(text, index)
		} else if character == '{' || character == '[' {
			depth++
			deepest = max(deepest, depth)
		} else if character == '}' || character == ']' {
			depth = max(0, depth-1)
		}
		index++
	}
	return deepest
}

// Index of the quote or line break that ends the string opening at start.
func stringClose(text string, start int, quote byte) int {
	index := start + 1
	for index < len(text) && text[index] != quote && text[index] != '\n' {
		if text[index] == '\\' {
			index += 2
		} else {
			index++
		}
	}
	return index
}

// jsonNodesLineEnd returns the index of the line break that ends the line comment opening at start.
func jsonNodesLineEnd(text string, start int) int {
	end := start
	for end < len(text) {
		character, size := utf8.DecodeRuneInString(text[end:])
		if character == '\n' || character == '\r' || character == '\u2028' || character == '\u2029' {
			break
		}
		end += size
	}
	return end
}

// Index of the last character of the block comment opening at start.
func blockCommentEnd(text string, start int) int {
	end := strings.Index(text[start+2:], "*/")
	if end == -1 {
		return len(text)
	}
	return start + 2 + end + 1
}

// positionCursor gives the line and column of offsets asked in source order. Counting each column from the start
// of its line takes quadratic time on a large file written on one line.
type positionCursor struct {
	source    *ast.SourceFile
	line      int
	offset    int
	character int
}

func (cursor *positionCursor) at(offset int) (line int, character int) {
	lineStarts := scanner.GetECMALineStarts(cursor.source)
	line = scanner.ComputeLineOfPosition(lineStarts, offset)
	if line != cursor.line || offset < cursor.offset {
		cursor.line, cursor.offset, cursor.character = line, int(lineStarts[line]), 0
	}
	cursor.character += tsx.UTF16Len(cursor.source.Text()[cursor.offset:offset])
	cursor.offset = offset
	return line, cursor.character
}

// ParseJsonValue is parseJsonValue. It never returns nil.
func ParseJsonValue(fileName string, text string) *JsonValue {
	if nestingDepth(text) > maxDepth {
		return other
	}
	// The parser wants an absolute, normalized name; the name reaches no output.
	parseName := tspath.GetNormalizedAbsolutePath(fileName, "/")
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: parseName, Path: tspath.Path(parseName)}, text, core.ScriptKindJSON)
	positions := positionCursor{source: source}
	var convert func(node *ast.Node) *JsonValue
	convert = func(node *ast.Node) *JsonValue {
		if node == nil {
			return other
		}
		if ast.IsObjectLiteralExpression(node) {
			entries := jskit.NewMap[string, *JsonValue]()
			for _, property := range node.Properties() {
				if !ast.IsPropertyAssignment(property) ||
					!(ast.IsStringLiteral(property.Name()) || ast.IsIdentifier(property.Name())) {
					continue
				}
				if !entries.Has(property.Name().Text()) {
					entries.Set(property.Name().Text(), convert(property.Initializer()))
				}
			}
			return &JsonValue{Kind: JsonObject, Entries: entries}
		}
		if ast.IsArrayLiteralExpression(node) {
			items := []*JsonValue{}
			for _, element := range node.Elements() {
				items = append(items, convert(element))
			}
			return &JsonValue{Kind: JsonArray, Items: items}
		}
		if ast.IsStringLiteral(node) {
			line, character := positions.at(tsx.Start(source, node))
			return &JsonValue{Kind: JsonString, Value: node.Text(), Line: line + 1, Column: character + 1}
		}
		return other
	}
	if len(source.Statements.Nodes) == 0 {
		return other
	}
	statement := source.Statements.Nodes[0]
	if ast.IsExpressionStatement(statement) {
		return convert(statement.Expression())
	}
	return other
}

// Member is member; nil is `undefined`.
func Member(value *JsonValue, key string) *JsonValue {
	if value != nil && value.Kind == JsonObject {
		member, _ := value.Entries.Get(key)
		return member
	}
	return nil
}

// ItemsOf is itemsOf.
func ItemsOf(value *JsonValue) []*JsonValue {
	if value != nil && value.Kind == JsonArray {
		return value.Items
	}
	return []*JsonValue{}
}

// StringOf is stringOf: the value when it is a string, else nil.
func StringOf(value *JsonValue) *JsonValue {
	if value != nil && value.Kind == JsonString {
		return value
	}
	return nil
}

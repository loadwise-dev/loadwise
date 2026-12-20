// Port of node_modules/yaml/dist/parse/cst.js (npm yaml 2.9.1) and the token types of cst.d.ts.
package yamlkit

import (
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// TokenType is the `type` of a CST token or of a lexer lexeme.
type TokenType string

const (
	TypeByteOrderMark     TokenType = "byte-order-mark"
	TypeDocMode           TokenType = "doc-mode"
	TypeDocStart          TokenType = "doc-start"
	TypeDocEnd            TokenType = "doc-end"
	TypeSpace             TokenType = "space"
	TypeComment           TokenType = "comment"
	TypeNewline           TokenType = "newline"
	TypeDirectiveLine     TokenType = "directive-line"
	TypeAnchor            TokenType = "anchor"
	TypeTag               TokenType = "tag"
	TypeSeqItemInd        TokenType = "seq-item-ind"
	TypeExplicitKeyInd    TokenType = "explicit-key-ind"
	TypeMapValueInd       TokenType = "map-value-ind"
	TypeFlowMapStart      TokenType = "flow-map-start"
	TypeFlowMapEnd        TokenType = "flow-map-end"
	TypeFlowSeqStart      TokenType = "flow-seq-start"
	TypeFlowSeqEnd        TokenType = "flow-seq-end"
	TypeFlowErrorEnd      TokenType = "flow-error-end"
	TypeComma             TokenType = "comma"
	TypeBlockScalarHeader TokenType = "block-scalar-header"
	TypeAlias             TokenType = "alias"
	TypeScalar            TokenType = "scalar"
	TypeSingleQuoted      TokenType = "single-quoted-scalar"
	TypeDoubleQuoted      TokenType = "double-quoted-scalar"

	// Token types that only the parser produces.
	TypeError          TokenType = "error"
	TypeDirective      TokenType = "directive"
	TypeDocument       TokenType = "document"
	TypeBlockScalar    TokenType = "block-scalar"
	TypeBlockMap       TokenType = "block-map"
	TypeBlockSeq       TokenType = "block-seq"
	TypeFlowCollection TokenType = "flow-collection"
)

const (
	// BOM is the byte order mark.
	BOM = "\uFEFF"
	// DOCUMENT marks the start of doc-mode (C0: Start of Text).
	DOCUMENT = "\x02"
	// FLOWEND marks an unexpected end of flow-mode (C0: Cancel); `FLOW_END` of the JS.
	FLOWEND = "\x18"
	// SCALAR announces that the next token is a scalar value (C0: Unit Separator).
	SCALAR = "\x1f"
)

// Token is every CST node of cst.d.ts in one struct, the way the JS objects are one shape: the fields a
// type does not have stay zero.
//
//   - SourceToken (and Directive, ErrorToken, DocumentEnd, FlowScalar): Type, Offset, Indent, Source;
//     ErrorToken adds Message.
//   - Document: Offset, Start, Value, End.
//   - DocumentEnd and FlowScalar: End.
//   - BlockScalar: Indent, Props, Source.
//   - BlockMap, BlockSequence: Indent, Items.
//   - FlowCollection: Indent, FlowStart (the JS `start`, a single token), Items, End.
//
// A nil slice stands for a JS `undefined` property, an empty non-nil slice for `[]`. Keep the two apart:
// the parser tests `it.sep` and `token.end` for presence.
type Token struct {
	Type    TokenType
	Offset  int
	Indent  int
	Source  string
	Message string

	Start     []*Token
	FlowStart *Token
	Value     *Token
	End       []*Token
	Props     []*Token
	Items     []*CollectionItem
}

// CollectionItem is one entry of `items` in block maps, block sequences and flow collections.
type CollectionItem struct {
	Start       []*Token
	ExplicitKey bool
	// HasKey is true when the JS object owns a `key` property; Key is then null (nil) or a token.
	HasKey bool
	Key    *Token
	// Sep is nil when the JS object has no `sep` property.
	Sep   []*Token
	Value *Token
}

// IsCstCollection reports whether token is a flow or block collection (`'items' in token`).
func IsCstCollection(token *Token) bool {
	if token == nil {
		return false
	}
	switch token.Type {
	case TypeBlockMap, TypeBlockSeq, TypeFlowCollection:
		return true
	}
	return false
}

// IsCstScalar reports whether token is a flow or block scalar; not an alias.
func IsCstScalar(token *Token) bool {
	if token == nil {
		return false
	}
	switch token.Type {
	case TypeScalar, TypeSingleQuoted, TypeDoubleQuoted, TypeBlockScalar:
		return true
	}
	return false
}

// PrettyToken returns a printable representation of a lexer token.
func PrettyToken(token string) string {
	switch token {
	case BOM:
		return "<BOM>"
	case DOCUMENT:
		return "<DOC>"
	case FLOWEND:
		return "<FLOW_END>"
	case SCALAR:
		return "<SCALAR>"
	}
	return jskit.JSONStringify(token)
}

// TokenTypeOf identifies the type of a lexer token ("" for unknown tokens, the JS `null`).
func TokenTypeOf(source string) TokenType {
	switch source {
	case BOM:
		return TypeByteOrderMark
	case DOCUMENT:
		return TypeDocMode
	case FLOWEND:
		return TypeFlowErrorEnd
	case SCALAR:
		return TypeScalar
	case "---":
		return TypeDocStart
	case "...":
		return TypeDocEnd
	case "", "\n", "\r\n":
		return TypeNewline
	case "-":
		return TypeSeqItemInd
	case "?":
		return TypeExplicitKeyInd
	case ":":
		return TypeMapValueInd
	case "{":
		return TypeFlowMapStart
	case "}":
		return TypeFlowMapEnd
	case "[":
		return TypeFlowSeqStart
	case "]":
		return TypeFlowSeqEnd
	case ",":
		return TypeComma
	}
	switch source[0] {
	case ' ', '\t':
		return TypeSpace
	case '#':
		return TypeComment
	case '%':
		return TypeDirectiveLine
	case '*':
		return TypeAlias
	case '&':
		return TypeAnchor
	case '!':
		return TypeTag
	case '\'':
		return TypeSingleQuoted
	case '"':
		return TypeDoubleQuoted
	case '|', '>':
		return TypeBlockScalarHeader
	}
	return ""
}

// UTF16Length is the JS `string.length` of s: YAML offsets are counted in UTF-16 code units, like the
// positions the npm package reports.
func UTF16Length(s string) int {
	count := 0
	for index := 0; index < len(s); {
		if s[index] < utf8.RuneSelf {
			index++
			count++
			continue
		}
		decoded, width := utf8.DecodeRuneInString(s[index:])
		index += width
		if decoded >= 0x10000 {
			count += 2
		} else {
			count++
		}
	}
	return count
}

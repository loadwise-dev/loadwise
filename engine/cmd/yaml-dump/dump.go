package main

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

func quote(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded)
}

// dumpSource is {"lexemes":[...],"lineStarts":[...],"tokens":[...]}.
func dumpSource(source string) string {
	var out strings.Builder
	out.WriteString(`{"lexemes":[`)
	count := 0
	yamlkit.NewLexer().Lex(source, false, func(lexeme string) {
		if count > 0 {
			out.WriteByte(',')
		}
		count++
		out.WriteString(quote(lexeme))
	})
	out.WriteString(`],"lineStarts":[`)
	counter := &yamlkit.LineCounter{}
	tokens := yamlkit.ParseAll(source, counter.AddNewLine)
	for index, start := range counter.LineStarts {
		if index > 0 {
			out.WriteByte(',')
		}
		out.WriteString(strconv.Itoa(start))
	}
	out.WriteString(`],"tokens":[`)
	for index, token := range tokens {
		if index > 0 {
			out.WriteByte(',')
		}
		writeToken(&out, token)
	}
	out.WriteString("]}")
	return out.String()
}

func writeTokens(out *strings.Builder, tokens []*yamlkit.Token) {
	out.WriteByte('[')
	for index, token := range tokens {
		if index > 0 {
			out.WriteByte(',')
		}
		writeToken(out, token)
	}
	out.WriteByte(']')
}

// writeToken writes the keys in the order of scripts/go-engine/yaml-parity.mjs: type, offset, indent,
// source, message, start, value, end, props, items. A nil slice is an absent key.
func writeToken(out *strings.Builder, token *yamlkit.Token) {
	out.WriteString(`{"type":`)
	out.WriteString(quote(string(token.Type)))
	out.WriteString(`,"offset":`)
	out.WriteString(strconv.Itoa(token.Offset))
	switch token.Type {
	case yamlkit.TypeError, yamlkit.TypeDirective, yamlkit.TypeDocument, yamlkit.TypeDocEnd:
	default:
		out.WriteString(`,"indent":`)
		out.WriteString(strconv.Itoa(token.Indent))
	}
	switch token.Type {
	case yamlkit.TypeDocument, yamlkit.TypeBlockMap, yamlkit.TypeBlockSeq, yamlkit.TypeFlowCollection:
	default:
		out.WriteString(`,"source":`)
		out.WriteString(quote(token.Source))
	}
	if token.Type == yamlkit.TypeError {
		out.WriteString(`,"message":`)
		out.WriteString(quote(token.Message))
	}
	switch token.Type {
	case yamlkit.TypeDocument:
		out.WriteString(`,"start":`)
		writeTokens(out, token.Start)
	case yamlkit.TypeFlowCollection:
		out.WriteString(`,"start":`)
		writeToken(out, token.FlowStart)
	}
	if token.Value != nil {
		out.WriteString(`,"value":`)
		writeToken(out, token.Value)
	}
	if token.End != nil {
		out.WriteString(`,"end":`)
		writeTokens(out, token.End)
	}
	if token.Type == yamlkit.TypeBlockScalar {
		out.WriteString(`,"props":`)
		writeTokens(out, token.Props)
	}
	switch token.Type {
	case yamlkit.TypeBlockMap, yamlkit.TypeBlockSeq, yamlkit.TypeFlowCollection:
		out.WriteString(`,"items":[`)
		for index, item := range token.Items {
			if index > 0 {
				out.WriteByte(',')
			}
			writeItem(out, item)
		}
		out.WriteByte(']')
	}
	out.WriteByte('}')
}

// writeItem writes start, explicitKey, key, sep, value.
func writeItem(out *strings.Builder, item *yamlkit.CollectionItem) {
	out.WriteString(`{"start":`)
	writeTokens(out, item.Start)
	if item.ExplicitKey {
		out.WriteString(`,"explicitKey":true`)
	}
	if item.HasKey {
		out.WriteString(`,"key":`)
		if item.Key == nil {
			out.WriteString("null")
		} else {
			writeToken(out, item.Key)
		}
	}
	if item.Sep != nil {
		out.WriteString(`,"sep":`)
		writeTokens(out, item.Sep)
	}
	if item.Value != nil {
		out.WriteString(`,"value":`)
		writeToken(out, item.Value)
	}
	out.WriteByte('}')
}

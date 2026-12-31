package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var templateStart = regexp.MustCompile(`<template\b[^<>]*>\s*(?:<!--(?:[^-]|-[^-]|--[^>])*-->\s*)*$`)
var templateEnd = regexp.MustCompile(`^\s*(?:<!--(?:[^-]|-[^-]|--[^>])*-->\s*)*</template>`)
var loopDirective = regexp.MustCompile(`\sv-for\s*=`)

// isRepeatedOrBesideText: the only element of a Vue template is still one root of several in a loop or beside text,
// and then Vue passes no attributes on.
func isRepeatedOrBesideText(element *template.MarkupElement, document *template.MarkupDocument) bool {
	following := template.TextFrom(document, element.Line, element.Column)
	tag := openingTag.FindString(following)
	if loopDirective.MatchString(tag) || !templateStart.MatchString(document.Text[:len(document.Text)-len(following)]) {
		return true
	}
	following = following[len(tag):]
	if element.TagName != "input" && !strings.HasSuffix(tag, "/>") {
		_, following, _ = strings.Cut(following, "</"+element.TagName+">")
	}
	return !templateEnd.MatchString(following)
}

var propsStart = regexp.MustCompile(`\bdefineProps\s*(?:<\s*|\(\s*)[{\[]|\bprops\s*:\s*[{\[]`)
var propsTypeName = regexp.MustCompile(`\bdefineProps\s*<\s*([A-Za-z_$][\w$]*)\s*>`)
var namingProp = regexp.MustCompile(`(?i)(?:^|[,;\n])\s*['"]?(?:id|title|label|aria-?label(?:ledby)?)['"]?\s*(?:\??\s*:|[,\n]|$)`)

// declaresNamingProp: Vue takes a declared prop out of the attributes it passes on, so the caller's label or id stops
// at the component. Props whose type another file holds stay unknown.
func declaresNamingProp(source string) bool {
	start := propsStart.FindStringIndex(source)
	if name := propsTypeName.FindStringSubmatch(source); name != nil {
		start = regexp.MustCompile(`\b(?:interface\s+` + regexp.QuoteMeta(name[1]) + `\b[^{}]*|type\s+` + regexp.QuoteMeta(name[1]) + `\s*=\s*)\{`).FindStringIndex(source)
	}
	return start != nil && namingProp.MatchString(ownEntries(source[start[1]:]))
}

// ownEntries is the text up to the bracket that closes the list, without comments and without nested lists: the
// entries of an `options` prop have labels of their own.
func ownEntries(source string) string {
	var entries strings.Builder
	depth := 0
	for index := 0; index < len(source); index++ {
		if end := commentEnd(source, index); end > index {
			index = end - 1
			continue
		}
		switch character := source[index]; character {
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			depth--
			if depth < 0 {
				return entries.String()
			}
		default:
			if depth == 0 {
				entries.WriteByte(character)
			}
		}
	}
	return ""
}

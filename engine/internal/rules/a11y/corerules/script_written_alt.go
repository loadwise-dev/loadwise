package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	scriptWrittenAltReason = "The image has no source in the markup, and the page's script gives it an alt text wherever it gives it a source."
	// Enough for a lookup call and the end of the statement before it.
	maxLookupLength = 200
)

// Anything that can stop the second of two writes from running, or that hides one of them in a comment.
var branchesOff = regexp.MustCompile(`[{}]|/\*|\*/|&&|\|\||=>|\b(?:if|else|for|while|do|return|throw|break|continue|case)\b`)

// The expression that names a lookup function: `byId`, `$`, `document.querySelector`.
var lookupName = regexp.MustCompile(`[\w$.]*$`)
var emptyText = regexp.MustCompile("^\\s*(?:\"\"|''|``)")

// altWrittenWithSource: an image that starts without a source shows nothing until a script fills it. Where every source
// comes with an alt text in the statement beside it, no picture is left unnamed.
func altWrittenWithSource(element *template.MarkupElement, context *RuleContext) bool {
	if !startsWithoutSource(element) {
		return false
	}
	id, static := template.StaticAttributeText(element, "id")
	if !static || id == "" {
		return false
	}
	quotedId := regexp.QuoteMeta(id)
	// A variable, a selector that starts at the image or the global named after its id can all write a source unseen.
	mentions := regexp.MustCompile("[\"'`]#?" + quotedId + `(?:\W|$)|(?:^|[^\w$.#"'-])` + quotedId + `\.(?:src|setAttribute)\b`)
	// The element looked up by its id, in the DOM's own calls or a one-letter or jQuery shorthand for them.
	writes := regexp.MustCompile(`\(\s*["']#?` + quotedId + `["']\s*\)(?:\[0\])?\s*` +
		`(?:\.(src|alt)\s*=[^=]|\.(?:attr|prop|setAttribute)\(\s*["'](src|alt)["']\s*,)`)
	paired := false
	for _, script := range pageScriptSources(context) {
		if !strings.Contains(script, id) {
			continue
		}
		mentioned := len(mentions.FindAllStringIndex(script, -1))
		if mentioned == 0 {
			continue
		}
		found := writes.FindAllStringSubmatchIndex(script, -1)
		if len(found) != mentioned || !writtenInPairs(script, found) {
			return false
		}
		paired = true
	}
	return paired
}

// writtenInPairs: the writes come two by two, one of the source and one of the alt text, with nothing between them that
// lets only one of them run.
func writtenInPairs(script string, writes [][]int) bool {
	if len(writes)%2 != 0 {
		return false
	}
	for index := 0; index < len(writes); index += 2 {
		first, second := writes[index], writes[index+1]
		if writesAlt(script, first) == writesAlt(script, second) ||
			!startsStatement(script[:first[0]]) || !startsStatement(script[:second[0]]) ||
			branchesOff.MatchString(script[first[1]:second[0]]) {
			return false
		}
	}
	return true
}

func writesAlt(script string, write []int) bool {
	start, end := write[2], write[3]
	if start < 0 {
		start, end = write[4], write[5]
	}
	// The match of an assignment includes one character of its value.
	value := script[write[1]:]
	if write[2] >= 0 {
		value = script[write[1]-1:]
	}
	return script[start:end] == "alt" && !emptyText.MatchString(value)
}

// startsStatement: a condition, an operator or a comment before the lookup means the write may not run.
func startsStatement(before string) bool {
	line := before[max(0, len(before)-maxLookupLength):]
	line = strings.TrimSpace(lookupName.ReplaceAllString(line, ""))
	return line == "" || strings.ContainsAny(line[len(line)-1:], ";{}")
}

// startsWithoutSource: no address in the markup, neither written nor bound (`:src`, `[src]`, `data-src`, `srcset`).
func startsWithoutSource(element *template.MarkupElement) bool {
	return !slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		if !strings.Contains(attribute.Name, "src") {
			return false
		}
		unwritten := attribute.Value.Kind == template.MarkupValueStatic && (attribute.Value.Text == "" || attribute.Value.Text == "#")
		return attribute.Name != "src" || !unwritten
	})
}

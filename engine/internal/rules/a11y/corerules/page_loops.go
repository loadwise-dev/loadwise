package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

type pageLoopsKey struct{}

// namedByPageLoop looks for the translating loop in the scripts the page holds or loads, which may lie outside the
// folders of the package that are searched, or belong to no package.
func namedByPageLoop(element *template.MarkupElement, context *RuleContext) bool {
	candidates := keyedCandidates(element)
	if len(candidates) == 0 {
		return false
	}
	written := context.Document.Memo(pageLoopsKey{}, func() any {
		names := map[string]bool{}
		for _, source := range pageScriptSources(context) {
			addKeyedAttributes(source, names)
			addListedAttributes(source, names)
		}
		return names
	}).(map[string]bool)
	return slices.ContainsFunc(candidates, func(name string) bool {
		value, _ := template.StaticAttributeText(element, name)
		return written[name] && !strings.Contains(value, "=") || written[listedKey(name)] && listedNamingPair.MatchString(value)
	})
}

// A value that pairs attributes with message keys: `data-title=save,aria-label=save`.
var listedNamingPair = regexp.MustCompile(`(?:^|,)\s*(?:aria-label|title)\s*=\s*[^\s,]`)

var listedLoop = regexp.MustCompile(`querySelectorAll\(\s*['"\x60]\*?\[(data-[\w.-]+)\]['"\x60]\s*\)\s*\.forEach\(\s*(?:function\s*)?\(?\s*([A-Za-z_$][\w$]*)`)
var pairSplit = regexp.MustCompile(`\.split\(\s*['"\x60]=['"\x60]`)

// A write to the element that the loop visits, with the attribute of a pair.
const pairWrite = `\.setAttribute\(\s*[A-Za-z_$][\w$]*\s*,`

var commentLine = regexp.MustCompile(`(?m)^\s*//[^\n]*$`)

// The room a loop over listed pairs takes.
const listedLoopBytes = 400

// untilCallEnds cuts the text that follows the `(` of a call and its first name where that call ends.
func untilCallEnds(source string) string {
	// The list of parameters may have opened a parenthesis of its own before the name.
	depth := 1
	if closing := strings.IndexAny(source, "=()"); closing >= 0 && source[closing] == ')' {
		depth = 2
	}
	for position, character := range source {
		switch character {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 {
			return source[:position]
		}
	}
	return source
}

func listedKey(name string) string { return name + "=" }

// addListedAttributes adds each attribute whose loop splits its pairs and sets the attributes they name.
func addListedAttributes(source string, names map[string]bool) {
	if !pairSplit.MatchString(source) {
		return
	}
	source = commentLine.ReplaceAllString(source, "")
	for _, found := range listedLoop.FindAllStringSubmatchIndex(source, -1) {
		loop := untilCallEnds(source[found[1]:min(found[1]+listedLoopBytes, len(source))])
		write := regexp.MustCompile(`(?:^|[^\w$.])` + regexp.QuoteMeta(source[found[4]:found[5]]) + pairWrite)
		if pairSplit.MatchString(loop) && write.MatchString(loop) {
			names[listedKey(strings.ToLower(source[found[2]:found[3]]))] = true
		}
	}
}

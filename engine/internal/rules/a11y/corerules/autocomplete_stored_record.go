package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var editModeInput = regexp.MustCompile(`@Input\([^)]*\)\s*(?:set\s+)?(?:is)?[Ee]dit(?:Mode|ing)?\b`)

// storedRecordReason says why the field starts from data somebody already holds, so it does not ask the visitor for
// their own details.
func storedRecordReason(element *template.MarkupElement, context *RuleContext) string {
	switch {
	case classFillsFromRecord(element, context):
		return "The component fills this field from an existing record. Check whose information it edits before enabling autocomplete."
	case editsParentRecordForm(context):
		return "This field belongs to a record form that a parent component owns and switches into edit mode. Check whose information it edits."
	}
	return ""
}

// classFillsFromRecord: the component class patches the control from the same-named property of an object, or builds
// it from one that may be missing, as one form that both creates and edits a record does. A value the class simply
// hands in, such as dialog data, proves nothing.
func classFillsFromRecord(element *template.MarkupElement, context *RuleContext) bool {
	name, _ := template.StaticAttributeText(element, "formcontrolname")
	if !isIdentifier.MatchString(name) {
		return false
	}
	class := componentClass(context)
	if !strings.Contains(class, "."+name) {
		return false
	}
	quoted := regexp.QuoteMeta(name)
	seed := regexp.MustCompile(`(?:((?:patch|set)Value\s*\(\s*\{\s*)` + quoted + `\s*:|\b` + quoted + `\s*:\s*(?:\[|new\s+\w*FormControl\s*\())([^,\n\]}]*)`)
	property := regexp.MustCompile(`([\w$.?!]+)\??\.` + quoted + `\b`)
	for _, seeded := range seed.FindAllStringSubmatch(class, -1) {
		patched, value := seeded[1] != "", seeded[2]
		if !patched && !strings.Contains(value, "?") {
			continue
		}
		for _, read := range property.FindAllStringSubmatch(value, -1) {
			if !readsForm(read[1]) && !visitorsOwnRecord.MatchString(read[1]) {
				return true
			}
		}
	}
	return false
}

// People who edit their own details are helped by autocomplete.
var visitorsOwnRecord = regexp.MustCompile(`(?i)(?:current|loggedIn|signedIn|auth)_?user|profile|account|(?:^|[.$_])me\b`)

func readsForm(owner string) bool {
	lower := strings.ToLower(owner)
	return strings.Contains(lower, "form") || strings.Contains(lower, "value") || strings.Contains(lower, "controls")
}

func editsParentRecordForm(context *RuleContext) bool {
	class := componentClass(context)
	if !editModeInput.MatchString(class) {
		return false
	}
	for _, ancestor := range context.Ancestors {
		group := strings.TrimSpace(template.WrittenValue(context.Document, template.AttributeNamed(ancestor, "formgroup")))
		if isIdentifier.MatchString(group) &&
			regexp.MustCompile(`@Input\([^)]*\)\s*`+regexp.QuoteMeta(group)+`\b`).MatchString(class) {
			return true
		}
	}
	return false
}

package corerules

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const fallthroughAltReason = "Most uses of this component pass alt, and Vue hands it to this root image. Add alt at the uses that leave it out."

// Of four uses at most one may lack the text. With more, the component itself is the better place for a default.
const (
	altSharePassing = 3
	altShareTotal   = 4
)

var passesAlt = regexp.MustCompile(`\s(?::|v-bind:)?alt\s*=`)

// A bound value that is always nothing leaves the attribute out.
var passesNoAlt = regexp.MustCompile(`\s(?::|v-bind:)alt\s*=\s*["']\s*(?:undefined|null)\s*["']`)

// A declared prop, or an attribute that the script handles by name, does not reach the image by itself.
var handlesAlt = regexp.MustCompile(`\balt\b|attrs\b`)

type fallthroughAltMemo struct{}

// altPassedByCallers: the image is the only root of a Vue component, so an alt written on the component's tag lands on it.
func altPassedByCallers(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName != "img" {
		return false
	}
	name := fallthroughComponent(element, context)
	if name == "" || handlesAlt.MatchString(context.Document.Text) {
		return false
	}
	return context.Document.Memo(fallthroughAltMemo{}, func() any {
		uses := vueComponentUses(context, name, func(tag string) bool {
			return passesAlt.MatchString(tag) && !passesNoAlt.MatchString(tag)
		})
		return uses.allFound && uses.passing > 0 && uses.passing*altShareTotal >= (uses.passing+uses.lacking)*altSharePassing
	}).(bool)
}

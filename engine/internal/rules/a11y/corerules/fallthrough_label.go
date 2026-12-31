package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const fallthroughLabelReason = "Every use of this component found in the package passes aria-label, aria-labelledby, or an id matched by a <label for>, and Vue passes it on to this root control. Check any use outside the package."

var (
	pascalComponentName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{2,}$`)
	handlesLabelAttr    = regexp.MustCompile(`\b(?:ariaLabel|ariaLabelledby)\b|['"](?:aria-label|aria-labelledby)['"]|\bid\s*:`)
	passesAriaLabel     = regexp.MustCompile(`\s(?::|v-bind:)?aria-label(?:ledby)?\s*=\s*["']\s*[^"'\s]`)
	passesEmptyAria     = regexp.MustCompile(`\s(?::|v-bind:)aria-label(?:ledby)?\s*=\s*["']\s*(?:undefined|null|''|"")\s*["']`)
	passesIDAttr        = regexp.MustCompile(`\s(:|v-bind:)?id\s*=\s*["']([^"']+)["']`)
	labelForAttr        = regexp.MustCompile(`<label\b[^>]*\s(:|v-bind:)?for\s*=\s*["']([^"']+)["']`)
)

type fallthroughLabelMemo struct{}

// labelledByFallthrough is true for a Vue component whose only root is a native form control when every use found in
// the package supplies aria-label, aria-labelledby, or an id targeted by a <label for> in the same file.
func labelledByFallthrough(element *template.MarkupElement, context *RuleContext) bool {
	if element.TagName != "select" && element.TagName != "input" && element.TagName != "textarea" {
		return false
	}
	document := context.Document
	file := tspath.NormalizePath(document.File)
	name, isVue := strings.CutSuffix(file[strings.LastIndex(file, "/")+1:], ".vue")
	if !isVue || context.FileSystem == nil || !isAbsolutePath(file) || !pascalComponentName.MatchString(name) {
		return false
	}
	if len(context.Ancestors) > 1 || isRepeatedOrBesideText(element, document) ||
		inheritsNoAttributes.MatchString(document.Text) || handlesLabelAttr.MatchString(document.Text) {
		return false
	}
	matchKebab := isDistinctiveComponentName(name)
	return context.Document.Memo(fallthroughLabelMemo{}, func() any {
		uses := vueComponentUsesInSource(context, name, matchKebab, tagSuppliesFormLabel)
		return uses.allFound && uses.passing > 0 && uses.lacking == 0
	}).(bool)
}

var (
	templateSection    = regexp.MustCompile(`(?is)<template\b[^>]*>(.*)</template\s*>`)
	staticQuotedAttr   = regexp.MustCompile(`(^|[\s<])([a-zA-Z][-a-zA-Z0-9]*)\s*=\s*(?:"[^"]*"|'[^']*')`)
	templateProseBlock = regexp.MustCompile(`>[^<]*?(<|\{\{)`)
)

// withoutTemplateProse removes plain text and static quoted attribute values inside a Vue template block so a human
// word like "Select a state" or aria-label="Select visible tasks" does not look like a component reference, while
// keeping directive expressions such as :is="Select".
func withoutTemplateProse(source string) string {
	return templateSection.ReplaceAllStringFunc(source, func(block string) string {
		withoutStatic := staticQuotedAttr.ReplaceAllString(block, `$1$2=""`)
		return templateProseBlock.ReplaceAllString(withoutStatic, ">$1")
	})
}

func tagSuppliesFormLabel(tag, source string) bool {
	if passesAriaLabel.MatchString(tag) && !passesEmptyAria.MatchString(tag) {
		return true
	}
	idMatch := passesIDAttr.FindStringSubmatch(tag)
	if idMatch == nil {
		return false
	}
	idDynamic := idMatch[1] != ""
	targetID := strings.TrimSpace(idMatch[2])
	if targetID == "" {
		return false
	}
	for _, label := range labelForAttr.FindAllStringSubmatch(source, -1) {
		labelDynamic := label[1] != ""
		if labelDynamic == idDynamic && strings.TrimSpace(label[2]) == targetID {
			return true
		}
	}
	return false
}

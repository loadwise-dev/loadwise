package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const undisplayedFrameReason = "The frame's own style hides it and nothing in this file shows it, so screen readers skip it."

// The whole object is one level of plain entries. A spread can bring another display.
var undisplayedStyle = regexp.MustCompile(`^\{(?:[^{}]*,)?\s*["']?display["']?\s*:\s*(?:"none"|'none')\s*(?:,[^{}]*)?\}$`)
var displayWrite = regexp.MustCompile(`\.style\s*[.=\[]|\bcssText\b|\.css\(|["']style["']\s*[,)]|\.(?:show|toggle|fadeIn|fadeToggle|slideDown|slideToggle)\(`)
var importantDisplay = regexp.MustCompile(`(?:display|visibility)\s*:[^;{}]*!\s*important`)

// Directives such as v-show and x-show take the inline display: none away.
var showsElement = regexp.MustCompile(`(?i)show|visible|hidden|bind|style\.`)

// frameIsNeverShown: the frame is hidden by its own style, and no code can reach it to show it.
func frameIsNeverShown(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if template.AttributeNamed(element, "style") == nil {
		return false
	}
	if !hiddenByStyleObject(element, document) && !template.HasHiddenInlineStyle(element, false, template.HiddenStyleSelf) {
		return false
	}
	for _, attribute := range element.Attributes {
		if showsElement.MatchString(attribute.Name) {
			return false
		}
	}
	return !isFoundFromOutside(element, document) && !displayWrite.MatchString(document.Text) && !importantDisplay.MatchString(document.Text)
}

func hiddenByStyleObject(element *template.MarkupElement, document *template.MarkupDocument) bool {
	style := template.AttributeNamed(element, "style")
	if style.Value.Kind != template.MarkupValueDynamic {
		return false
	}
	written := withoutComments(template.WrittenValue(document, style))
	return !strings.Contains(written, "...") && strings.Count(written, "display") == 1 &&
		undisplayedStyle.MatchString(strings.TrimSpace(written))
}

var localReference = regexp.MustCompile(`^\{?\s*(\w+)\s*\}?$`)

// isFoundFromOutside: code in another file finds an element by its id, by the class of a plain page, or by a reference
// that this component did not make or hands on.
func isFoundFromOutside(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if template.HasAttribute(element, "id") || plainHtmlFile.Test(document.File) && template.HasAttribute(element, "class") {
		return true
	}
	reference := template.AttributeNamed(element, "ref")
	if reference == nil || reference.Value.Kind != template.MarkupValueDynamic {
		return false
	}
	name := localReference.FindStringSubmatch(strings.TrimSpace(template.WrittenValue(document, reference)))
	if name == nil {
		return true
	}
	made := regexp.MustCompile(`\b` + name[1] + `\s*=\s*(?:React\.)?(?:useRef|createRef)\b`)
	ownUse := regexp.MustCompile(made.String() + `|\bref=\{\s*` + name[1] + `\s*\}|\b` + name[1] + `\.current\b`)
	otherUse := regexp.MustCompile(`\b` + name[1] + `\b`)
	return !made.MatchString(document.Text) || otherUse.MatchString(ownUse.ReplaceAllString(document.Text, ""))
}

// holdsComputedText: an expression between the tags of an element without child elements. Frameworks can render each
// expression as a text of its own.
func holdsComputedText(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if coreautofocus.IsWrittenEmpty(element, document) {
		return false
	}
	written, _, closed := strings.Cut(template.TextFrom(document, element.Line, element.Column), "</"+element.TagName)
	return closed && strings.ContainsAny(written[strings.LastIndex(written, ">")+1:], "{}")
}

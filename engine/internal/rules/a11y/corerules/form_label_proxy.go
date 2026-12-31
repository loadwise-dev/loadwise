package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var keepsAttributes = regexp.MustCompile(`\binheritAttrs\s*:\s*false\b`)
var templateReference = regexp.MustCompile(`\s#([A-Za-z_$][\w$]*)`)

// formLabelProxyReason says why the control as written is likely not the one people operate, or gets its name
// somewhere else.
func formLabelProxyReason(element *template.MarkupElement, context *RuleContext) string {
	switch {
	case forwardsCallerAttributes(element, context) && !declaresNamingProp(context.Document.Text):
		return "Vue passes the caller's attributes to this component's only root element, so the label belongs where the component is used. Check the callers."
	case openedByScript(element, context.Document):
		return "Script opens this file picker through a separate control. Check that the visible trigger has an accessible name."
	case replacedByQuill(element):
		return "Quill replaces this list with its own picker. Check the name of the picker it builds."
	case replacedByCodeMirror(element, context):
		return codeMirrorReason
	}
	return ""
}

// forwardsCallerAttributes: a Vue field wrapper, one control bound to the model its caller owns, takes the caller's
// attributes like `{...props}`, unless it turns attribute inheritance off.
func forwardsCallerAttributes(element *template.MarkupElement, context *RuleContext) bool {
	if !strings.HasSuffix(context.Document.File, ".vue") || !bindsCallerModel(element, context.Document) {
		return false
	}
	roots := context.Document.Roots
	if len(roots) == 1 && roots[0].TagName == "template" {
		roots = roots[0].Children
	}
	return len(roots) == 1 && roots[0] == element && !keepsAttributes.MatchString(context.Document.Text) &&
		!isRepeatedOrBesideText(element, context.Document)
}

// bindsCallerModel reports a control bound to `modelValue` or to what defineModel or useVModel returned. A control
// bound to the component's own state belongs to a particular feature, whose label belongs here.
func bindsCallerModel(element *template.MarkupElement, document *template.MarkupDocument) bool {
	for _, name := range []string{"v-model", "value"} {
		bound := strings.TrimPrefix(strings.TrimSpace(template.WrittenValue(document, template.AttributeNamed(element, name))), "props.")
		if bound == "modelValue" {
			return true
		}
		if isIdentifier.MatchString(bound) &&
			regexp.MustCompile(`\b(?:const|let)\s+`+regexp.QuoteMeta(bound)+`\s*=\s*(?:defineModel|useVModel)\b`).MatchString(document.Text) {
			return true
		}
	}
	return false
}

// openedByScript: the source clicks the file input itself, which is how a styled button stands in for it. Markup that
// may show the input is left to the style checks.
func openedByScript(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return element.TagName == "input" && template.IsStaticValue(element, "type", "file") && mayBeUndisplayed(element, document) &&
		clickedByScript(element, document, document.Text)
}

// clickedByScript: the source calls click() on the element through its reference or id.
func clickedByScript(element *template.MarkupElement, document *template.MarkupDocument, source string) bool {
	var clicks []string
	if reference := elementReference(element, document); reference != "" {
		clicks = append(clicks, `(?:^|[^\w$])`+regexp.QuoteMeta(reference)+`(?:\s+as\s+[\w$]+\))?(?:[?!]?\.(?:current|value|nativeElement))?[?!]?\.click\(`)
	}
	if id, _ := template.StaticAttributeText(element, "id"); id != "" {
		clicks = append(clicks, `getElementById\(\s*['"]`+regexp.QuoteMeta(id)+`['"]\s*\)[^;\n]{0,40}\.click\(`)
	}
	if len(clicks) == 0 || !strings.Contains(source, ".click(") {
		return false
	}
	return regexp.MustCompile(strings.Join(clicks, "|")).MatchString(source)
}

// elementReference is the name code uses for the element, from `ref="name"`, `ref={name}` or `#name`, or "".
func elementReference(element *template.MarkupElement, document *template.MarkupDocument) string {
	reference := strings.TrimSpace(template.WrittenValue(document, template.AttributeNamed(element, "ref")))
	if reference == "" {
		tag, _, _ := strings.Cut(template.TextFrom(document, element.Line, element.Column), ">")
		if found := templateReference.FindStringSubmatch(tag); found != nil {
			reference = found[1]
		}
	}
	if !isIdentifier.MatchString(reference) {
		return ""
	}
	return reference
}

var displayNone = `\s*=\s*\{[^{}]*\bdisplay\s*:\s*['"]none['"]`

// mayBeUndisplayed: nothing of its own styles the input, its style object hides it, or it carries the `dn` utility.
func mayBeUndisplayed(element *template.MarkupElement, document *template.MarkupDocument) bool {
	class, style := template.AttributeNamed(element, "class"), template.AttributeNamed(element, "style")
	if class == nil {
		class = template.AttributeNamed(element, "classname")
	}
	if class == nil && style == nil {
		return true
	}
	if class != nil && style == nil {
		return slices.Contains(strings.Fields(class.Value.Text), "dn")
	}
	object := strings.TrimSpace(template.WrittenValue(document, style))
	return class == nil && isIdentifier.MatchString(object) &&
		regexp.MustCompile(`\bconst\s+`+regexp.QuoteMeta(object)+displayNone).MatchString(document.Text)
}

var isIdentifier = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

func replacedByQuill(element *template.MarkupElement) bool {
	if element.TagName != "select" {
		return false
	}
	class, _ := template.StaticAttributeText(element, "class")
	if class == "" {
		class, _ = template.StaticAttributeText(element, "classname")
	}
	for name := range strings.FieldsSeq(class) {
		if strings.HasPrefix(name, "ql-") {
			return true
		}
	}
	return false
}

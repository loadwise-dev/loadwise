package coreautofocus

import (
	"maps"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// buttonNamedElsewhere says where the file or its component script shows that an empty button gets its name, or that
// no one can reach it; "" when neither shows.
func buttonNamedElsewhere(element *template.MarkupElement, context *RuleContext) string {
	switch {
	case rendersTextTemplate(element, context.Document):
		return "The button renders a template of this file that outputs text."
	case isImplicitSubmitter(element):
		return "This hidden button is out of the Tab order and only receives the form's Enter submission."
	case isSliderArrow(element, context.Document):
		return "A slider receives this button as its next or previous control. Check that its accessibility module, which names it, is on."
	case hasHostNamedCallback(element, context):
		return "The button's ref callback gives it a tooltip through the host, which names it. Check the text."
	case hasFilledRef(element, context):
		return "An effect of this component writes text or a label into the button through its ref. Check the text it writes."
	case scriptWritesName(element, context):
		return "The script of this component writes the button's text or title when it runs."
	case receivesContent(element, context.Document):
		return "The button is handed over empty and receives its text from the component or translation it is given to."
	case slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return localizedNameAttribute.MatchString(attribute.Name)
	}):
		return "A localization attribute on the button supplies its title or label when the page is translated."
	}
	return ""
}

var localizedNameAttribute = regexp.MustCompile(`^data-(?:[\w-]*-)?(?:l10n|i18n|locali[sz]ation|locali[sz]e|translate)-(?:title|label|aria-label|text|content)$`)

// A value of an object (`{ link: <button /> }`) or of a render prop, written before an element.
var objectValue = regexp.MustCompile(`[\w$'"]\s*:\s*\(?\s*$`)
var renderValue = regexp.MustCompile(`\brender\s*(?:=\s*\{?|:)\s*\(?\s*$`)

// `open ? null : <button />` renders the button as it stands.
var otherBranch = regexp.MustCompile(`\?[^?:{},;]*:\s*\(?\s*$`)

// Functions and components that put translated words inside the elements they are given by name.
var fillsElements = regexp.MustCompile(`createInterpolateElement|interpolateComponents|\bcomponents(?:=\{|\s*:)|<Trans\b`)

// The room the property name and a comment above the element take.
const contentLead = 200

// receivesContent accepts an empty button that is passed on as data, not rendered as it stands.
func receivesContent(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if len(element.Children) > 0 || !isScriptFile(document.File) {
		return false
	}
	end := len(document.Text) - len(template.TextFrom(document, element.Line, element.Column))
	before := lineComment.ReplaceAllString(document.Text[max(end-contentLead, 0):end], "")
	return renderValue.MatchString(before) || objectValue.MatchString(before) && !otherBranch.MatchString(before) && fillsElements.MatchString(document.Text)
}

var lineComment = regexp.MustCompile(`(?m)//[^\n]*$`)

var templateOutlet = regexp.MustCompile(`ngTemplateOutlet\]?\s*(?:=\s*["'])?\s*([A-Za-z_$][\w$]*)`)
var templateText = regexp.MustCompile(`\{\{[^}]*\}\}|>[^<>{}]*[A-Za-z][^<>{}]*<`)

func rendersTextTemplate(element *template.MarkupElement, document *template.MarkupDocument) bool {
	// The markup tree drops `<ng-container>`, so the button's content is read from the source.
	content, _, closed := strings.Cut(template.TextFrom(document, element.Line, element.Column), "</button>")
	outlet := templateOutlet.FindStringSubmatch(content)
	if !closed || outlet == nil {
		return false
	}
	declared := regexp.MustCompile(`(?s)<ng-template\s[^>]*#` + regexp.QuoteMeta(outlet[1]) + `[\s>=/].*?</ng-template>`).FindString(document.Text)
	return templateText.MatchString(declared)
}

// A form submits with its first submit button on Enter, so some add an empty hidden one that nobody else can reach.
func isImplicitSubmitter(element *template.MarkupElement) bool {
	kind, _ := template.StaticAttributeText(element, "type")
	tabindex, _ := template.StaticAttributeText(element, "tabindex")
	classes := layerClasses(element)
	return kind == "submit" && tabindex == "-1" && classes["hidden"] && len(element.Children) == 0
}

var sliderArrow = regexp.MustCompile(`(?i)(?:navigation-(?:next|prev)-el\s*=|\b(?:next|prev)El['"]?\s*:)\s*\{?\s*['"\x60]([#.][\w-]+)`)

// isSliderArrow: slider libraries take their arrow buttons by selector and label them when they start.
func isSliderArrow(element *template.MarkupElement, document *template.MarkupDocument) bool {
	arrows := sliderArrowSelectors(document)
	if len(arrows) == 0 {
		return false
	}
	id, _ := template.StaticAttributeText(element, "id")
	class, _ := template.StaticAttributeText(element, "class")
	return slices.ContainsFunc(arrows, func(selector string) bool {
		name := selector[1:]
		return selector[0] == '#' && name == id || selector[0] == '.' && slices.Contains(strings.Fields(class), name)
	})
}

type sliderArrowsKey struct{}

// sliderArrowSelectors is read once per document, because pages can hold many buttons without a name.
func sliderArrowSelectors(document *template.MarkupDocument) []string {
	return document.Memo(sliderArrowsKey{}, func() any {
		var selectors []string
		for _, arrow := range sliderArrow.FindAllStringSubmatch(document.Text, -1) {
			selectors = append(selectors, arrow[1])
		}
		return selectors
	}).([]string)
}

var namingProperties = []string{"textContent", "innerText", "title", "ariaLabel"}

// An empty label names nothing.
var labellingCall = `setAttribute\(\s*['"\x60](?:aria-label|title)['"\x60]\s*,\s*(?:[^\s'"\x60]|'[^']|"[^"]|\x60[^\x60])`
var nameProperties = `\??\.(?:(?:` + strings.Join(namingProperties, "|") + `)\s*=[^=]|` + labellingCall + `)`
var givesName = regexp.MustCompile(`^` + nameProperties)
var namedVariable = regexp.MustCompile(`([\w$]+)\??\.(?:(?:` + strings.Join(namingProperties, "|") + `)\s*=|` + labellingCall + `)`)

// Many pages shorten getElementById to a function of their own, such as `$`.
var idLookup = regexp.MustCompile(`(?:([\w$]+)\s*[:=]\s*(?:document\.)?)?[\w$]+(?:<[\w$]+>)?\(\s*['"]([^'"\n]*)['"]\s*\)`)

type namedIdsKey struct{}

// idsNamedByScript holds the ids, or `#id` selectors, of the elements that the page or its component script names.
func idsNamedByScript(context *RuleContext) map[string]bool {
	return context.Document.Memo(namedIdsKey{}, func() any {
		ids := IdsChanged(context.Document.Text, idLookup, namedVariable, givesName)
		maps.Copy(ids, IdsChanged(ComponentScript(context), idLookup, namedVariable, givesName))
		return ids
	}).(map[string]bool)
}

// scriptWritesName finds the script variable that holds the button, by its id or its template reference, and an
// assignment of its name.
func scriptWritesName(element *template.MarkupElement, context *RuleContext) bool {
	if id, found := template.StaticAttributeText(element, "id"); found && id != "" {
		ids := idsNamedByScript(context)
		return ids[id] || ids["#"+id]
	}
	reference := templateReference.FindStringSubmatch(angularOpeningTag.FindString(template.TextFrom(context.Document, element.Line, element.Column)))
	return reference != nil && writesNameByReference(ComponentScript(context), reference[1])
}

var templateReference = regexp.MustCompile(`\s#([A-Za-z_$][\w$]*)[\s=/>]`)
var viewChild = regexp.MustCompile(`(?:^|[^\w$])ViewChild\(\s*['"]([\w$]+)['"][^\n]*?\)\s*(?:(?:private|public|protected|readonly)\s+)*([\w$]+)`)

const nativeElement = `this\.([\w$]+)\??\.nativeElement`

var localElement = regexp.MustCompile(`([\w$]+)\s*=\s*(?:<[\w$]+>\s*)?` + nativeElement + `\b`)
var elementNameWrite = regexp.MustCompile(`(?:` + nativeElement + `|([\w$]+))` + nameProperties)

func writesNameByReference(source, reference string) bool {
	var property string
	for _, child := range viewChild.FindAllStringSubmatch(source, -1) {
		if child[1] == reference {
			property = child[2]
			break
		}
	}
	if property == "" {
		return false
	}
	locals := map[string]bool{}
	for _, local := range localElement.FindAllStringSubmatch(source, -1) {
		if local[2] == property {
			locals[local[1]] = true
		}
	}
	for _, write := range elementNameWrite.FindAllStringSubmatch(source, -1) {
		if write[1] == property || locals[write[2]] {
			return true
		}
	}
	return false
}

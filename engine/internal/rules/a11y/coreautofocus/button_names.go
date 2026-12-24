package coreautofocus

import (
	"regexp"
	"slices"
	"strings"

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
	case scriptWritesName(element, context):
		return "The script of this component writes the button's text or title when it runs."
	}
	return ""
}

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

const nameProperties = `\??\.(?:textContent|innerText|title|ariaLabel)\s*=[^=]`

// scriptWritesName finds the script variable that holds the button, by its id or its template reference, and an
// assignment of its name.
func scriptWritesName(element *template.MarkupElement, context *RuleContext) bool {
	if id, found := template.StaticAttributeText(element, "id"); found && id != "" {
		return writesNameById(context.Document.Text, id) || writesNameById(ComponentScript(context), id)
	}
	reference := templateReference.FindStringSubmatch(angularOpeningTag.FindString(template.TextFrom(context.Document, element.Line, element.Column)))
	return reference != nil && writesNameByReference(ComponentScript(context), reference[1])
}

var templateReference = regexp.MustCompile(`\s#([A-Za-z_$][\w$]*)[\s=/>]`)

func writesNameById(source, id string) bool {
	if !strings.Contains(source, id) {
		return false
	}
	quoted := regexp.QuoteMeta(id)
	held := regexp.MustCompile(`([\w$]+)\s*[:=]\s*document\.(?:getElementById\(\s*['"]` + quoted + `['"]|querySelector\(\s*['"]#` + quoted + `['"])\s*\)`)
	return slices.ContainsFunc(held.FindAllStringSubmatch(source, -1), func(variable []string) bool {
		return regexp.MustCompile(`(?:^|[^\w$])` + regexp.QuoteMeta(variable[1]) + nameProperties).MatchString(source)
	})
}

func writesNameByReference(source, reference string) bool {
	property := regexp.MustCompile(`ViewChild\(\s*['"]` + regexp.QuoteMeta(reference) + `['"][^\n]*\)\s*(?:(?:private|public|protected|readonly)\s+)*([\w$]+)`).FindStringSubmatch(source)
	if property == nil {
		return false
	}
	native := `this\.` + regexp.QuoteMeta(property[1]) + `\??\.nativeElement`
	holders := []string{native}
	for _, local := range regexp.MustCompile(`([\w$]+)\s*=\s*(?:<[\w$]+>\s*)?`+native+`\b`).FindAllStringSubmatch(source, -1) {
		holders = append(holders, `\b`+regexp.QuoteMeta(local[1]))
	}
	return regexp.MustCompile(`(?:` + strings.Join(holders, "|") + `)` + nameProperties).MatchString(source)
}

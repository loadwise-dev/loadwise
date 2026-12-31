package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// The attributes whose presence would have kept each rule quiet.
var attributesThatSettle = map[string][]string{
	"a11y-html-missing-lang":          {"lang"},
	"a11y-img-missing-alt":            {"alt", "title", "aria-label", "aria-labelledby"},
	"a11y-iframe-missing-title":       {"title", "aria-label", "aria-labelledby"},
	"a11y-button-missing-name":        {"title", "aria-label", "aria-labelledby"},
	"a11y-missing-form-label":         {"title", "aria-label", "aria-labelledby"},
	"a11y-aria-role-missing-checked":  {"aria-checked"},
	"a11y-svg-image-missing-name":     {"title", "aria-label", "aria-labelledby"},
	"a11y-link-text-not-descriptive":  {"aria-label", "aria-labelledby"},
	"a11y-placeholder-link-action":    {"href"},
	"a11y-input-missing-autocomplete": {"autocomplete"},
}

// Prefixes that make a template engine or a script write the attribute named after them: Thymeleaf, QWeb, Alpine, Vue,
// AngularJS, angular-translate, JSF pass-through attributes, Datastar and the usual translation attributes.
var bindingPrefixes = []string{
	"th:", "data-th-", "t-att-", "t-attf-", "x-bind:", "v-bind:", ":", "ng-attr-", "data-ng-attr-", "pt:", "jsf:",
	"data-attr-", "data-bind-", "data-i18n-", "data-l10n-", "translate-attr-", "data-translate-attr-",
}

// Thymeleaf sets two attributes at once with these.
var pairedBindings = map[string][]string{"alt-title": {"alt", "title"}, "lang-xmllang": {"lang"}}

// Attributes whose value lists the attributes to write.
var attributeList = regexp.MustCompile(`^(?:(?:data-)?th[:-]attr(?:append|prepend)?|tal:attributes|i18n:attributes|py:attrs|data-bind|wicket:message|t-att|x-bind|data-attrs?|data-i18n(?:-attrs?)?|data-l10n-attrs|(?:data-)?translate-attr)$`)

// Attributes that replace the text of the element.
var contentBindings = []string{
	"th:text", "th:utext", "data-th-text", "data-th-utext", "x-text", "x-html", "ng-bind", "ng-bind-html", "tal:content", "t-esc", "t-out",
}

// Rules about the text of an element.
var textRules = []string{"a11y-button-missing-name", "a11y-link-text-not-descriptive"}

const (
	suppliedByTemplateReason = "The template engine or a script sets this attribute when the page is rendered. Check the value it supplies."
	replacedMarkupReason     = "The template engine replaces this markup when it renders the page, so what is written here is only a placeholder."
)

// explainTemplateMarkup marks a finding about an attribute or an element that a template engine writes at run time.
func explainTemplateMarkup(result *rule.Finding, element *template.MarkupElement, context *RuleContext) {
	if result.String("contextualReason") != "" {
		return
	}
	if reason := templateMarkupReason(result.RuleID(), element, context); reason != "" {
		result.Set("contextualReason", reason)
	}
}

func templateMarkupReason(ruleID string, element *template.MarkupElement, context *RuleContext) string {
	switch {
	case attributesThatSettle[ruleID] != nil && isRenderDefault(element, context.Document):
		return renderDefaultReason
	case ruleID == "a11y-placeholder-link-action" && operatedByTabDirective(element, context):
		return tabDirectiveReason
	case ruleID == "a11y-placeholder-link-action" && hrefWrittenOnLoad(element, context):
		return scriptWrittenHrefReason
	case suppliesAny(element, attributesThatSettle[ruleID], context.Document),
		slices.Contains(textRules, ruleID) && hasContentBinding(element):
		return suppliedByTemplateReason
	case slices.Contains(textRules, ruleID) && translatedByDirective(element, context):
		return translationDirectiveReason
	case slices.Contains(textRules, ruleID) && namedByLocalisationScript(element, context):
		return localisedTextReason
	case slices.Contains(textRules, ruleID) && namedByKeyedAttribute(element, context):
		return keyedAttributeReason
	case slices.Contains(attributesThatSettle[ruleID], "aria-label") && labelledByPageScript(element, context):
		return keyedAttributeReason
	case ruleID == "a11y-button-missing-name" && namedByPageScript(element, context):
		return scriptNamedButtonReason
	case slices.Contains(jqueryNamedRules, ruleID) && namedByJqueryOnLoad(element, context):
		return jqueryNameReason
	case ruleID == "a11y-html-missing-lang":
		return unrenderedWrapperReason(element, context)
	case replacedAtRunTime(element, context):
		return replacedMarkupReason
	case ruleID == "a11y-missing-form-label" && labelledAtRunTime(element, context.Document):
		return "The template engine generates the ids that tie labels to fields here. Check that this field and its label get the same one."
	case ruleID == "a11y-clickable-non-interactive" && madeInteractiveByDirective(element, context):
		return libraryDirectiveReason
	case ruleID == "a11y-img-missing-alt" && componentWritesAlt(element, context):
		return "The component class behind this markup sets this attribute. Check the value it supplies."
	}
	return scriptWrittenNameReason(ruleID, element, context)
}

func suppliesAny(element *template.MarkupElement, names []string, document *template.MarkupDocument) bool {
	if len(names) == 0 {
		return false
	}
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return slices.ContainsFunc(names, func(name string) bool {
			return bindsAttribute(attribute, name) && !lacksTranslateDirective(element, attribute) || listsAttribute(attribute, name, document)
		})
	})
}

func bindsAttribute(attribute *template.MarkupAttribute, name string) bool {
	if attribute.Value.Kind == staticValueKind && strings.TrimSpace(attribute.Value.Text) == "" {
		return false
	}
	return slices.ContainsFunc(bindingPrefixes, func(prefix string) bool {
		bound, prefixed := strings.CutPrefix(attribute.Name, prefix)
		return prefixed && (bound == name || slices.Contains(pairedBindings[bound], name))
	})
}

// listsAttribute reads `title=…,aria-label=…`, `title value; alt value`, `attr: { title: value }` and `[title]key`.
func listsAttribute(attribute *template.MarkupAttribute, name string, document *template.MarkupDocument) bool {
	if !attributeList.MatchString(attribute.Name) {
		return false
	}
	list := attribute.Value.Text
	if attribute.Value.Kind == dynamicValueKind {
		list = template.WrittenValue(document, attribute)
	}
	if attribute.Name == "data-bind" {
		list = knockoutAttributes(list)
	}
	for start := 0; ; {
		found := strings.Index(list[start:], name)
		if found < 0 {
			return false
		}
		start += found + len(name)
		if standsAlone(list, start-len(name), start) {
			return true
		}
	}
}

var knockoutAttributeBinding = regexp.MustCompile(`(?:^|[,\s{])["']?attr["']?\s*:\s*\{`)

// knockoutAttributes is the object after `attr:`. The other Knockout bindings use names for classes, events and styles.
func knockoutAttributes(bindings string) string {
	start := knockoutAttributeBinding.FindStringIndex(bindings)
	if start == nil {
		return ""
	}
	depth := 1
	for offset, character := range bindings[start[1]:] {
		switch character {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth == 0 {
			return bindings[start[1] : start[1]+offset]
		}
	}
	return ""
}

// standsAlone is true for a name at the start of an entry that a value, or the end of the list, follows.
func standsAlone(list string, start, end int) bool {
	before, after := strings.TrimRight(list[:start], " \t\r\n\"'"), strings.TrimLeft(list[end:], "\"'")
	startsEntry := before == "" || strings.ContainsAny(before[len(before)-1:], ",;{[")
	return startsEntry && (after == "" || strings.ContainsAny(after[:1], "=:]; \t\r\n"))
}

func hasContentBinding(element *template.MarkupElement) bool {
	return slices.ContainsFunc(contentBindings, func(name string) bool { return template.MaySupplyName(element, name) })
}

// replacedAtRunTime is true for an element that a template engine swaps for another or drops, alone or with the content
// of an element around it.
func replacedAtRunTime(element *template.MarkupElement, context *RuleContext) bool {
	return isReplaced(element) || slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		return (isReplaced(ancestor) || hasReplacedContent(ancestor)) && !closesItself(ancestor, context.Document)
	})
}

// closesItself: template engines end `<div th:replace="…" />` at once, where HTML reads on and nests what follows in it.
func closesItself(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return strings.HasSuffix(openingTag.FindString(template.TextFrom(document, element.Line, element.Column)), "/>")
}

func isReplaced(element *template.MarkupElement) bool {
	return hasThymeleaf(element, "replace") || template.MaySupplyName(element, "tal:replace") ||
		template.IsStaticValue(element, "th:remove", "all") || template.IsStaticValue(element, "data-th-remove", "all")
}

func hasReplacedContent(element *template.MarkupElement) bool {
	return element.TagName == "wicket:remove" || element.TagName == "wicket:preview" || hasContentBinding(element) ||
		hasThymeleaf(element, "insert") || hasThymeleaf(element, "include")
}

func hasThymeleaf(element *template.MarkupElement, name string) bool {
	return template.MaySupplyName(element, "th:"+name) || template.MaySupplyName(element, "data-th-"+name)
}

var thymeleafField = regexp.MustCompile(`^[*$]\{\s*([\w.]+)\s*\}$`)

type runTimeLabelsKey struct{}

type runTimeLabels struct {
	// targets are the ids and the expressions that labels point at.
	targets map[string]bool
	// computed: a label takes its target from an expression; unreadable: from one in a list of attributes.
	computed, unreadable bool
	// components are the Wicket fields that labels name.
	components map[string]bool
}

func runTimeLabelsOf(document *template.MarkupDocument) runTimeLabels {
	return document.Memo(runTimeLabelsKey{}, func() any {
		labels := runTimeLabels{targets: map[string]bool{}, components: map[string]bool{}}
		for _, element := range template.WalkElements(document.Roots) {
			if element.TagName != "label" {
				continue
			}
			written, _ := template.StaticAttributeText(element, "for")
			expression, computed := runTimeValue(element, "for", document)
			labels.targets[written], labels.targets[expression] = true, true
			labels.computed = labels.computed || computed
			labels.unreadable = labels.unreadable || computed && expression == ""
			component, _ := template.StaticAttributeText(element, "wicket:for")
			labels.components[component] = true
		}
		delete(labels.targets, "")
		return labels
	}).(runTimeLabels)
}

// runTimeValue is the expression that supplies an attribute. It is "" when a list of attributes holds it, which
// is not read further.
func runTimeValue(element *template.MarkupElement, name string, document *template.MarkupDocument) (expression string, computed bool) {
	for _, attribute := range element.Attributes {
		if listsAttribute(attribute, name, document) {
			return "", true
		}
		if !bindsAttribute(attribute, name) {
			continue
		}
		return strings.Trim(strings.Join(strings.Fields(attribute.Value.Text), ""), "'"), true
	}
	return "", false
}

// labelledAtRunTime: the engine writes the id of the field, and a label of the page points at the same one. Thymeleaf's
// `th:field` writes the field's own name as its id.
func labelledAtRunTime(field *template.MarkupElement, document *template.MarkupDocument) bool {
	labels := runTimeLabelsOf(document)
	component, _ := template.StaticAttributeText(field, "wicket:id")
	if labels.components[component] && component != "" {
		return true
	}
	for _, name := range []string{"th:field", "data-th-field"} {
		expression, _ := template.StaticAttributeText(field, name)
		bound := thymeleafField.FindStringSubmatch(strings.TrimSpace(expression))
		if bound != nil && (labels.unreadable || labels.targets[bound[1]]) {
			return true
		}
	}
	expression, computed := runTimeValue(field, "id", document)
	if !computed {
		return false
	}
	return labels.unreadable || labels.targets[expression] || (expression == "" && labels.computed)
}

// componentWritesAlt reads the class that Wicket requires beside a template, for a statement that names both this image
// and the attribute.
func componentWritesAlt(image *template.MarkupElement, context *RuleContext) bool {
	component, _ := template.StaticAttributeText(image, "wicket:id")
	if component == "" || context.FileSystem == nil || !isAbsolutePath(context.Document.File) {
		return false
	}
	page := tspath.NormalizePath(context.Document.File)
	class, read := context.FileSystem.ReadFile(strings.TrimSuffix(page, tspath.GetAnyExtensionFromPath(page, nil, false)) + ".java")
	return read && slices.ContainsFunc(strings.Split(class, ";"), func(statement string) bool {
		return strings.Contains(statement, `"alt"`) && strings.Contains(statement, `"`+component+`"`)
	})
}

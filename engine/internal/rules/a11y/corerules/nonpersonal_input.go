package corerules

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// An email type or id is only a hint. Keep the finding for review when the
// nearby action supplies independent evidence of a different field purpose.
func nonPersonalInputReason(element *template.MarkupElement, context *RuleContext) string {
	ancestors := context.Ancestors
	if len(ancestors) == 0 || template.HasAttribute(element, "form") {
		return ""
	}
	parent := ancestors[len(ancestors)-1]
	if template.IsStaticValue(element, "type", "email") {
		switch {
		case invitedAddress(element, parent, context.Document):
			return "This field appears to invite another person. Check whose email address the form expects."
		case len(ancestors) > 1 && createsEmployee(element, ancestors[len(ancestors)-2]):
			return "This field appears to create an employee record. Check whether the address belongs to the person filling out the form."
		case namesNewSegment(element, parent, context.Document):
			return "This field appears to name a saved segment. Check whether its email type is intentional before enabling personal autocomplete."
		}
	} else if submitsSearch(element, context) {
		return "This text field appears to submit a search term. Check whether the email identifier describes its purpose."
	}
	return ""
}

var invitationRoleEmail = regexp.MustCompile(`(?i)^(?:manager|admin|member|owner|invitee)\w*email$`)
var invitationNotice = regexp.MustCompile(`(?i)^<span\b[^<>]*>\s*(?:the )?(?:user|manager|member|person) will be (?:created and )?invited\b[^<>{}]*</span>`)

func invitedAddress(element, parent *template.MarkupElement, document *template.MarkupDocument) bool {
	id, _ := template.StaticAttributeText(element, "id")
	name, _ := template.StaticAttributeText(element, "name")
	if parent.TagName != "fieldset" || !invitationRoleEmail.MatchString(id) || name != id {
		return false
	}
	children := parent.Children
	if len(children) != 3 || children[2] != element || children[0].TagName != "label" {
		return false
	}
	target, _ := template.StaticAttributeText(children[0], "for")
	hint := children[1]
	return target == id && hint.TagName == "span" && invitationNotice.MatchString(template.TextFrom(document, hint.Line, hint.Column))
}

func createsEmployee(element, group *template.MarkupElement) bool {
	value := template.AttributeNamed(element, "value")
	if value == nil || value.Value.ValueField != "employeeEmail" || !template.HasAttribute(element, "onchange") {
		return false
	}
	if hasGroupedControl(group, "input", func(control *template.MarkupElement) bool {
		return template.IsStaticValue(control, "type", "password")
	}) {
		return false
	}
	return hasGroupedControl(group, "input", func(control *template.MarkupElement) bool {
		field := template.AttributeNamed(control, "value")
		return field != nil && field.Value.ValueField == "employeeName" && !template.HasAttribute(control, "form")
	}) && hasGroupedControl(group, "button", func(button *template.MarkupElement) bool {
		action := template.AttributeNamed(button, "onclick")
		return action != nil && (action.HandlerText == "createEmployee" || action.HandlerText == "addEmployee") && !template.HasAttribute(button, "form")
	})
}

var createSegmentLabel = regexp.MustCompile(`^<span\b[^<>]*>\s*(?:(?i:Create segment)|\{\s*(?:\w+\.)?t\(\s*["'](?:[\w.-]+\.)?create[_-]?[Ss]egment["']\s*\)\s*\})\s*</span>`)

// A field named "name" can be personal. Require an explicit update/new
// choice for a saved segment in the same group.
func namesNewSegment(element, parent *template.MarkupElement, document *template.MarkupDocument) bool {
	if !template.IsStaticValue(element, "name", "name") || !template.IsStaticValue(element, "id", "name") || !element.IsConditional {
		return false
	}
	children := parent.Children
	if len(children) < 3 || children[len(children)-1] != element {
		return false
	}
	update, create := children[len(children)-3], children[len(children)-2]
	option := func(label *template.MarkupElement, value string) string {
		if label.TagName != "label" || len(label.Children) != 2 {
			return ""
		}
		choice := label.Children[0]
		if choice.TagName != "input" || !template.IsStaticValue(choice, "type", "radio") || !template.IsStaticValue(choice, "value", value) {
			return ""
		}
		name, _ := template.StaticAttributeText(choice, "name")
		return name
	}
	if name := option(update, "update"); name == "" || name != option(create, "new") {
		return false
	}
	label := create.Children[1]
	return label.TagName == "span" && createSegmentLabel.MatchString(template.TextFrom(document, label.Line, label.Column))
}

var searchInputFile = regexp.MustCompile(`(?i)(?:^|[/\\])search(?:input|box|field)\.[jt]sx$`)
var submitSearchValue = regexp.MustCompile(`^\(\s*\)\s*=>\s*(?:onSubmit|onSearch)\(\s*(value|query|term|searchTerm|searchQuery)\s*\)$`)

func submitsSearch(element *template.MarkupElement, context *RuleContext) bool {
	if len(context.Ancestors) < 2 || !searchInputFile.MatchString(context.Document.File) || !template.IsStaticValue(element, "id", "email") ||
		template.HasAttribute(element, "name") || template.HasAttribute(element, "type") || !template.HasAttribute(element, "onchange") {
		return false
	}
	hint := template.AttributeNamed(element, "placeholder")
	value := template.AttributeNamed(element, "value")
	if hint == nil || hint.Value.Kind != dynamicValueKind || strings.TrimSpace(template.WrittenValue(context.Document, hint)) != "placeholder" ||
		value == nil || value.Value.ValueField == "" {
		return false
	}

	group := context.Ancestors[len(context.Ancestors)-2]
	if len(group.Children) != 2 || group.Children[0] != context.Ancestors[len(context.Ancestors)-1] {
		return false
	}
	button := group.Children[1]
	action := template.AttributeNamed(button, "onclick")
	if button.TagName != "button" || action == nil || template.HasAttribute(button, "form") {
		return false
	}
	submit := submitSearchValue.FindStringSubmatch(action.HandlerText)
	return submit != nil && submit[1] == value.Value.ValueField
}

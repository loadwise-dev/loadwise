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
	if reason := adminAddressPurpose(element, parent, context); reason != "" {
		return reason
	}
	if editsEmailList(element) {
		return "This field adds and removes email addresses. Check whether the list is for other recipients."
	}
	if template.IsStaticValue(element, "type", "email") {
		switch {
		case teamBillingAddress(element, context):
			return "This editor displays a team billing address. Check whether it expects the visitor's own email."
		case len(ancestors) > 1 && deviceAddress(element, ancestors[len(ancestors)-2]):
			return "This address appears to deliver content to a device. Check whether personal email autocomplete is appropriate."
		case invitedAddress(element, parent, context.Document):
			return "This field appears to invite another person. Check whose email address the form expects."
		case len(ancestors) > 1 && createsEmployee(element, ancestors[len(ancestors)-2]):
			return "This field appears to create an employee record. Check whether the address belongs to the person filling out the form."
		case namesNewSegment(element, parent, context.Document):
			return "This field appears to name a saved segment. Check whether its email type is intentional before enabling personal autocomplete."
		case serverContact(element, context):
			return "This address appears to be a server contact setting. Check whether it belongs to the person editing the settings."
		case provisionsUser(element, context):
			return "This form appears to add another user. Check whose email address it expects."
		}
	} else if submitsSearch(element, context) {
		return "This text field appears to submit a search term. Check whether the email identifier describes its purpose."
	}
	return ""
}

var addEmail = regexp.MustCompile(`\b(?:handleAddEmail|addEmail)\(\s*\w+\.(?:currentTarget|target)\.value\s*\)`)
var removeLastEmail = regexp.MustCompile(`\b(?:handleRemoveEmail|removeEmail)\(\s*\w+\[\w+\.length\s*-\s*1\]\s*\)`)

func editsEmailList(element *template.MarkupElement) bool {
	if !template.IsStaticValue(element, "id", "email") || template.HasAttribute(element, "name") ||
		!template.IsStaticValue(element, "type", "text") && !template.IsStaticValue(element, "type", "email") {
		return false
	}
	key := template.AttributeNamed(element, "onkeydown")
	blur := template.AttributeNamed(element, "onblur")
	return key != nil && blur != nil && addEmail.MatchString(blur.HandlerText) &&
		addEmail.MatchString(key.HandlerText) && removeLastEmail.MatchString(key.HandlerText)
}

func deviceAddress(element, section *template.MarkupElement) bool {
	hint, _ := template.StaticAttributeText(element, "placeholder")
	return strings.HasSuffix(strings.ToLower(hint), "@kindle.com") && hasGroupedControl(section, "select", func(control *template.MarkupElement) bool {
		return template.IsStaticValue(control, "id", "device-platform") && !template.HasAttribute(control, "form")
	})
}

var teamBillingDisplay = regexp.MustCompile(`(?i)^<div\b[^<>]*>\s*\{\s*(?:current|active)?(?:team|organization|workspace)\??\.billingEmail\s*(?:\}|\|\||\?\?)`)

func teamBillingAddress(element *template.MarkupElement, context *RuleContext) bool {
	value := template.AttributeNamed(element, "value")
	ancestors := context.Ancestors
	if value == nil || value.Value.ValueField != "billingEmail" || len(ancestors) < 3 {
		return false
	}
	// The read-only alternative to the editor must show who owns the address.
	editor := ancestors[len(ancestors)-2]
	siblings := ancestors[len(ancestors)-3].Children
	for index, child := range siblings {
		if index > 0 && siblings[index-1] == editor && editor.IsConditional && child.IsConditional {
			return hasGroupedControl(child, "div", func(display *template.MarkupElement) bool {
				return teamBillingDisplay.MatchString(template.TextFrom(context.Document, display.Line, display.Column))
			})
		}
	}
	return false
}

func serverContact(element *template.MarkupElement, context *RuleContext) bool {
	ancestors := context.Ancestors
	if len(ancestors) < 3 || !strings.HasSuffix(context.Document.File, ".vue") {
		return false
	}
	section := ancestors[len(ancestors)-3]
	field := ancestors[len(ancestors)-1]
	if section.TagName != "section" || ancestors[len(ancestors)-2].TagName != "div" ||
		!template.IsStaticValue(field, "label", "contact email") {
		return false
	}
	// Both field labels must refer to the inputs bound to the same record.
	binding := func(wrapper, input *template.MarkupElement) string {
		target, _ := template.StaticAttributeText(wrapper, "for")
		id, _ := template.StaticAttributeText(input, "id")
		if target == "" || id != target || template.HasAttribute(input, "form") {
			return ""
		}
		model := template.AttributeNamed(input, "value")
		if model == nil || !strings.HasPrefix(template.TextFrom(context.Document, model.Line, model.Column), "v-model=") {
			return ""
		}
		return template.WrittenValue(context.Document, model)
	}
	record, found := strings.CutSuffix(binding(field, element), ".contact_email")
	if !found || record == "" {
		return false
	}
	for _, child := range section.Children {
		if child.TagName == field.TagName && template.IsStaticValue(child, "label", "server name") &&
			len(child.Children) == 1 && child.Children[0].TagName == "input" && binding(child, child.Children[0]) == record+".name" {
			return true
		}
	}
	return false
}

var userAddedNotice = regexp.MustCompile(`(?i)^<div\b[^<>]*>\s*user added[.!]\s+they can (?:now )?(?:log|sign) in\b`)

func provisionsUser(element *template.MarkupElement, context *RuleContext) bool {
	if !template.HasAttribute(element, "onchange") {
		return false
	}
	for index := len(context.Ancestors) - 1; index >= 0; index-- {
		form := context.Ancestors[index]
		if form.TagName != "form" {
			continue
		}
		if !template.HasAttribute(form, "onsubmit") {
			return false
		}
		// An add-user action can be self-registration. Require an alert in
		// this form describing how the new user can sign in, in third person.
		notice := false
		for _, child := range form.Children {
			if child.TagName == "div" && template.IsStaticValue(child, "role", "alert") &&
				userAddedNotice.MatchString(template.TextFrom(context.Document, child.Line, child.Column)) {
				notice = true
				break
			}
		}
		if !notice {
			return false
		}
		submit := false
		for _, control := range template.WalkElements(form.Children) {
			if control.TagName == "form" {
				return false
			}
			if control.TagName != "input" || control == element {
				continue
			}
			if template.IsStaticValue(control, "type", "email") || template.IsStaticValue(control, "type", "password") {
				return false
			}
			if template.IsStaticValue(control, "type", "submit") && !template.HasAttribute(control, "form") && template.IsStaticValue(control, "value", "add user") {
				submit = true
			}
		}
		return submit
	}
	return false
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

package corerules

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func adminAddressPurpose(element, parent *template.MarkupElement, context *RuleContext) string {
	if parent == nil || !strings.HasSuffix(context.Document.File, ".html") ||
		template.HasAttribute(element, "aria-label") || template.HasAttribute(element, "aria-labelledby") || template.HasAttribute(element, "title") ||
		template.HasAttribute(element, "id") && !template.IsStaticValue(element, "id", "email") {
		return ""
	}
	// A descriptive placeholder may identify the account holder directly.
	if template.HasAttribute(element, "placeholder") {
		hint, _ := template.StaticAttributeText(element, "placeholder")
		if !strings.Contains(hint, "@") || strings.ContainsAny(hint, " \t\r\n") {
			return ""
		}
	}
	if invitationRecipient(element, context) {
		return "This invitation targets a recipient. Check whether the form expects somebody else's address."
	}
	if template.IsStaticValue(element, "type", "email") {
		if smtpTestAddress(element, parent, context.Document) {
			return "This address is a mail test destination. Check whether it should use the visitor's address."
		}
		if parent.TagName == "label" && managedAccountEmail(element, parent, context) {
			return "This form manages account roles and status. Check whose email it expects."
		}
	}
	return ""
}

var recipientLabel = regexp.MustCompile(`(?i)^<label\b[^<>]*>\s*recipient e-?mail(?: address)?\s*:?\s*</label>`)

func invitationRecipient(element *template.MarkupElement, context *RuleContext) bool {
	if !template.IsStaticValue(element, "name", "email") || len(context.Ancestors) < 3 ||
		!template.IsStaticValue(element, "type", "text") && !template.IsStaticValue(element, "type", "email") {
		return false
	}
	// Match the recipient group and its outbound submit in the same form.
	parents := context.Ancestors[len(context.Ancestors)-3:]
	form, group, wrapper := parents[0], parents[1], parents[2]
	if form.TagName != "form" || group.TagName != "div" || wrapper.TagName != "div" ||
		len(group.Children) != 2 || group.Children[1] != wrapper {
		return false
	}
	action, _ := template.StaticAttributeText(form, "action")
	label := group.Children[0]
	if !inviteName.Test(action) || !template.IsStaticValue(form, "method", "post") ||
		!template.IsStaticValue(label, "for", "email") || !recipientLabel.MatchString(template.TextFrom(context.Document, label.Line, label.Column)) {
		return false
	}
	return hasGroupedControl(form, "input", func(submit *template.MarkupElement) bool {
		return !template.HasAttribute(submit, "form") && template.IsStaticValue(submit, "type", "submit") &&
			template.IsStaticValue(submit, "value", "send invitation")
	})
}

var smtpDestination = regexp.MustCompile(`(?i)^<legend\b[^<>]*>\s*(?:to e-?mail|\{\{\s*[\w.]+\s+["'][\w.]*\.toEmail["']\s*\}\})\s*</legend>`)
var smtpTestAction = regexp.MustCompile(`(?i)^(?:(?:do|run)?smtpTest|testSmtp|sendTestEmail)\s*\(`)

func smtpTestAddress(element, parent *template.MarkupElement, document *template.MarkupDocument) bool {
	if parent.TagName != "fieldset" || len(parent.Children) != 3 || parent.Children[1] != element {
		return false
	}
	label, button := parent.Children[0], parent.Children[2]
	return button.TagName == "button" && !template.HasAttribute(button, "form") &&
		template.IsStaticValue(button, "type", "button") &&
		testAddressBinding.MatchString(template.WrittenValue(document, template.AttributeNamed(element, "value"))) &&
		smtpTestAction.MatchString(template.WrittenValue(document, template.AttributeNamed(button, "onclick"))) &&
		smtpDestination.MatchString(template.TextFrom(document, label.Line, label.Column))
}

var emailLabel = regexp.MustCompile(`(?i)^<label\b[^<>]*>\s*(?:e-?mail(?: address)?|\{\{\s*[\w.]+\s+["'][\w.]*\.email["']\s*\}\})\s*:?\s*<input\b`)

var roleField = regexp.MustCompile(`(?i)^(?:user_?)?role(?:_?id)?$`)

// A role picker alone can belong to sign-up. Require a username, roles and
// explicit account enable/disable controls bound to the same record.
func managedAccountEmail(element, label *template.MarkupElement, context *RuleContext) bool {
	if !template.IsStaticValue(element, "name", "email") || len(label.Children) != 1 ||
		!emailLabel.MatchString(template.TextFrom(context.Document, label.Line, label.Column)) {
		return false
	}
	binding := func(control *template.MarkupElement) string {
		value := template.AttributeNamed(control, "value")
		if value == nil || !value.TwoWayBinding {
			return ""
		}
		return template.WrittenValue(context.Document, value)
	}
	record, ok := strings.CutSuffix(binding(element), ".email")
	if !ok || record == "" {
		return false
	}
	for index := len(context.Ancestors) - 1; index >= 0; index-- {
		form := context.Ancestors[index]
		if form.TagName != "form" {
			continue
		}
		var username, status, role bool
		for _, control := range template.WalkElements(form.Children) {
			if control.TagName == "form" {
				return false
			}
			if (control.TagName != "select" && control.TagName != "input") || template.HasAttribute(control, "form") {
				continue
			}
			field, same := strings.CutPrefix(binding(control), record+".")
			if !same {
				continue
			}
			if control.TagName == "input" {
				username = username || field == "username" && template.IsStaticValue(control, "name", "username")
			} else if field == "status" {
				status = hasAccountOption(control, "enabled") && hasAccountOption(control, "disabled")
			} else if roleField.MatchString(field) {
				role = true
			}
		}
		return username && status && role
	}
	return false
}

func hasAccountOption(selectBox *template.MarkupElement, value string) bool {
	for _, option := range selectBox.Children {
		if option.TagName == "option" && template.IsStaticValue(option, "value", value) {
			return true
		}
	}
	return false
}

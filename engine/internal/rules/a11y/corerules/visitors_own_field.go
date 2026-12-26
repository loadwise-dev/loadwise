package corerules

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Words of pages and forms people fill in about themselves. An address in any other form can belong to a contact, a
// device or a setting, and suggesting the visitor's own address there is wrong.
var visitorFormWords = regexp.MustCompile(`\b(?:auth(?:entication|enticate)?|log ?in|sign ?in|sign ?up|register|registration|forg[eo]t(?:ten)?(?: ?password)?|search pass(?:word)?|(?:reset|recover|change|current|new|confirm|repeat|your) password|password (?:reset|recovery)|(?:forgot|reset|recover|change|new|current) (?:psw|pwd)|` +
	`(?:change|confirm|verify|update|provide|resend|your|my|user) e ?mail|e ?mail (?:confirmation|verification)|(?:resend )?verification|magic link|one time code|` +
	`my (?:account|profile|details|info(?:rmation)?|name|phone|number|address)|your (?:account|profile|details|info(?:rmation)?|name|phone|number|address)|` +
	`(?:user|personal|account) (?:profile|settings|details|info(?:rmation)?)|profile|onboarding|check ?out|billing|shipping|delivery|donat(?:e|ion)|payment|card ?holder|` +
	`contact (?:us|form|support|page|html)|question(?:naire)?|report(?:er| (?:an?|this|abuse|bug|issue|problem))|reply ?to|about ?me|support|feedback|enquiry|inquiry|send (?:us (?:an? |your )?|an? |your )message|bookings?|appointments?|reservations?|enrol(?:l|ment|lment)?|newsletter|subscribe|subscription|wait ?list|stay (?:updated|in touch)|get (?:updates|notified|in touch)|notify me|` +
	`your [a-z]+ e ?mail|updates|request (?:an? )?(?:demo|access|copy|invite|invitation)|book (?:a )?(?:demo|call)|apply|application|rsvp|comment|guest|account|set ?up|accept|join)\b`)

// asksVisitor reports positive evidence that the form collects the details of the person filling it in: its words, or
// a password field, which people only choose or enter for their own account.
func asksVisitor(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	form := enclosingForm(context.Ancestors)
	nearby := nearbyText(document, element, form)
	texts := []string{
		words(projectPath(context)),
		words(writtenAttributes(document, element, fieldAttributes)),
		words(writtenAttributes(document, element, []string{"class", "form"})),
		words(nearby),
		words(labelBefore(document, element)),
	}
	if form != nil {
		texts = append(texts, words(writtenAttributes(document, form, formAttributes)), words(writtenAttributes(document, form, []string{"ng-submit"})))
	}
	return anyMatch(visitorFormWords, texts...) || passwordBeside(form, document) || ownRecord.MatchString(componentClass(context)) ||
		isContactPage(context) && !anyMatch(addressBookWords, texts...) || asksForMessage(form, document) || sendMessageLabel.MatchString(nearby)
}

var contactFile = regexp.MustCompile(`(?i)(?:^|[\\/])contact(?:[\\/](?:index|page))?(?:\.component)?\.\w+$`)
var contactHeading = regexp.MustCompile(`(?i)<h[1-6]\b[^<>]*>\s*contact\s*</h`)

// The people of an address book or customer list are contacts as well.
var addressBookWords = regexp.MustCompile(`\b(?:contacts|(?:add|create|edit|new|update|save|delete) contact)\b`)

func isContactPage(context *RuleContext) bool {
	return contactFile.MatchString(projectPath(context)) || contactHeading.MatchString(context.Document.Text)
}

// Written with a space it is a label. A function called sendMessage also writes to other people.
var sendMessageLabel = regexp.MustCompile(`(?i)\bsend message\b`)

var nameWord = regexp.MustCompile(`\bname\b`)
var emailWord = regexp.MustCompile(`\be ?mail\b`)
var messageWord = regexp.MustCompile(`\bmessage\b`)

// asksForMessage recognises a contact form by its fields: a name, an email address and a message to write.
func asksForMessage(form *template.MarkupElement, document *template.MarkupDocument) bool {
	if form == nil {
		return false
	}
	var name, email, message bool
	for _, control := range template.WalkElements(form.Children) {
		purpose := words(writtenAttributes(document, control, fieldAttributes))
		if strings.HasSuffix(strings.ToLower(control.TagName), "textarea") {
			message = message || messageWord.MatchString(purpose)
			continue
		}
		name = name || nameWord.MatchString(purpose)
		email = email || template.IsStaticValue(control, "type", "email") || emailWord.MatchString(purpose)
	}
	return name && email && message
}

// A component class that fills its form from the signed-in person, or creates that person's account.
var ownRecord = regexp.MustCompile(`\b(?i:current_?user|my_?(?:profile|account|details))\??\.e?mail\b|\.(?i:sign_?up|register)\(`)

func passwordBeside(form *template.MarkupElement, document *template.MarkupDocument) bool {
	if form == nil {
		return passwordInput.Test(document.Text)
	}
	for _, control := range template.WalkElements(form.Children) {
		kind, _ := template.StaticAttributeText(control, "type")
		name := strings.ToLower(control.TagName)
		if strings.EqualFold(kind, "password") || strings.Contains(name, "password") {
			return true
		}
	}
	return false
}

const labelReach = 12

// labelBefore is the last label written shortly above the field, translation keys included: wrappers for validation and
// icons often push the field further down than its other text.
func labelBefore(document *template.MarkupDocument, element *template.MarkupElement) string {
	firstLine := max(1, element.Line-labelReach)
	above := template.TextFrom(document, firstLine, 1)
	above = above[:len(above)-len(template.TextFrom(document, element.Line, element.Column))]
	start := strings.LastIndex(above, "<label")
	if start < 0 {
		return ""
	}
	label, _, _ := strings.Cut(above[start:], "</label")
	return markupTags.ReplaceAllString(label, " ")
}

package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The template parser doesn't track direct text on html, head or body. Check
// the whole shell so even a plain fallback message keeps the warning.
var emptyDocument = regexp.MustCompile(`(?i)^\s*(?:<!doctype\s+html>\s*)?<html>\s*<head>\s*(?:<meta\s+[^<>]+>\s*)+</head>\s*(?:<body>\s*</body>\s*)?</html>\s*$`)

var emptyJSXLayout = regexp.MustCompile(`^<html\s*>\s*<body\s*(?:/>|>\s*</body>)\s*</html>`)

// A disabled layout may return an empty shell alongside the real document.
// Expressions, attributes and scripts can all populate an apparently empty body.
func emptyAlternateLayout(document *template.MarkupDocument, root *template.MarkupElement) bool {
	if len(document.Roots) < 2 || !(strings.HasSuffix(document.File, ".tsx") || strings.HasSuffix(document.File, ".jsx")) ||
		!emptyJSXLayout.MatchString(template.TextFrom(document, root.Line, root.Column)) {
		return false
	}
	for _, alternate := range document.Roots {
		if alternate != root && alternate.TagName == "html" && alternate.IsIntrinsic {
			if language, ok := template.StaticAttributeText(alternate, "lang"); ok && template.WellFormedLanguageTag(language) {
				return true
			}
		}
	}
	return false
}

func emptyRedirectPage(document *template.MarkupDocument, root *template.MarkupElement) bool {
	if !emptyDocument.MatchString(document.Text) {
		return false
	}
	if len(root.Children) == 0 || root.Children[0].TagName != "head" {
		return false
	}
	redirect := false
	for _, meta := range root.Children[0].Children {
		if template.HasAttribute(meta, "charset") {
			continue
		}
		action, _ := template.StaticAttributeText(meta, "http-equiv")
		value, _ := template.StaticAttributeText(meta, "content")
		delay, destination, _ := strings.Cut(value, ";")
		key, url, _ := strings.Cut(destination, "=")
		if redirect || !strings.EqualFold(action, "refresh") || strings.TrimSpace(delay) != "0" ||
			!strings.EqualFold(strings.TrimSpace(key), "url") || strings.TrimSpace(url) == "" {
			return false
		}
		redirect = true
	}
	return redirect
}

var backgroundPath = regexp.MustCompile(`(?:^|[/\\])([\w-]+(?:Bridge|Offscreen))[/\\]index\.html$`)
var backgroundShell = regexp.MustCompile(`(?i)^\s*<!doctype\s+html>\s*<html>\s*<head>\s*<meta\s+charset=["']utf-8["']\s*/?>\s*<title>([^<>]+)</title>\s*</head>\s*<body>\s*(?:<!--[^<>]*-->\s*)?</body>\s*</html>\s*$`)

// A background page can still host UI. Require matching directory and title
// names and a shell without any mount point, script or visible body text.
func emptyBackgroundPage(document *template.MarkupDocument) bool {
	path := backgroundPath.FindStringSubmatch(document.File)
	if path == nil {
		return false
	}
	page := backgroundShell.FindStringSubmatch(document.Text)
	return page != nil && strings.HasSuffix(strings.ToLower(strings.Join(strings.Fields(page[1]), "")), strings.ToLower(path[1]))
}

var scopedPicker = regexp.MustCompile(`<style\s+lang=["'](?:less|scss)["']\s+scoped\s*>\s*\.([\w-]+)\s*\{\s*display\s*:\s*none\s*;?\s*\}`)
var pickerOverride = regexp.MustCompile(`(?i)<style|@import|\binput\b|display\s*:[^;{}]*!\s*important`)

// Nested preprocessor rules prevent proving the whole scoped cascade. A
// single direct hiding rule and an explicit trigger support a contextual note.
func triggeredScopedPicker(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !document.ComponentStyles || element.TagName != "input" || !template.IsStaticValue(element, "type", "file") ||
		template.HasAttribute(element, "style") || !strings.HasSuffix(document.File, ".vue") {
		return false
	}
	ref, _ := template.StaticAttributeText(element, "ref")
	class, _ := template.StaticAttributeText(element, "class")
	if ref == "" || class == "" || !strings.Contains(document.Text, "this.$refs."+ref+".click()") {
		return false
	}
	classCount := 0
	for _, attribute := range element.Attributes {
		if attribute.Name == "class" {
			classCount++
		}
	}
	rule := scopedPicker.FindStringSubmatch(document.Text)
	if classCount != 1 || rule == nil || rule[1] != class || strings.Count(document.Text, "<style") != 1 {
		return false
	}
	_, rest, _ := strings.Cut(document.Text, rule[0])
	return !strings.Contains(rest, "."+class) && !pickerOverride.MatchString(rest)
}

var hiddenPickerStyle = regexp.MustCompile(`(?m)^\s*(\w+)\s*:\s*\{\s*(?:visibility\s*:\s*['"]hidden['"]|display\s*:\s*['"]none['"])\s*,?\s*\}`)

// A class called "hidden" or a negative tab index alone cannot prove that
// the picker is hidden. Require a local style and an independent trigger.
func styledFilePicker(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if element.TagName != "input" || !template.IsStaticValue(element, "type", "file") ||
		template.HasAttribute(element, "style") || !template.HasAttribute(element, "tabindex") {
		return false
	}
	binding := template.AttributeNamed(element, "class")
	if binding == nil || binding.Value.Kind != dynamicValueKind {
		return false
	}
	written := func(name string) string {
		return strings.TrimSpace(template.WrittenValue(document, template.AttributeNamed(element, name)))
	}
	ref := written("ref")
	class, bound := strings.CutPrefix(written("class"), "classes.")
	if !bound || ref == "" || written("tabindex") != "-1" {
		return false
	}
	_, definition, defined := strings.Cut(document.Text, "useStyles = makeStyles(")
	styles, component, used := strings.Cut(definition, "{ classes } = useStyles()")
	before, _, clicked := strings.Cut(component, ref+".current?.click()")
	if !defined || !used || !clicked || handlerPrefix.MatchString(before) {
		return false
	}
	for _, style := range hiddenPickerStyle.FindAllStringSubmatch(styles, -1) {
		if style[1] == class {
			return strings.Count(styles, class+":") == 1
		}
	}
	return false
}

// A separate password form can share a page with an invitation form.
// Require a recipient binding and outbound action. An id or spread could
// associate an external password input with this form.
func controlledInvitation(form *template.MarkupElement) bool {
	submit := template.AttributeNamed(form, "onsubmit")
	if submit == nil || form.HasSpreadAttributes || template.HasAttribute(form, "id") {
		return false
	}
	switch strings.TrimPrefix(submit.HandlerText, "this.") {
	case "invite", "sendInvite", "sendInvitation", "inviteUser":
		for _, control := range template.WalkElements(form.Children) {
			if control.TagName != "input" {
				continue
			}
			kind, known := template.StaticAttributeText(control, "type")
			if control.HasSpreadAttributes || !known || strings.EqualFold(kind, "password") {
				return false
			}
		}
		return true
	}
	return false
}

func sendsInvitation(element *template.MarkupElement, context *RuleContext) bool {
	email := template.IsStaticValue(element, "type", "email")
	if email {
		value := template.AttributeNamed(element, "value")
		if value == nil || (value.Value.ValueField != "inviteEmail" && value.Value.ValueField != "invitationEmail") {
			return false
		}
	} else if !template.IsStaticValue(element, "type", "text") || !template.IsStaticValue(element, "name", "email") {
		return false
	}
	if template.HasAttribute(element, "form") {
		return false
	}
	for index := len(context.Ancestors) - 1; index >= 0; index-- {
		form := context.Ancestors[index]
		if form.TagName != "form" {
			continue
		}
		if email {
			return controlledInvitation(form)
		}
		// For a plain text box require the message and outbound action in the same form.
		id, _ := template.StaticAttributeText(form, "id")
		if !inviteName.Test(id) {
			return false
		}
		var message, send bool
		for _, control := range form.Children {
			if template.HasAttribute(control, "form") {
				continue
			}
			if control.TagName == "textarea" && template.IsStaticValue(control, "name", "message") {
				message = true
			}
			if control.TagName == "input" && template.IsStaticValue(control, "type", "submit") {
				label, _ := template.StaticAttributeText(control, "value")
				send = strings.HasPrefix(strings.ToLower(label), "send ") && inviteName.Test(label)
			}
		}
		return message && send && !passwordInput.Test(context.Document.Text)
	}
	return false
}

// Require a dedicated action next to the only field, rather than treating
// every address next to a button as somebody else's.
func addressAction(element *template.MarkupElement, context *RuleContext) string {
	inputType, _ := template.StaticAttributeText(element, "type")
	if !strings.EqualFold(inputType, "email") || len(context.Ancestors) == 0 {
		return ""
	}
	children := context.Ancestors[len(context.Ancestors)-1].Children
	if len(children) != 2 || children[0] != element || children[1].TagName != "button" {
		return ""
	}
	click := template.AttributeNamed(children[1], "onclick")
	if click == nil || click.Value.Kind != dynamicValueKind {
		return ""
	}
	action := strings.TrimSpace(click.HandlerText)
	switch action {
	case "addSender", "allowSender", "blockSender":
		return "This field edits a list of senders. Check whether it expects the visitor’s own address."
	}
	if strings.HasPrefix(action, "handleRelayTo") || strings.HasPrefix(action, "relayTo") {
		value := template.WrittenValue(context.Document, template.AttributeNamed(element, "value"))
		if strings.HasSuffix(strings.ToLower(value), "relayaddress") {
			return "This address appears to be a forwarding destination. Check whether it belongs to the visitor."
		}
	}
	return ""
}

var sendToList = regexp.MustCompile(`(?i)^\(\s*\)\s*=>\s*(?:recipients|emails|addresses|(?:email|address|recipient)List)\.length\s*(?:>\s*0\s*)?&&\s*send(?:e?mail|message)\s*\(`)
var handlerPrefix = regexp.MustCompile(`[\pL\pM\pN_$]$|\.\s*$`)

// Committing an address on both blur and keypress is also common in
// validation forms. Require a nearby send action gated on a recipient list.
func editsRecipientList(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if len(ancestors) < 2 || !template.IsStaticValue(element, "type", "email") || template.HasAttribute(element, "name") {
		return false
	}
	if ancestors[len(ancestors)-1].TagName == "form" || template.HasAttribute(element, "form") {
		return false
	}
	key := template.AttributeNamed(element, "onkeydown")
	blur := template.AttributeNamed(element, "onblur")
	if key == nil || blur == nil || key.HandlerText == "" {
		return false
	}
	// A longer name or a method on a different receiver isn't the key handler.
	before, _, found := strings.Cut(blur.HandlerText, key.HandlerText+"(")
	if !found || handlerPrefix.MatchString(before) {
		return false
	}
	return hasGroupedControl(ancestors[len(ancestors)-2], "button", func(button *template.MarkupElement) bool {
		click := template.AttributeNamed(button, "onclick")
		return click != nil && !template.HasAttribute(button, "form") && sendToList.MatchString(click.HandlerText)
	})
}

// Look only in adjacent control groups, without descending into other forms.
func hasGroupedControl(container *template.MarkupElement, tag string, matches func(*template.MarkupElement) bool) bool {
	for _, group := range container.Children {
		if group.TagName == "form" {
			continue
		}
		for _, child := range group.Children {
			if child.TagName == tag && matches(child) {
				return true
			}
		}
	}
	return false
}

var contactEditor = regexp.MustCompile(`(?i)^(?:edit|update)[-_]?contact(?:form|modal|dialog)?\.[jt]sx$`)
var contactRecord = regexp.MustCompile(`(?i)[,{]\s*contactId\s*:\s*(?:\w+\.)?contact\.(?:objectId|id)\b`)
var accountCreator = regexp.MustCompile(`(?i)^(?:add|create)[-_]?(?:user|member)(?:form|modal|dialog)?\.[jt]sx$`)

var mailModel = regexp.MustCompile(`(?i)^<input\b(?:[^<>"']|"[^"]*"|'[^']*')*\s\[\(ngModel\)\]\s*=\s*["']\s*(?:recipient\.email|\w+\._?(?:feedback|notification|report)?recipientEmail|(?:mail|email|smtp)?provider\.fromAddress)\s*["']`)

func angularAddressPurpose(element *template.MarkupElement, context *RuleContext) string {
	document := context.Document
	if !strings.HasSuffix(document.File, ".html") || !template.IsStaticValue(element, "type", "email") {
		return ""
	}
	if testMailRecipient(element, context.Ancestors) {
		return "This address appears to receive a test message from mail settings. Check whether it should use the visitor’s own email."
	}
	// ngModel is intentionally omitted from normalized attributes. Inspect
	// only this start tag, skipping quoted text in other attributes.
	if mailModel.MatchString(template.TextFrom(document, element.Line, element.Column)) {
		return "This field appears to configure a mail recipient or sender. Check whether it expects the visitor’s own address."
	}
	if !template.IsStaticValue(element, "formcontrolname", "email") || template.HasAttribute(element, "form") {
		return ""
	}
	for index := len(context.Ancestors) - 1; index >= 0; index-- {
		form := context.Ancestors[index]
		if form.TagName != "form" {
			continue
		}
		switch template.WrittenValue(document, template.AttributeNamed(form, "onngsubmit")) {
		case "createEmailRecipient()", "addRecipient()", "createRecipient()":
			return "This form adds a recipient. Check whether the address belongs to the visitor."
		case "createUser()", "addUser()", "createMember()":
			for _, control := range template.WalkElements(form.Children) {
				name, _ := template.StaticAttributeText(control, "formcontrolname")
				if name == "permissionAdmin" || name == "isAdmin" {
					return "This form appears to provision an account with assigned privileges. Check whose email it expects."
				}
			}
		}
		break
	}
	return ""
}

var mockProfile = regexp.MustCompile(`\bconst\s+\[(\w+),\s*\w+\]\s*=\s*(?:React\.)?useState(?:<\w+>)?\(\s*(?:\w*Mock|mock\w*)(?:\(\))?\s*\)`)

func inTestbed(file string) bool {
	return strings.Contains("/"+strings.ReplaceAll(file, `\`, "/"), "/testbed/")
}

func editsMockProfile(element *template.MarkupElement, document *template.MarkupDocument) bool {
	// In a workspace the file is named from its own package, so only the source path shows that the package is a testbed.
	if !inTestbed(document.File) && !inTestbed(document.SourcePath) {
		return false
	}
	value := template.WrittenValue(document, template.AttributeNamed(element, "value"))
	model, field, _ := strings.Cut(value, ".")
	switch field {
	case "firstName", "lastName", "email":
		match := mockProfile.FindStringSubmatch(document.Text)
		return match != nil && match[1] == model
	}
	return false
}

var newMemberAddress = regexp.MustCompile(`(?i)^new[-_]?member[-_]?e?mail$`)
var addMemberAction = regexp.MustCompile(`(?i)^add[-_]?(?:new[-_]?)?member$`)
var createUserAction = regexp.MustCompile(`(?i)^(?:js[-_])?(?:add|create)[-_]?(?:user|member)$`)
var adminPermission = regexp.MustCompile(`(?i)^(?:is|permission)[-_]?admin$`)

// Adding a member is distinct from joining a team. Require a dedicated
// address and adjacent action, or an account form that assigns privileges.
func managesMemberAddress(element *template.MarkupElement, ancestors []*template.MarkupElement) bool {
	if template.HasAttribute(element, "form") || !template.IsStaticValue(element, "type", "email") {
		return false
	}
	provisioning := false
	for _, container := range ancestors {
		if id, ok := template.StaticAttributeText(container, "id"); ok {
			provisioning = createUserAction.MatchString(id)
		}
		if container.TagName == "form" {
			return provisioning && template.IsStaticValue(element, "name", "email") && provisionsAccount(element, container)
		}
	}
	id, _ := template.StaticAttributeText(element, "id")
	if len(ancestors) < 2 || !newMemberAddress.MatchString(id) {
		return false
	}
	group := ancestors[len(ancestors)-1]
	children := ancestors[len(ancestors)-2].Children
	if len(children) != 2 || children[0] != group || children[1].TagName != "button" {
		return false
	}
	for _, child := range group.Children {
		if child != element && child.TagName != "label" {
			return false
		}
	}
	button := children[1]
	action, _ := template.StaticAttributeText(button, "id")
	return template.IsStaticValue(button, "type", "button") && !template.HasAttribute(button, "form") && addMemberAction.MatchString(action)
}

func provisionsAccount(element, form *template.MarkupElement) bool {
	var permission, create bool
	for _, control := range template.WalkElements(form.Children) {
		if control.TagName == "form" {
			return false
		}
		if control == element || template.HasAttribute(control, "form") {
			continue
		}
		id, _ := template.StaticAttributeText(control, "id")
		switch control.TagName {
		case "input":
			if template.IsStaticValue(control, "type", "email") || template.IsStaticValue(control, "type", "password") {
				return false
			}
			if template.IsStaticValue(control, "type", "checkbox") && adminPermission.MatchString(id) {
				permission = true
			}
		case "button":
			if template.IsStaticValue(control, "type", "button") && createUserAction.MatchString(id) {
				create = true
			}
		}
	}
	return permission && create
}

// A contact editor or an account provisioning page can edit somebody else's
// details. A file name alone does not establish whose details are requested.
func editsOtherContact(element *template.MarkupElement, context *RuleContext) bool {
	if strings.HasSuffix(context.Document.File, ".html") {
		return managesMemberAddress(element, context.Ancestors)
	}
	name, _ := template.StaticAttributeText(element, "name")
	value := template.AttributeNamed(element, "value")
	if value == nil || !strings.EqualFold(name, value.Value.ValueField) ||
		(!strings.EqualFold(name, "phone") && !strings.EqualFold(name, "email")) {
		return false
	}
	document := context.Document
	file := document.File[strings.LastIndexAny(document.File, `/\`)+1:]
	editing := contactEditor.MatchString(file)
	if (!editing && !accountCreator.MatchString(file)) || passwordInput.Test(document.Text) {
		return false
	}
	model, field, _ := strings.Cut(template.WrittenValue(document, value), ".")
	if model == "" || !strings.EqualFold(name, field) {
		return false
	}
	for index := len(context.Ancestors) - 1; index >= 0; index-- {
		form := context.Ancestors[index]
		if form.TagName != "form" {
			continue
		}
		if !template.HasAttribute(form, "onsubmit") || template.HasAttribute(element, "form") {
			return false
		}
		if editing {
			// A file-level contact ID cannot identify which of several forms edits that contact.
			return strings.Count(document.Text, "<form") == 1 && contactRecord.MatchString(document.Text)
		}
		return hasGroupedControl(form, "select", func(control *template.MarkupElement) bool {
			return template.IsStaticValue(control, "name", "role") &&
				template.WrittenValue(document, template.AttributeNamed(control, "value")) == model+".role"
		})
	}
	return false
}

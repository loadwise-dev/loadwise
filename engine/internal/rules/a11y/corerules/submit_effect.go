package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Directives whose host element gets type="button" from the library itself.
var typeSettingDirectives = []string{"mat-dialog-close", "matdialogclose", "matstepperprevious", "cdkstepperprevious"}

func setsOwnType(button *template.MarkupElement) bool {
	return slices.ContainsFunc(typeSettingDirectives, func(name string) bool { return template.HasAttribute(button, name) })
}

// typeReadAsSubmit reports a button that the browser treats as a submit button although it does not say so: one without
// a type, or one with a written type that names no button type, which is returned as it stands in the markup.
func typeReadAsSubmit(button *template.MarkupElement) (wrongType string, submits bool) {
	kind := template.AttributeNamed(button, "type")
	if kind == nil {
		return "", true
	}
	if kind.Value.Kind != template.MarkupValueStatic || strings.ContainsAny(kind.Value.Text, "&{}<>$`\"\n") {
		return "", false
	}
	switch strings.ToLower(kind.Value.Text) {
	case "submit", "button", "reset":
		return "", false
	}
	return `type="` + kind.Value.Text + `"`, true
}

// ReadAsSubmit is what the message says about a written type that names no button type.
const ReadAsSubmit = "which the browser treats as submit"

// wrongTypeMessage is a message about a button without a type, for one whose written type means nothing.
func wrongTypeMessage(message, wrongType string) string {
	message = strings.Replace(message, "no type,", wrongType+", "+ReadAsSubmit+",", 1)
	return strings.Replace(message, "Add type=", "Use type=", 1)
}

const noSubmitEffectReason = "Submitting this form runs nothing the file shows, so the missing type has no visible effect. Check whether a handler is attached elsewhere."

// submitEffectReason says why a click on the typeless button does nothing beyond its own handler, or "". The missing
// type only matters when submitting the form visibly does something else.
func submitEffectReason(element, form *template.MarkupElement, click *template.MarkupAttribute, context *RuleContext, defaultClick bool) string {
	document := context.Document
	if setsOwnType(element) {
		return "The directive on this button sets type=\"button\" itself."
	}
	if form == nil || template.HasAttribute(element, "formaction") || form.HasSpreadAttributes {
		return ""
	}
	submit := submitHandler(form)
	if setsSubmitType(element) && submitsNothingElse(form, submit, click, document) {
		return "The stepper directive on this button sets type=\"submit\" itself."
	}
	if submit != nil && !hasTwoSubmitHandlers(form) && classMethodOnlyCancels(submit, context) {
		return noSubmitEffectReason
	}
	if submit == nil {
		if defaultClick && isMainAction(element, click, document) {
			return "This looks like the form's first submit button and its main action, which the default submit type fits. Check that Angular handles this form, so the page does not reload, and that Enter should run the action."
		}
		if isOnlySubmitOfItsForm(element, form, document) {
			return "This is the form's only submit button and it is disabled while the form is invalid, so it is the form's submit action and the default type fits it."
		}
		if swallowsSubmit(element, form, click, context) {
			return swallowedSubmitReason
		}
		return ""
	}
	if onlyCancels(submit, document) {
		return noSubmitEffectReason
	}
	if runsTwice(form, click, document) && mayCancelBoth(submit, click, document) {
		return "The click and the form's submit handler use the same function, which this file does not show. A submit handler normally cancels the event it receives, and then the click does not submit the form. Check that it calls preventDefault."
	}
	return ""
}

// submitsNothingElse: submitting neither runs a handler of the form nor loads a new page.
func submitsNothingElse(form *template.MarkupElement, submit, click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	if submit != nil {
		return onlyCancels(submit, document)
	}
	return angularCancelsSubmit(form, click, document) && !template.HasAttribute(form, "action")
}

const runsTwiceMessage = "This <button> has no type, so a click also submits its form, and the click handler and the form's submit handler run the same function: one click can run it twice. Remove the click handler and let the form's submit handler do the work."

// runsTwice: the click runs a function, and the submit it causes runs the same one with the same arguments.
func runsTwice(form *template.MarkupElement, click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	submit := submitHandler(form)
	if submit == nil || form.HasSpreadAttributes {
		return false
	}
	call := onlyCall(handlerText(document, submit))
	return call != "" && call == onlyCall(handlerText(document, click))
}

func submitHandler(form *template.MarkupElement) *template.MarkupAttribute {
	for _, name := range []string{"onngsubmit", "onsubmit"} {
		if submit := template.AttributeNamed(form, name); submit != nil {
			return submit
		}
	}
	return nil
}

// hasTwoSubmitHandlers: `(submit)` and `(ngSubmit)` can stand on one form, and both run.
func hasTwoSubmitHandlers(form *template.MarkupElement) bool {
	return template.HasAttribute(form, "onngsubmit") && template.HasAttribute(form, "onsubmit")
}

func handlerText(document *template.MarkupDocument, handler *template.MarkupAttribute) string {
	if handler.HandlerText != "" {
		return strings.TrimSpace(handler.HandlerText)
	}
	return strings.TrimSpace(template.WrittenValue(document, handler))
}

const enterRunsClickMessage = "This <button> has a click handler but no type, so it can become the form's default button, and pressing Enter in a field of this form can activate it. Add type=\"button\" when the handler is all it should do, or type=\"submit\" when it is the form's main action."

// mayCancelBoth: a function from elsewhere that receives both events has to cancel the submit, or the browser would load
// a new page, and so it cancels the click as well. A form that cancels the submit itself proves nothing about it.
func mayCancelBoth(submit, click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	if submit.PreventsDefault || !receivesEvent(submit, document) || !receivesEvent(click, document) {
		return false
	}
	name := functionReference.FindStringSubmatch(handlerText(document, click))
	return name == nil || !declaresFunction(name[1], document.Text)
}

// receivesEvent is true for a handler given by name, and for one that another function makes, as in
// `onClick={handleSubmit(save)}`.
func receivesEvent(handler *template.MarkupAttribute, document *template.MarkupDocument) bool {
	written := handlerText(document, handler)
	return handlerName.MatchString(written) || handler.HandlerText != "" && !strings.Contains(written, "=>")
}

func declaresFunction(name, source string) bool {
	quoted := regexp.QuoteMeta(name)
	const parameters = `\s*(?:async\s*)?(?:function\b|\(|[\w$]+\s*=>)`
	return regexp.MustCompile(`(?m)\bfunction\s+` + quoted + `\s*[(<]` +
		`|\b(?:const|let|var)\s+` + quoted + `\s*=\s*(?:(?:React\.)?useCallback\()?` + parameters +
		`|^[ \t]*(?:(?:public|private|protected|readonly|async)\s+)*` + quoted + `\s*(?:=` + parameters + `|\([^()]*\)\s*\{)`).MatchString(source)
}

// enterRunsClick: Angular keeps the page from being posted, but Enter still clicks the form's first submit button.
func enterRunsClick(form *template.MarkupElement, click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	return !form.HasSpreadAttributes && submitHandler(form) == nil && angularCancelsSubmit(form, click, document) && isDefaultButton(form, click)
}

// isDefaultButton is true when the click handler sits on the form's first submit button, the one Enter activates.
func isDefaultButton(form *template.MarkupElement, click *template.MarkupAttribute) bool {
	for _, control := range template.WalkElements(form.Children) {
		if maySubmit(control) {
			return slices.Contains(control.Attributes, click)
		}
	}
	return false
}

// maySubmit counts a computed type as a submit button, because its value is unknown.
func maySubmit(control *template.MarkupElement) bool {
	kind := template.AttributeNamed(control, "type")
	switch control.TagName {
	case "input":
		return template.IsStaticValue(control, "type", "submit") || template.IsStaticValue(control, "type", "image")
	case "button":
		return kind == nil && !setsOwnType(control) || kind != nil && !template.IsStaticValue(control, "type", "button") && !template.IsStaticValue(control, "type", "reset")
	}
	return false
}

var calledName = regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*\(`)
var eventPrefix = regexp.MustCompile(`^(?:on|handle)([A-Z])`)

// Words that end a form, at the start of a function name or a label.
const mainVerbs = `submit|save|log[ _-]?in|sign[ _-]?(?:in|up)|register|create|import|rename|send|search|apply|confirm|transform|update|ok|okay|finish`

var mainFunction = regexp.MustCompile(`^(?:(?i:` + mainVerbs + `))(?:[A-Z_$\d]|$)`)
var mainLabel = regexp.MustCompile(`^(?i:` + mainVerbs + `)(?:[^A-Za-z]|$)`)

// Functions that do something beside the form's purpose, whatever the button says: "Import" may only open a dialog.
var sideFunction = regexp.MustCompile(`^(?i:cancel|close|dismiss|discard|reset|clear|edit|toggle|open|show|hide|prev|next|back|go|to[A-Z]|return|export|download|add|remove|delete|refresh|reload|change|select|visit)`)

// isMainAction decides from the first function the click calls, then from the label, whether Enter should run it.
func isMainAction(button *template.MarkupElement, click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	called := calledName.FindStringSubmatch(handlerText(document, click))
	if called == nil {
		return false
	}
	name := eventPrefix.ReplaceAllString(called[1], "$1")
	if mainFunction.MatchString(name) {
		return true
	}
	return !sideFunction.MatchString(name) && mainLabel.MatchString(buttonLabel(button, document))
}

var writtenTag = regexp.MustCompile(`<(?:[^<>"']|"[^"]*"|'[^']*')*>`)
var translationKey = regexp.MustCompile(`['"]([\w-]+(?:\.[\w-]+)*)['"]\s*\|`)

// buttonLabel is the text in the button, or the last part of the translation key that stands for it.
func buttonLabel(button *template.MarkupElement, document *template.MarkupDocument) string {
	written, _, closed := strings.Cut(template.TextFrom(document, button.Line, button.Column), "</button")
	if !closed {
		return ""
	}
	label := strings.TrimSpace(writtenTag.ReplaceAllString(written, " "))
	if key := translationKey.FindStringSubmatch(label); key != nil {
		return key[1][strings.LastIndexByte(key[1], '.')+1:]
	}
	return label
}

// angularCancelsSubmit: NgForm and FormGroupDirective sit on every form of a module that imports Angular's forms and
// return false from the submit event. A form opts out with ngNoForm.
func angularCancelsSubmit(form *template.MarkupElement, click *template.MarkupAttribute, document *template.MarkupDocument) bool {
	written := template.TextFrom(document, click.Line, click.Column)
	angular := strings.HasPrefix(written, "(click)") || strings.HasPrefix(written, "on-click")
	return angular && !template.HasAttribute(form, "ngnoform")
}

var idleStatement = regexp.MustCompile(`^(?:[\w$]+\??\.(?:preventDefault|stopPropagation)\(\)|return(?:\s+false)?|undefined|null)?$`)
var cancelCall = regexp.MustCompile(`\.preventDefault\(\)$`)
var returnFalse = regexp.MustCompile(`^return\s+false$`)
var emptyingArrow = regexp.MustCompile(`^(?:async\s+)?(?:\([^()]*\)|[\w$]+)\s*=>\s*`)

var eventCall = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\(\s*\$event\s*\)$`)

// classMethodOnlyCancels: an Angular submit handler such as `stay($event)`, whose method in the component class calls
// preventDefault and nothing else.
func classMethodOnlyCancels(submit *template.MarkupAttribute, context *RuleContext) bool {
	call := eventCall.FindStringSubmatch(handlerText(context.Document, submit))
	if call == nil {
		return false
	}
	source := componentClass(context)
	quoted := regexp.QuoteMeta(call[1])
	method := regexp.MustCompile(`(?m)^[ \t]*(?:(?:public|private|protected)\s+)?` + quoted +
		`\s*\(\s*([\w$]+)(?:\s*:\s*[\w.]+)?\s*\)\s*(?::\s*void\s*)?\{([^{}]*)\}`)
	found := method.FindStringSubmatch(source)
	if found == nil || countDeclarations(quoted, source) > 1 {
		return false
	}
	cancels := false
	for _, statement := range strings.FieldsFunc(found[2], func(character rune) bool { return character == ';' || character == '\n' }) {
		statement = strings.TrimSpace(statement)
		if !idleStatement.MatchString(statement) {
			return false
		}
		cancels = cancels || statement == found[1]+".preventDefault()"
	}
	return cancels
}

// onlyCancels accepts a submit handler that keeps the browser from posting and does nothing else: a bare Vue
// `@submit.prevent`, `(e) => e.preventDefault()`, or a function of the file with only that in its body. An empty
// handler does not cancel, so the browser still posts the form.
func onlyCancels(submit *template.MarkupAttribute, document *template.MarkupDocument) bool {
	action := handlerText(document, submit)
	// The value of a plain HTML attribute is itself the code that runs, and only there does `return false` cancel.
	inline := submit.Value.Kind == staticValueKind
	if body := localFunctionBody(action, document); body != "" && !inline {
		action = body
	}
	action = emptyingArrow.ReplaceAllString(action, "")
	action = strings.Trim(strings.TrimSpace(action), "{} \t\r\n")
	// Angular's ngSubmit always cancels the browser's own submit.
	cancels := submit.PreventsDefault || submit.Name == "onngsubmit"
	for _, statement := range strings.FieldsFunc(action, func(character rune) bool { return character == ';' || character == '\n' }) {
		statement = strings.TrimSpace(statement)
		if !idleStatement.MatchString(statement) {
			return false
		}
		cancels = cancels || cancelCall.MatchString(statement) || inline && returnFalse.MatchString(statement)
	}
	return cancels
}

// localFunctionBody is the body of the one-level function the name refers to, or "" for any other handler and for a
// name the file declares more than once, because the text does not show which one the form uses.
func localFunctionBody(action string, document *template.MarkupDocument) string {
	name := functionReference.FindStringSubmatch(action)
	if name == nil {
		return ""
	}
	quoted := regexp.QuoteMeta(name[1])
	declared := regexp.MustCompile(`\b(?:function\s+` + quoted + `\s*\([^()]*\)|(?:const|let)\s+` + quoted +
		`\s*=\s*(?:\([^()]*\)|[\w$]+)\s*=>)[^{};]*(\{[^{}]*\})`)
	found := declared.FindStringSubmatch(document.Text)
	if found == nil || countDeclarations(quoted, document.Text) > 1 {
		return ""
	}
	return found[1]
}

// countDeclarations counts functions, variables, class members and destructured properties of the name, but not the
// use in `onSubmit={name}`.
func countDeclarations(quotedName, source string) int {
	declaration := regexp.MustCompile(`(?m)\b(?:function|const|let|var)\s+` + quotedName + `(?:[^\w$]|$)` +
		`|^[ \t]*(?:(?:public|private|protected|readonly|static|async)\s+)*` + quotedName + `\s*(?:=[^=]|\([^()]*\)\s*\{)` +
		`|[^=\s]\s*[{,]\s*` + quotedName + `\s*(?:=[^=>][^,{}]*)?[,}]`)
	return len(declaration.FindAllStringIndex(source, -1))
}

var handlerName = regexp.MustCompile(`^[\w$]+(?:\??\.[\w$]+)*$`)
var singleCall = regexp.MustCompile(`^(?:(?:async\s+)?(?:\([^()]*\)|[\w$]+)\s*=>\s*)?\{?\s*(?:(?:[\w$]+\.preventDefault\(\)|return|void|await)\s*;?\s*)*([\w$]+(?:\??\.[\w$]+)*)\s*\(([^;]*)\)\s*;?\s*\}?$`)

// onlyCall is the one call a handler makes, arguments included, or "". A handler given by name is a call without any.
func onlyCall(action string) string {
	if handlerName.MatchString(action) {
		return action + "()"
	}
	call := singleCall.FindStringSubmatch(action)
	if call == nil {
		return ""
	}
	return call[1] + "(" + strings.TrimSpace(call[2]) + ")"
}

package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A card around a radio button often selects its option on any click, to give the mouse a larger target. Choosing the
// radio from the keyboard already selects that option, so the card adds nothing a keyboard user misses.

var radioItemName = regexp.MustCompile(`^(?:[A-Z]\w*)?RadioGroup(?:Primitive)?\.?(?:Item|Button)$|^(?:el-radio|ElRadio|a-radio|ARadio|v-radio|VRadio)$`)
var radioGroupName = regexp.MustCompile(`^(?:[A-Z]\w*)?RadioGroup(?:Primitive)?(?:\.Root)?$|^(?:el|a|v)-radio-group$`)

var leadingReturnGuard = regexp.MustCompile(`^if\s*\([^{}]*\)\s*(?:return;?|\{\s*return;?\s*\})$`)
var stateChoice = regexp.MustCompile(`^(?:this\.)?([\w$]+)(?:\.value)?\s*=\s*('[^'\\]*'|"[^"\\]*"|[\w$]+(?:\.[\w$]+)*)$`)
var callChoice = regexp.MustCompile(`^(?:\(\s*\)\s*=>\s*)?(?:\{\s*)?([\w$]+)\(\s*('[^'\\]*'|"[^"\\]*"|[\w$]+(?:\.[\w$]+)*)\s*\)\s*;?\s*\}?$`)
var writtenRadioValue = regexp.MustCompile(`\s(:|v-bind:)?value\s*=\s*(?:"([^"]*)"|\{([^{}]*)\})`)
var writtenModel = regexp.MustCompile(`\sv-model(?:\.\w+)*\s*=\s*"\s*([\w$]+)\s*"`)

// optionChoice is what a click selects: a value written to a state, or passed to a function.
type optionChoice struct{ state, function, value string }

func repeatsRadioChoice(element *template.MarkupElement, handler string, context *RuleContext) bool {
	choices := chosenOptions(handler, context)
	if len(choices) == 0 {
		return false
	}
	guards := guardingConditions(handler, context)
	return rendersInside(element, context.Ancestors, context.Document, func(radio *template.MarkupElement, path []*template.MarkupElement) bool {
		return isUsableRadio(radio, path, context.Document) && !disabledWhileClickable(nearestRadioGroup(path), guards, context.Document) && slices.ContainsFunc(choices, func(choice optionChoice) bool {
			return radioMakesChoice(radio, path, choice, context.Document)
		})
	})
}

// chosenOptions reads a handler that does nothing but choose one option, apart from guards that leave early.
func chosenOptions(handler string, context *RuleContext) []optionChoice {
	var choices []optionChoice
	if call := callChoice.FindStringSubmatch(strings.TrimSpace(handler)); call != nil {
		choices = append(choices, optionChoice{function: call[1], value: call[2]})
	}
	statements := slices.DeleteFunc(ownStatements(handler, context), leadingReturnGuard.MatchString)
	if len(statements) == 1 {
		if set := stateChoice.FindStringSubmatch(statements[0]); set != nil {
			choices = append(choices, optionChoice{state: set[1], value: set[2]})
		}
	}
	return choices
}

func isUsableRadio(radio *template.MarkupElement, path []*template.MarkupElement, document *template.MarkupDocument) bool {
	kind, _ := template.StaticAttributeText(radio, "type")
	isRadio := radio.TagName == "input" && kind == "radio" || !radio.IsIntrinsic && radioItemName.MatchString(radio.TagName)
	return isRadio && !radio.HasSpreadAttributes && !outOfKeyboardReach(radio, document) && canDelegateActivation(radio, path)
}

func radioMakesChoice(radio *template.MarkupElement, path []*template.MarkupElement, choice optionChoice, document *template.MarkupDocument) bool {
	tag := ownTag(radio, document)
	if !writesValue(tag, choice.value) {
		return false
	}
	if choice.state != "" && radio.TagName == "input" && bindsModel(tag, choice.state) {
		return true
	}
	group := nearestRadioGroup(path)
	if group == nil {
		return false
	}
	if choice.state != "" {
		return bindsModel(ownTag(group, document), choice.state)
	}
	return passesValueTo(group, choice.function, document)
}

var boundDisabled = regexp.MustCompile(`\s(?:(?::|v-bind:)disabled\s*=\s*"\s*([\w$]+)\s*"|disabled=\{\s*([\w$]+)\s*\})`)

// guardingConditions is the text of the click and of the function it calls, where an early return would be written.
func guardingConditions(handler string, context *RuleContext) string {
	if call := callChoice.FindStringSubmatch(strings.TrimSpace(handler)); call != nil {
		return handler + "\n" + onlyBody(context, call[1])
	}
	return handler
}

// disabledWhileClickable: a disabled group takes the keyboard's choice away, so the click repeats it only when it
// leaves early on the same condition.
func disabledWhileClickable(group *template.MarkupElement, guards string, document *template.MarkupDocument) bool {
	if group == nil || !template.HasAttribute(group, "disabled") {
		return false
	}
	bound := boundDisabled.FindStringSubmatch(ownTag(group, document))
	if bound == nil {
		return true
	}
	leaves := regexp.MustCompile(`\bif\s*\(\s*` + regexp.QuoteMeta(bound[1]+bound[2]) + `(?:\.value)?\s*(?:\|\|[^{}]*)?\)\s*\{?\s*return\b`)
	return !leaves.MatchString(guards)
}

// nearestRadioGroup is the group whose value the radio sets.
func nearestRadioGroup(path []*template.MarkupElement) *template.MarkupElement {
	for _, step := range slices.Backward(path) {
		if !step.IsIntrinsic && radioGroupName.MatchString(step.TagName) {
			return step
		}
	}
	return nil
}

// writesValue compares the radio's value with the chosen one: a bound value by its expression, a plain one as a string.
func writesValue(tag, chosen string) bool {
	written := writtenRadioValue.FindStringSubmatch(tag)
	if written == nil {
		return false
	}
	bound := written[1] != "" || written[3] != ""
	if bound {
		return strings.TrimSpace(written[2]+written[3]) == chosen
	}
	return chosen == "'"+written[2]+"'" || chosen == `"`+written[2]+`"`
}

func bindsModel(tag, state string) bool {
	model := writtenModel.FindStringSubmatch(tag)
	return model != nil && model[1] == state
}

// passesValueTo accepts a group whose change handler is the function itself or only calls it with the new value.
func passesValueTo(group *template.MarkupElement, function string, document *template.MarkupDocument) bool {
	forwarding := regexp.MustCompile(`^(?:` + regexp.QuoteMeta(function) + `|\(?\s*([\w$]+)[^()=]*\)?\s*=>\s*(?:void\s+)?` +
		regexp.QuoteMeta(function) + `\(\s*([\w$]+)(?:\s+as\s+[\w$.]+)?\s*\))$`)
	return slices.ContainsFunc(group.Attributes, func(attribute *template.MarkupAttribute) bool {
		if attribute.Name != "onvaluechange" && attribute.Name != "onupdate:model-value" && attribute.Name != "onupdate:modelvalue" {
			return false
		}
		match := forwarding.FindStringSubmatch(strings.TrimSpace(handlerSource(document, attribute)))
		return match != nil && match[1] == match[2]
	})
}

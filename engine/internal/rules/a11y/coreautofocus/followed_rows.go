package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Clicks whose keyboard way shows in what the element's content or owner does.

var focusRunner = regexp.MustCompile(`^(?:this\.)?([A-Za-z_$][\w$]*)$`)

// repeatsFocusHandler accepts `<div onClick={activate}>` around a field with `onFocus={activate}`: Tab reaches the
// field and runs the same function.
func repeatsFocusHandler(element *template.MarkupElement, handler string, context *RuleContext) bool {
	name := focusRunner.FindStringSubmatch(handler)
	if name == nil {
		return false
	}
	document := context.Document
	fields := focusableFields(element.Children, false, func(field *template.MarkupElement) bool {
		focus := template.AttributeNamed(field, "onfocus")
		return focus != nil && runsUnasked(strings.TrimSpace(handlerSource(document, focus)), name[1]) &&
			takesFocus(field) && !outOfKeyboardReach(field, document) && !disabledAsWritten(field)
	})
	return slices.ContainsFunc(fields, func(field offeredLink) bool {
		return !field.guarded || slices.ContainsFunc(fields, func(other offeredLink) bool {
			return other != field && other.guarded && standInBranches(field.MarkupElement, other.MarkupElement, document)
		})
	})
}

// focusableFields are the matching elements that nothing around them hides, and whether a condition can leave them out.
func focusableFields(elements []*template.MarkupElement, guarded bool, matches func(*template.MarkupElement) bool) []offeredLink {
	var fields []offeredLink
	for _, element := range elements {
		if template.IsPossiblyHidden(element) || template.HasAttribute(element, "inert") || hiddenByStyle(element) || hiddenAtEveryWidth(element) {
			continue
		}
		inBranch := guarded || element.IsConditional
		if matches(element) {
			fields = append(fields, offeredLink{element, inBranch})
		}
		fields = append(fields, focusableFields(element.Children, inBranch, matches)...)
	}
	return fields
}

var focusableTag = regexp.MustCompile(`^(?:input|textarea|select|button)$`)

// takesFocus: Tab stops at form controls, links and elements with a tabindex. A component is trusted to hand its
// `onFocus` to one of those.
func takesFocus(field *template.MarkupElement) bool {
	return !field.IsIntrinsic || focusableTag.MatchString(field.TagName) && !template.IsStaticValue(field, "type", "hidden") ||
		field.TagName == "a" && template.HasAttribute(field, "href") || template.HasAttribute(field, "tabindex")
}

var passedOn = regexp.MustCompile(`^(?:\(?\s*(?:\.\.\.)?([\w$]*)[^()=]*\)?\s*=>\s*)?\{?\s*(?:this\.)?([A-Za-z_$][\w$]*)(?:\?\.)?\(\s*(?:\.\.\.)?([\w$]*)\s*\)\s*;?\s*\}?$`)

// runsUnasked accepts the function itself and a call of it that has no condition and passes on nothing but the event.
func runsUnasked(focusHandler, name string) bool {
	if named := focusRunner.FindStringSubmatch(focusHandler); named != nil {
		return named[1] == name
	}
	call := passedOn.FindStringSubmatch(focusHandler)
	return call != nil && call[2] == name && (call[3] == "" || call[3] == call[1] || call[3] == "$event")
}

// disabledAsWritten leaves a computed `disabled`, which may be false, to the running page.
func disabledAsWritten(field *template.MarkupElement) bool {
	_, written := template.StaticAttributeText(field, "disabled")
	return written
}

// A list of suggestions or mentions can also be a page of its own, so those words need one that says it pops up.
var suggestionList = regexp.MustCompile(`(?i)auto-?complet|type-?ahead|combo-?box|(?:suggest|mention|command|slash)\w*-?(?:pop|drop-?down|menu|palette)`)
var currentFlag = regexp.MustCompile(`\bis(?:Selected|Active|Highlighted|Focused)\b`)
var rowCallback = regexp.MustCompile(`^(?:\(\s*\)\s*=>\s*)?(?:props\.)?([A-Za-z_$][\w$]*)(?:\([^()]*\))?;?$`)

// followsOwnersHighlight accepts a suggestion row that is told when it is the current one, scrolls into view then, and
// hands its click back to its owner. A highlight only the pointer moved would already be in view.
func followsOwnersHighlight(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	called := rowCallback.FindStringSubmatch(handler)
	// The row itself is what scrolls into view, not a button in it.
	if called == nil || !template.HasAttribute(element, "ref") || !isScriptFile(document.File) || !suggestionList.MatchString(tspath.GetBaseFileName(tspath.NormalizeSlashes(document.File))) ||
		!isParameterProp(called[1], document.Text) {
		return false
	}
	return slices.ContainsFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		flag := currentFlag.FindString(template.WrittenValue(document, attribute))
		return flag != "" && isParameterProp(flag, document.Text) && scrollsWhenCurrent(document.Text, flag)
	})
}

func scrollsWhenCurrent(source, flag string) bool {
	return template.DynamicPattern(`\b\w*[Ss]croll\w*\(\s*` + flag + `\b|\bref=\{\s*` + flag + `\s*\?\s*\w*[Rr]ef\b|` +
		`\bif\s*\(\s*` + flag + `\b[^;]*scrollIntoView`).MatchString(source)
}

var directProp = regexp.MustCompile(`(?:^|[^\w$])props\.([A-Za-z_$][\w$]*)`)
var destructuredProps = regexp.MustCompile(`\(\s*\{([^{}]*)\}\s*[:)]|\{([^{}]*)\}\s*=\s*(?:this\.)?props(?:$|[^\w$])`)

// isParameterProp: the name is one the component takes out of its props, in the parameter or in the body.
func isParameterProp(name, source string) bool {
	for _, prop := range directProp.FindAllStringSubmatch(source, -1) {
		if prop[1] == name {
			return true
		}
	}
	for _, props := range destructuredProps.FindAllStringSubmatch(source, -1) {
		if mentionsName(props[1]+props[2], name) {
			return true
		}
	}
	return false
}

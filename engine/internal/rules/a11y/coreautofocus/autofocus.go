// Port of lib/accessibility/autofocus.ts.
package coreautofocus

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

var focusControls = map[string]bool{"button": true, "input": true, "select": true, "textarea": true}
var unavailableContainers = map[string]bool{
	"audio":    true,
	"datalist": true,
	"iframe":   true,
	"math":     true,
	"noscript": true,
	"object":   true,
	"svg":      true,
	"template": true,
	"video":    true,
}
var visibilityAttributes = map[string]bool{"hidden": true, "inert": true, "popover": true, "style": true}
var stylesheetToken = jsre.MustCompile(`(?:^|[\t\n\f\r ])stylesheet(?=$|[\t\n\f\r ])`, "i")
var autofocusWord = jsre.MustCompile(`\bautofocus\b`, "i")

type autofocusScope struct {
	first    *template.MarkupElement
	reported bool
}

func hasManagedVisibilityOrFocus(root *template.MarkupElement) bool {
	for _, element := range template.WalkElements([]*template.MarkupElement{root}) {
		if element.TagName == "script" || element.TagName == "style" {
			return true
		}
		for _, attribute := range element.Attributes {
			if len(attribute.Name) >= 2 && attribute.Name[:2] == "on" {
				return true
			}
		}
		if element.TagName != "link" {
			continue
		}
		relation, found := template.StaticAttributeText(element, "rel")
		// Attribute values retain character references, which can encode a stylesheet token.
		if found && relation != "" && (jskit.IndexOf(relation, "&") >= 0 || stylesheetToken.Test(relation)) {
			return true
		}
	}
	return false
}

func isUnavailable(element *template.MarkupElement) bool {
	tagName := element.TagName
	ariaHidden := template.AttributeNamed(element, "aria-hidden")
	if !element.IsIntrinsic || element.IsConditional || element.HasSpreadAttributes || unavailableContainers[tagName] {
		return true
	}
	for _, attribute := range element.Attributes {
		if visibilityAttributes[attribute.Name] {
			return true
		}
	}
	if ariaHidden != nil && (ariaHidden.Value.Kind == template.MarkupValueDynamic ||
		jskit.ToLowerCase(jskit.Trim(ariaHidden.Value.Text)) == "true") {
		return true
	}
	if tagName == "dialog" {
		_, open := template.StaticAttributeText(element, "open")
		return !open
	}
	return false
}

func isAutofocusControl(element *template.MarkupElement) bool {
	if !focusControls[element.TagName] {
		return false
	}
	if _, found := template.StaticAttributeText(element, "autofocus"); !found {
		return false
	}
	if template.AttributeNamed(element, "disabled") != nil {
		return false
	}
	if element.TagName != "input" {
		return true
	}
	typeAttribute := template.AttributeNamed(element, "type")
	if typeAttribute == nil {
		return true
	}
	// A character reference preserved by the tokenizer can change the browser's input type.
	typeValue := typeAttribute.Value
	if typeValue.Kind != template.MarkupValueStatic || jskit.IndexOf(typeValue.Text, "&") >= 0 {
		return false
	}
	normalized := jskit.ToLowerCase(jskit.Trim(typeValue.Text))
	return normalized != "hidden" && normalized != "radio"
}

func CompetingAutofocusFindings(document *template.MarkupDocument) []*rule.Finding {
	if !document.StandaloneHtml || !autofocusWord.Test(document.Text) || template.ServerTemplateMarker.Test(document.Text) {
		return []*rule.Finding{}
	}
	if len(document.Roots) != 1 {
		return []*rule.Finding{}
	}
	root := document.Roots[0]
	if root.TagName != "html" || isUnavailable(root) {
		return []*rule.Finding{}
	}
	var body *template.MarkupElement
	for _, child := range root.Children {
		if child.TagName == "body" {
			body = child
			break
		}
	}
	if body == nil || hasManagedVisibilityOrFocus(root) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}

	var visit func(element *template.MarkupElement, inheritedScope *autofocusScope)
	visit = func(element *template.MarkupElement, inheritedScope *autofocusScope) {
		if isUnavailable(element) {
			return
		}
		scope := inheritedScope
		if element.TagName == "dialog" {
			scope = &autofocusScope{}
		}
		if !scope.reported && isAutofocusControl(element) {
			if scope.first == nil {
				scope.first = element
			} else {
				related := rule.NewObject().Set("file", document.File).Set("line", scope.first.Line).Set("column", scope.first.Column)
				findings = append(findings, rule.NewFinding(
					document.File,
					element.Line,
					element.Column,
					"a11y-competing-autofocus",
					"More than one visible control requests autofocus in this scope. Choose which should receive focus first.",
				).
					Set("contextualReason", "Verify the intended initial focus and whether the controls are available together.").
					Set("related", []any{related}))
				scope.reported = true
			}
		}
		for _, child := range element.Children {
			if !template.BlocksFocusBranch(element, child) {
				visit(child, scope)
			}
		}
	}

	visit(body, &autofocusScope{})
	return findings
}

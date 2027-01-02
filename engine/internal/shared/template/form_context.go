package template

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

type FormContext = model.FormContext

func isLabelLike(element *MarkupElement) bool {
	return element.TagName == "label" || !element.IsIntrinsic
}

var thymeleafFragmentAttribute = jsre.MustCompile(`^(?:th:|data-th-)(?:insert|replace|include)$`, "")
var thymeleafMarker = jsre.MustCompile(`(?:th:|data-th-)`, "i")
var messageRecipientField = jsre.MustCompile(`^(?:(?:global|default)?to|recipient)(?:email)?$`, "i")
var messageRecipientPlaceholder = jsre.MustCompile(`(?:^recipient@)|\bSMTP_TO\b`, "i")
var messageSenderField = jsre.MustCompile(`^(?:(?:global|default)?from|sender)(?:email)?$`, "i")
var messageSenderPlaceholder = jsre.MustCompile(`(?:^sender@)|\bSMTP_FROM\b`, "i")
var classSeparator = jsre.MustCompile(`[ \t\n\f\r]+`, "")

// FormAndLabelTargets is formAndLabelTargets. Labels of components count too: a `<Label htmlFor="x">` names the
// control with that id just as a `<label>` does. The result has no Ancestors, as the TS object has none.
func FormAndLabelTargets(document *MarkupDocument, requireLabelContent bool) FormContext {
	formsByID := jskit.NewMap[string, *MarkupElement]()
	labelledIds := jskit.NewSet[string]()
	hasStaticLabelFor := false
	hasDynamicLabelFor := false
	hasOpaqueLabels := false
	mayIncludeThymeleafFragments := document.StandaloneHtml && (strings.Contains(document.Text, "th:") || thymeleafMarker.Test(document.Text))
	var visit func(element *MarkupElement)
	visit = func(element *MarkupElement) {
		if element.TagName == "template" {
			return
		}
		hasOpaqueLabels = hasOpaqueLabels || element.MayContainLabels
		if mayIncludeThymeleafFragments && !hasOpaqueLabels {
			hasOpaqueLabels = slices.ContainsFunc(element.Attributes, isThymeleafFragment)
		}
		if element.IsIntrinsic && element.TagName == "form" {
			if id, _ := StaticAttributeText(element, "id"); id != "" {
				if formsByID.Has(id) {
					formsByID.Set(id, nil)
				} else {
					formsByID.Set(id, element)
				}
			}
		}
		var target *MarkupAttribute
		if isLabelLike(element) {
			target = AttributeNamed(element, "for")
		}
		if target != nil && target.Value.Kind == MarkupValueStatic {
			hasStaticLabelFor = true
			if !requireLabelContent || !IsEmptyLabel(element) {
				labelledIds.Add(target.Value.Text)
			}
		} else if target != nil {
			hasDynamicLabelFor = true
		}
		for _, child := range element.Children {
			visit(child)
		}
	}
	for _, root := range document.Roots {
		visit(root)
	}
	return FormContext{
		LabelledIds:        labelledIds,
		HasStaticLabelFor:  hasStaticLabelFor,
		HasDynamicLabelFor: hasDynamicLabelFor,
		HasOpaqueLabels:    hasOpaqueLabels,
		FormsByID:          formsByID,
	}
}

// IsEmptyLabel requires a label with no text or bindings. A wrapped form control
// cannot name itself, but other children can supply a name, such as an image's alt.
func IsEmptyLabel(element *MarkupElement) bool {
	if element.TagName != "label" || !element.HasOnlyElementChildren || element.HasSpreadAttributes {
		return false
	}
	for _, attribute := range element.Attributes {
		if attribute.Value.Kind != MarkupValueStatic {
			return false
		}
		switch attribute.Name {
		case "for", "class", "id":
		default:
			return false
		}
	}
	if len(element.Children) == 0 {
		return true
	}
	if len(element.Children) != 1 {
		return false
	}
	child := element.Children[0]
	if target, explicit := StaticAttributeText(element, "for"); explicit {
		if id, written := StaticAttributeText(child, "id"); !written || target != id {
			return false
		}
	}
	switch child.TagName {
	case "input", "select", "textarea":
		return true
	}
	return false
}

func isThymeleafFragment(attribute *MarkupAttribute) bool {
	return thymeleafFragmentAttribute.Test(attribute.Name)
}

// LabelMayTargetId is labelMayTargetId.
func LabelMayTargetId(id *MarkupAttribute, context FormContext) bool {
	return context.HasDynamicLabelFor || context.HasOpaqueLabels || id.Value.Kind == MarkupValueDynamic ||
		context.LabelledIds.Has(id.Value.Text)
}

// FormMayDisableAutocomplete is formMayDisableAutocomplete.
func FormMayDisableAutocomplete(element *MarkupElement, context FormContext) bool {
	form := AttributeNamed(element, "form")
	if form != nil && form.Value.Kind == MarkupValueDynamic {
		return true
	}
	// A present, empty reference has no form owner, even inside a form.
	if form != nil && form.Value.Text == "" {
		return false
	}
	var owner *MarkupElement
	if form != nil {
		owner, _ = context.FormsByID.Get(form.Value.Text)
	} else {
		for index := len(context.Ancestors) - 1; index >= 0; index-- {
			ancestor := context.Ancestors[index]
			if ancestor.IsIntrinsic && ancestor.TagName == "form" {
				owner = ancestor
				break
			}
		}
	}
	if owner == nil {
		return form != nil
	}
	policy := AttributeNamed(owner, "autocomplete")
	return owner.HasSpreadAttributes || (policy != nil && policy.Value.Kind == MarkupValueDynamic) ||
		(policy != nil && jskit.ToLowerCase(jskit.Trim(policy.Value.Text)) == "off")
}

// IsMessageAddress: in a message editor, the participant address may belong to someone other than the visitor.
func IsMessageAddress(element *MarkupElement) bool {
	if typeText, _ := StaticAttributeText(element, "type"); jskit.ToLowerCase(typeText) != "email" {
		return false
	}
	valueAttribute := AttributeNamed(element, "value")
	if valueAttribute == nil || valueAttribute.Value.Kind != MarkupValueDynamic || valueAttribute.Value.ValueField == "" {
		return false
	}
	placeholderText, _ := StaticAttributeText(element, "placeholder")
	placeholder := jskit.Trim(placeholderText)
	valueField := valueAttribute.Value.ValueField
	if messageRecipientField.Test(valueField) {
		return messageRecipientPlaceholder.Test(placeholder)
	}
	return messageSenderField.Test(valueField) && messageSenderPlaceholder.Test(placeholder)
}

// IsHiddenFilePicker is isHiddenFilePicker.
func IsHiddenFilePicker(element *MarkupElement, document *MarkupDocument) bool {
	display := document.ScopedDisplay
	if display == nil || element.TagName != "input" {
		return false
	}
	if typeText, _ := StaticAttributeText(element, "type"); jskit.ToLowerCase(typeText) != "file" {
		return false
	}
	if ref, _ := StaticAttributeText(element, "ref"); ref == "" {
		return false
	}
	if AttributeNamed(element, "style") != nil {
		return false
	}
	classAttributes := 0
	for _, attribute := range element.Attributes {
		if attribute.Name == "class" {
			classAttributes++
		}
	}
	if classAttributes != 1 {
		return false
	}
	classText, _ := StaticAttributeText(element, "class")
	classes := classSeparator.Split(classText)
	hidden := false
	overridden := false
	for _, name := range classes {
		if display.Hidden.Has(name) {
			hidden = true
		}
		if display.Overrides.Has(name) {
			overridden = true
		}
	}
	return hidden && !overridden
}

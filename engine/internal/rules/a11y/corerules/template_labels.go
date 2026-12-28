package corerules

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// The document's own list of labels leaves out `<template>` contents, which a page may never render. A control inside
// a template is rendered together with the labels beside it, as in Alpine's x-if and x-for.

type templateLabelsKey struct{ holder *template.MarkupElement }

// labelledInSameTemplate is true when a label points at the control's id from a template that holds the control. What
// another template renders may be gone while the control is there, so its labels do not count.
func labelledInSameTemplate(id *template.MarkupAttribute, context *RuleContext) bool {
	if id.Value.Kind != template.MarkupValueStatic {
		return false
	}
	for index := len(context.Ancestors) - 1; index >= 0; index-- {
		holder := context.Ancestors[index]
		if holder.TagName != "template" {
			continue
		}
		if templateLabelTargets(holder, context.Document)[id.Value.Text] {
			return true
		}
		// A shadow root keeps its ids to itself.
		if template.HasAttribute(holder, "shadowrootmode") {
			return false
		}
	}
	return false
}

func templateLabelTargets(holder *template.MarkupElement, document *template.MarkupDocument) map[string]bool {
	return document.Memo(templateLabelsKey{holder}, func() any {
		labelled := map[string]bool{}
		collectLabelTargets(holder.Children, labelled)
		return labelled
	}).(map[string]bool)
}

func collectLabelTargets(elements []*template.MarkupElement, labelled map[string]bool) {
	for _, element := range elements {
		if element.TagName == "template" {
			continue
		}
		if target, written := template.StaticAttributeText(element, "for"); written && target != "" && (element.TagName == "label" || !element.IsIntrinsic) {
			labelled[target] = true
		}
		collectLabelTargets(element.Children, labelled)
	}
}

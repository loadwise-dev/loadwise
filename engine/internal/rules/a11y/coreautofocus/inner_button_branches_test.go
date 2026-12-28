package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestRowBranchesRepeatInnerButtons(t *testing.T) {
	const component = `<script setup>
function onRowClick() {
    if (canAdd.value) {
        toggleLayer()
    } else if (hasChildren.value) {
        expanded.value = !expanded.value
    }
}

function onCaretClick() {
    expanded.value = !expanded.value
}
</script>

<template>
    <div class="item">
        <div class="title" @click="onRowClick" @mouseenter="preview">
            <button v-if="canAdd" class="btn" @click.stop="toggleLayer()">Add</button>
            <button v-if="hasChildren" class="btn" @click.stop="onCaretClick">Expand</button>
            <span>{{ name }}</span>
        </div>
    </div>
</template>
`
	for from, to := range map[string]string{
		"": "",
		// The button's click reaches the row too.
		`@click.stop="toggleLayer()"`: `@click="toggleLayer()"`,
		// The button does something else.
		`@click.stop="toggleLayer()">`: `@click.stop="removeLayer()">`,
		// The button shows under another condition than the branch that runs its action.
		`<button v-if="canAdd"`:             `<button v-if="isAdmin"`,
		`<button v-if="canAdd" class="btn"`: `<button v-if="canAdd" disabled class="btn"`,
		// The branch does more than the button.
		"        toggleLayer()\n": "        toggleLayer()\n        track()\n",
		// A last branch runs when no button is shown.
		"    }\n}\n\nfunction onCaretClick": "    } else {\n        openDetails()\n    }\n}\n\nfunction onCaretClick",
		// A handler that reads its event can act on what was clicked.
		"function onRowClick() {": "function onRowClick(event) {",
		// An element with its own click handler may stop the button's click.
		`<button v-if="canAdd" class="btn" @click.stop="toggleLayer()">Add</button>`: `<div @click="select"><button v-if="canAdd" class="btn" @click.stop="toggleLayer()">Add</button></div>`,
	} {
		source := strings.Replace(component, from, to, 1)
		document := template.TemplateDocument("Item.vue", source, template.DialectVue, nil)
		assertRowClickContext(t, document, from == "", from)
	}
}

func TestRowConditionMatchesButtonWrapper(t *testing.T) {
	const component = `<script setup>
function openFromRow() {
  if (!open.value) {
    openBox()
  }
}
function openBox() {
  open.value = true
}
</script>
<template>
  <div class="flex" @click="openFromRow">
    <div class="me-3"><Avatar /></div>
    <div class="relative" v-show="!open">
      <button class="w-full" @click.stop="openBox">Add a comment</button>
    </div>
  </div>
</template>
`
	for from, to := range map[string]string{
		"":                             "",
		`v-show="!open"`:               `v-show="!closed"`,
		`<div class="relative" v-show`: `<div class="relative" hidden v-show`,
		`<div class="relative"`:        `<div class="relative" v-else`,
		`v-show="!open">`:              `v-show="!open" v-for="note in notes">`,
	} {
		source := strings.Replace(component, from, to, 1)
		document := template.TemplateDocument("Comments.vue", source, template.DialectVue, nil)
		assertRowClickContext(t, document, from == "", from)
	}
}

// assertRowClickContext checks the finding on the first clickable element, the row.
func assertRowClickContext(t *testing.T, document *template.MarkupDocument, contextual bool, change string) {
	t.Helper()
	findings := clickableFindings(document)
	if len(findings) == 0 {
		t.Fatalf("missing clickable finding after %q", change)
	}
	if _, found := findings[0].Get("contextualReason"); found != contextual {
		t.Errorf("after %q: contextual=%v, want %v (%v)", change, found, contextual, findings[0].String("contextualReason"))
	}
}

func clickableFindings(document *template.MarkupDocument) []*rule.Finding {
	var clickable []*rule.Finding
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == "a11y-clickable-non-interactive" {
			clickable = append(clickable, finding)
		}
	}
	return clickable
}

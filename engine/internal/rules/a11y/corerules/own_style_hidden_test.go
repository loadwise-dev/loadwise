package corerules_test

import (
	"strings"
	"testing"
)

func TestControlHiddenByItsOwnStylesheet(t *testing.T) {
	const page = "/app/src/Upload.vue"
	const source = `<template><div><input ref="chooser" class="chooser" type="file"></div></template>
<script setup>const open = () => chooser.value.click()</script>
<style scoped lang="scss">
// the picker's own input
.chooser { display: none; }
.panel { .row { display: flex; } & .icon { display: block; } }
</style>`
	change := func(old, replacement string) string { return strings.Replace(source, old, replacement, 1) }
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"hidden by its class", page, source, true},
		{"only visually hidden", page, change("display: none", "opacity: 0"), false},
		{"hidden on small screens", page, change(".chooser { display: none; }", "@media (max-width: 9em) { .chooser { display: none; } }"), false},
		{"hidden under another element", page, change(".chooser {", ".compact .chooser {"), false},
		{"shown under a state", page, change(".panel {", ".open .chooser { display: block; }\n.panel {"), false},
		{"shown by a nested rule", page, change(".chooser { display: none; }", ".chooser { display: none; &.ready { display: inline; } }"), false},
		{"shown as an input", page, change(".panel {", ".panel input[type=file] { display: block; }\n.panel {"), false},
		{"class binding", page, change(`class="chooser"`, `class="chooser" :class="{ ready: on }"`), false},
		{"inline style", page, change(`class="chooser"`, `class="chooser" style="display: block"`), false},
		{"shown by a script", page, change("chooser.value.click()", "{ chooser.value.click(); chooser.value.style.display = 'block' }"), false},
		{"no script opens it", page, change("chooser.value.click()", "chooser.value.focus()"), false},
		{"text field", page, change(`type="file"`, `type="text"`), false},
		{"styles of the whole application", page, change("<style scoped", "<style"), false},
	})
}

func TestControlHiddenByItsAngularStylesheet(t *testing.T) {
	const page = "/app/src/upload.component.html"
	for name, example := range map[string]struct {
		styleUrl   string
		contextual bool
	}{
		"named by the component": {"./upload.component.scss", true},
		"not named":              {"./shared.scss", false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{
				page:                             `<input #chooser class="chooser" type="file"><button type="button" (click)="chooser.click()">Pick</button>`,
				"/app/src/upload.component.ts":   `@Component({styleUrls: ["` + example.styleUrl + `"]}) export class UploadComponent {}`,
				"/app/src/upload.component.scss": `.chooser { display: none; }`,
			}, page, "a11y-missing-form-label", example.contextual)
		})
	}
}

func TestButtonAfterTheOptionsOfASelect(t *testing.T) {
	const page = "/app/src/pick.vue"
	checkEvidence(t, "a11y-button-missing-name", []evidenceExample{
		{"after the options", page, `<template><select aria-label="Unit"><option>kg</option><button></button></select></template>`, true},
		{"first child of a customizable select", page, `<template><select aria-label="Unit"><button></button><option>kg</option></select></template>`, false},
		{"outside a select", page, `<template><div><span>kg</span><button></button></div></template>`, false},
	})
}

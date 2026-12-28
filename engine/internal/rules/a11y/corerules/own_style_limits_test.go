package corerules_test

import (
	"strings"
	"testing"
)

func TestOwnStylesheetThatMayShowTheControl(t *testing.T) {
	const page = "/app/src/Upload.vue"
	const source = `<template><div><input ref="chooser" class="chooser" type="file"></div></template>
<script setup>const open = () => { chooser.value.click() }</script>
<style scoped>.chooser { display: none; }</style>`
	change := func(old, replacement string) string { return strings.Replace(source, old, replacement, 1) }
	script := func(statement string) string {
		return change("chooser.value.click()", "chooser.value.click(); "+statement)
	}
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"unchanged", page, source, true},
		{"class added by script", page, script("chooser.value.classList.add('ready')"), false},
		{"class name replaced", page, script("chooser.value.className = 'ready'"), false},
		{"style attribute written", page, script("chooser.value.setAttribute('style', 'display:block')"), false},
		{"style property set", page, script("chooser.value.style.setProperty('display', 'block')"), false},
		{"utility applied", page, change("display: none;", "display: none; @apply block;"), false},
		{"styles in another file", page, source + `<style scoped src="./upload.css"></style>`, false},
		{"renamed by a style module", page, change("<style scoped>", "<style scoped>.panel { color: red; }</style><style module>"), false},
	})
}

func TestAngularStylesheetsAreAllRead(t *testing.T) {
	const page = "/app/src/upload.component.html"
	for _, example := range []struct {
		name, metadata, shared string
		contextual             bool
	}{
		{"one stylesheet", `styleUrl: './upload.component.scss'`, "", true},
		{"second one is silent", `styleUrls: ['./upload.component.scss', '../shared.css']`, `.panel { display: flex; }`, true},
		{"second one shows it", `styleUrls: ['./upload.component.scss', '../shared.css']`, `.chooser { display: block; }`, false},
		{"second one is missing", `styleUrls: ['./upload.component.scss', './absent.css']`, "", false},
		{"inline styles as well", `styleUrls: ['./upload.component.scss'], styles: ['.chooser { display: block }']`, "", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			expectContext(t, map[string]string{
				page:                             `<input #chooser class="chooser" type="file"><button type="button" (click)="chooser.click()">Pick</button>`,
				"/app/src/upload.component.ts":   `@Component({` + example.metadata + `}) export class UploadComponent {}`,
				"/app/src/upload.component.scss": `.chooser { display: none; }`,
				"/app/shared.css":                example.shared,
			}, page, "a11y-missing-form-label", example.contextual)
		})
	}
}

func TestButtonThatASelectMayRender(t *testing.T) {
	const page = "/app/src/pick.vue"
	const picker = `<select aria-label="Unit"><option>kg</option><button></button></select>`
	checkEvidence(t, "a11y-button-missing-name", []evidenceExample{
		{"classic select", page, `<template>` + picker + `</template><style>select { color: red; }</style>`, true},
		{"customizable select", page, `<template>` + picker + `</template><style>select, ::picker(select) { appearance: base-select; }</style>`, false},
	})
}

package corerules_test

import (
	"strings"
	"testing"
)

func TestFilePickerHiddenByAQualifiedRule(t *testing.T) {
	const page = "/app/src/Reply.vue"
	const source = `<template><div class="reply"><p class="row"><input ref="chooser" class="chooser" type="file"></p><textarea ref="words" aria-label="Reply"></textarea></div></template>
<script setup>const open = () => chooser.value?.click()</script>
<style>
.thread .reply { display: flex; }
.thread .chooser { display: none; }
</style>`
	change := func(old, replacement string) string { return strings.Replace(source, old, replacement, 1) }
	script := func(statement string) string {
		return change("chooser.value?.click()", "{ chooser.value?.click(); "+statement+" }")
	}
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"below the class that the root needs", page, source, true},
		{"below the root", page, change(".thread .chooser", ".reply .chooser"), true},
		{"nested below the root", page, change(".thread .chooser { display: none; }", ".reply { .row { .chooser { display: none; } } }"), true},
		{"below a class that nothing here has", page, change(".thread .chooser", ".compact .chooser"), false},
		{"below a state of the root", page, change(".thread .chooser", ".reply.closed .chooser"), false},
		{"on small screens", page, change(".thread .chooser { display: none; }", "@media (max-width: 9em) { .thread .chooser { display: none; } }"), false},
		{"shown by another rule", page, change("</style>", ".open .chooser { display: block; }\n</style>"), false},
		{"class alone", page, change(".thread .chooser", ".chooser"), false},
		{"no script opens it", page, change("chooser.value?.click()", "chooser.value?.focus()"), false},
		{"another element styled", page, script("words.value.style.display = 'block'"), true},
		{"unknown reference styled", page, script("const target = chooser; target.value.style.display = 'block'"), false},
		{"property that shows nothing", page, script("target.value.style['background-image'] = address"), true},
		{"display by its quoted name", page, script("target.value.style['display'] = 'block'"), false},
		{"below a state that the root does without", page, change("<style>", "<style>\n.reply { margin: 0; }"), false},
		{"class list read", page, script("if (panel.classList.contains('open')) close()"), true},
		{"class list written", page, script("panel.classList.add('open')"), false},
		{"created element styled", page, script("const frame = document.createElement('i'); frame.className = 'frame'"), true},
		{"element created later", page, script("let frame; frame = document.createElement('i'); frame.className = 'frame'"), true},
		{"created in a block that ended", page, script("let frame = chooser.value; if (busy) { const frame = document.createElement('i') } frame.className = 'frame'"), false},
		{"created name taken by a parameter", page, script("const frame = document.createElement('i'); const show = (frame) => { frame.className = 'frame' }; show(chooser.value)"), false},
		{"picker styled", page, script("chooser.value.style.display = 'block'"), false},
		{"element inside another reference", page, script("words.value.nextSibling.style.display = 'block'"), false},
		{"styles in another file", page, source + `<style src="./reply.css"></style>`, false},
	})
}

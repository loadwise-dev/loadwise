package corerules_test

import "testing"

func TestNoneditableCustomButtonNeedsKeyboardSupport(t *testing.T) {
	const html, jsx, vue = "/app/index.html", "/app/Page.tsx", "/app/Page.vue"
	const ruleID = "a11y-clickable-non-interactive"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{html, `<div role="button" onclick="save()">Save</div>`, 1},
		{html, `<div role="button" contenteditable="false" onclick="save()">Save</div>`, 1},
		{html, `<div contenteditable><span role="button" contenteditable="FALSE" onclick="save()">Save</span></div>`, 1},
		{html, `<div contenteditable><span role="button" contenteditable=" false " onclick="save()">Save</span></div>`, 0},
		{html, `<div contenteditable><span role="button" contenteditable="inherit" onclick="save()">Save</span></div>`, 0},
		{html, `<div role="button" contenteditable="true" onclick="save()">Save</div>`, 0},
		{html, `<div role="button" contenteditable="plaintext-only" onclick="save()">Save</div>`, 0},
		{html, `<div role="button" contenteditable="" onclick="save()">Save</div>`, 0},
		{html, `<div role="button" contenteditable="false" tabindex="0" onclick="save()" onkeydown="save()">Save</div>`, 0},
		{jsx, `const Page = () => <div role="button" contentEditable="false" onClick={save}>Save</div>`, 1},
		{jsx, `const Page = () => <div role="button" contentEditable={false} onClick={save}>Save</div>`, 1},
		{jsx, `const Page = () => <div role="button" contentEditable={true} onClick={save}>Save</div>`, 0},
		{jsx, `const Page = () => <div role="button" contentEditable={editing} onClick={save}>Save</div>`, 0},
		{jsx, `const Page = () => <div role="button" contentEditable={false} {...props} onClick={save}>Save</div>`, 0},
		{vue, `<template><div role="button" contenteditable="false" @click="save">Save</div></template>`, 1},
		{vue, `<template><div role="button" :contenteditable="editing" @click="save">Save</div></template>`, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}

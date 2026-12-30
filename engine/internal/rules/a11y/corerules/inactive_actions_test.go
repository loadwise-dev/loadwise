package corerules_test

import "testing"

func TestInactiveActionsAndKeyboardHandlers(t *testing.T) {
	const html, jsx, vue = "/app/page.html", "/app/Page.tsx", "/app/Page.vue"
	const click, link = "a11y-clickable-non-interactive", "a11y-placeholder-link-action"
	for _, example := range []struct {
		page, source, ruleID string
		want                 int
	}{
		{html, `<span onclick="open()" onkeydown="">Open</span>`, click, 1},
		{html, `<span onclick="">Text</span>`, click, 0},
		{html, `<div onclick="event.stopPropagation(); return false;">Text</div>`, click, 0},
		{html, `<span onclick="event.preventDefault(); open()">Open</span>`, click, 1},
		{html, `<a onclick="event.preventDefault()">Text</a>`, link, 0},
		{html, `<a onclick="event.preventDefault(); open()">Open</a>`, link, 1},
		{html, `<div onclick="open()" onkeyup="event.stopPropagation();">Open</div>`, click, 1},
		{html, `<span role="button" tabindex="0" onclick="open()" onkeydown="return false;">Open</span>`, click, 1},
		{html, `<span role="button" tabindex="0" onclick="open()" onkeydown="event.preventDefault(); open()">Open</span>`, click, 0},
		{html, `<span onclick="open()" onkeyup="" onkeydown="open()">Open</span>`, click, 0},
		{vue, `<template><span @click="open" @keydown.prevent>Open</span></template>`, click, 1},
		{vue, `<template><span @click="open" @keydown.prevent="open">Open</span></template>`, click, 0},
		{jsx, `const Open = () => <span onClick={open} onKeyDown={handleKey}>Open</span>`, click, 0},
		{jsx, `const Open = () => <span onClick={open} inert={false}>Open</span>`, click, 1},
		{jsx, `const Open = () => <span onClick={open} inert={paused}>Open</span>`, click, 1},
		{html, `<span onclick="open()" inert>Open</span>`, click, 0},
		{html, `<section inert><span onclick="open()">Open</span></section>`, click, 0},
		{html, `<section inert><a onclick="open()">Open</a></section>`, link, 0},
		{html, `<section inert><dialog><span onclick="open()">Open</span></dialog></section>`, click, 1},
		{html, `<dialog inert><span onclick="open()">Open</span></dialog>`, click, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, example.ruleID); got != example.want {
			t.Errorf("%q: got %d %s findings, want %d", example.source, got, example.ruleID, example.want)
		}
	}
}

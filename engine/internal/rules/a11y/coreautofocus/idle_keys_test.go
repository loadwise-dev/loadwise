package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestACustomButtonNeedsAKeyThatPressesIt(t *testing.T) {
	const vue, jsx, angular, svelte = `<template><div role="button" tabindex="0" @click="open" KEYS>Open</div></template>`,
		`const Page = () => <div role="button" tabIndex={0} onClick={open} KEYS>Open</div>;`,
		`<div role="button" tabindex="0" (click)="open()" KEYS>Open</div>`,
		`<div role="button" tabindex="0" onclick={open} KEYS>Open</div>`
	sveltePage := func(source string) *template.MarkupDocument {
		return template.TemplateDocument("Row.svelte", source, template.DialectSvelte, nil)
	}
	for _, sample := range []struct {
		page     func(string) *template.MarkupDocument
		markup   string
		keys     string
		reported bool
	}{
		{vuePage, vue, `@keydown.esc="close"`, true},
		{vuePage, vue, `@keyup.arrow-down.prevent="next"`, true},
		{vuePage, vue, `@keydown.esc="close" @keydown.enter="open"`, false},
		{vuePage, vue, `@keydown.esc.enter="toggle"`, false},
		{vuePage, vue, `@keydown.ctrl="open"`, false},
		{vuePage, vue, `@keydown="press"`, false},
		{angularPage, angular, `(keyup.escape)="close()"`, true},
		{angularPage, angular, `(keydown.shift.tab)="back()"`, true},
		{angularPage, angular, `(keyup.enter)="open()"`, false},
		{jsxPage, jsx, `onKeyDown={(event) => { if (event.key === 'Escape') close(); }}`, true},
		{jsxPage, jsx, `onKeyDown={(event) => { if (event.key === "Tab") { close(); } }}`, true},
		{jsxPage, jsx, `onKeyDown={(event) => event.key === 'ArrowDown' && next()}`, true},
		{jsxPage, jsx, `onKeyDown={(event) => { if (event.key === 'Escape') close(); else open(); }}`, false},
		{jsxPage, jsx, `onKeyDown={(event) => { if (event.key === 'Escape') { close(); } open(); }}`, false},
		{jsxPage, jsx, `onKeyDown={(event) => { if (event.key === 'Enter') open(); }}`, false},
		{jsxPage, jsx, `onKeyDown={press}`, false},
		{sveltePage, svelte, `onkeydown={(event) => { if (event.key === 'Escape') close(); }}`, true},
		{sveltePage, svelte, `onkeydown={press}`, false},
	} {
		if got := len(clickableFindings(sample.page(strings.Replace(sample.markup, "KEYS", sample.keys, 1)))) > 0; got != sample.reported {
			t.Errorf("%s: reported %v, want %v", sample.keys, got, sample.reported)
		}
	}
}

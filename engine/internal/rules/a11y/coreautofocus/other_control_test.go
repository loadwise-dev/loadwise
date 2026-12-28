package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func clickFinding(t *testing.T, file, source string, dialect template.TemplateDialect) (found bool, reason string) {
	t.Helper()
	document := template.TemplateDocument(file, source, dialect, nil)
	if strings.HasSuffix(file, ".tsx") {
		document = jsxPage(source)
	}
	for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(map[string]string{}, true), document) {
		if finding.RuleID() == "a11y-clickable-non-interactive" && strings.Contains(finding.String("message"), "<div>") {
			return true, finding.String("contextualReason")
		}
	}
	return false, ""
}

func TestAlpineOutsideClickIsNoClickOfTheElement(t *testing.T) {
	for attribute, listens := range map[string]bool{
		`@click.outside="open = false"`:   false,
		`x-on:click.away="open = false"`:  false,
		`@click="open = false"`:           true,
		`x-on:click.stop="open = !shown"`: true,
	} {
		found, _ := clickFinding(t, "/app/page.html", "<div "+attribute+"><span>Menu</span></div>", template.DialectHTML)
		if found != listens {
			t.Errorf("%s: finding=%t, want %t", attribute, found, listens)
		}
	}
}

func TestChoiceThatLetsTheClickReachTheWrapper(t *testing.T) {
	const script = "<script setup>\nfunction pick(item) {\n  checked[item.id] = !checked[item.id]\n}\n</script>\n"
	pair := `<a-checkbox v-model:checked="checked[item.id]" v-if="multi" /><a-radio v-model:checked="checked[item.id]" v-else />`
	for _, test := range []struct {
		name, inner, click string
		contextual         bool
	}{
		{"pair", pair, "pick(item)", true},
		{"native", `<input type="checkbox" :checked="checked[item.id]">`, "pick(item)", true},
		{"one half", `<a-checkbox v-model:checked="checked[item.id]" v-if="multi" />`, "pick(item)", false},
		{"own click", `<a-checkbox :checked="checked[item.id]" @click.stop />`, "pick(item)", false},
		{"disabled", `<a-checkbox :checked="checked[item.id]" disabled />`, "pick(item)", false},
		{"other state", `<a-checkbox v-model:checked="enabled" />`, "pick(item)", false},
		{"other collection", `<a-checkbox v-model:checked="pinned[item.id]" />`, "pick(item)", false},
		{"other item", pair, "pick(other)", false},
		{"second statement", pair, "pick(item); save()", false},
		{"kit that stops the click", `<el-checkbox v-model="checked[item.id]" />`, "pick(item)", false},
	} {
		source := script + `<template><div @click="` + test.click + `"><span>` + test.inner + `</span></div></template>`
		found, reason := clickFinding(t, "/app/list.vue", source, template.DialectVue)
		if !found || (reason != "") != test.contextual {
			t.Errorf("%s: found=%t reason=%q, want contextual=%t", test.name, found, reason, test.contextual)
		}
	}
}

func TestAnotherNativeControlChangesTheSameState(t *testing.T) {
	const click = `onclick={() => { if (foldable && !isOpen) { isOpen = true; } }}`
	const toggle = `<button onclick={() => { isOpen = !isOpen; }}>Show files</button>`
	for _, test := range []struct {
		name, sibling string
		contextual    bool
	}{
		{"same condition", "{#if foldable}" + toggle + "{/if}", true},
		{"always", toggle, true},
		{"other condition", "{#if editing}" + toggle + "{/if}", false},
		{"other branch", "{#if foldable}<span></span>{:else}" + toggle + "{/if}", false},
		{"other state", `<button onclick={() => { isPinned = !isPinned; }}>Pin</button>`, false},
		{"disabled", `<button disabled onclick={() => { isOpen = !isOpen; }}>Show</button>`, false},
	} {
		found, reason := clickFinding(t, "/app/section.svelte", "<section><div "+click+">Body</div>"+test.sibling+"</section>", template.DialectSvelte)
		if !found || (reason != "") != test.contextual {
			t.Errorf("%s: found=%t reason=%q, want contextual=%t", test.name, found, reason, test.contextual)
		}
	}
	// Without `.stop` the button's click goes on to the row, which flips the flag back.
	for click, contextual := range map[string]bool{`@click.stop="enabled = !enabled"`: true, `@click="enabled = !enabled"`: false} {
		source := `<template><div @click="enabled = !enabled"><button ` + click + `>Sign in</button></div></template>`
		found, reason := clickFinding(t, "/app/env.vue", source, template.DialectVue)
		if !found || (reason != "") != contextual {
			t.Errorf("%s: found=%t reason=%q, want contextual=%t", click, found, reason, contextual)
		}
	}
	const label = `<template><div @click="enabled = !enabled"><label @click.stop><input v-model="enabled" type="checkbox">On</label></div></template>`
	if found, reason := clickFinding(t, "/app/env.vue", label, template.DialectVue); !found || reason == "" {
		t.Errorf("stopped checkbox: found=%t reason=%q", found, reason)
	}
}

func TestLinkButtonWithTheSameAddress(t *testing.T) {
	for address, contextual := range map[string]bool{"zapUrl": true, "otherUrl": false} {
		source := "export const Card = ({ zapUrl, otherUrl }) => <div onClick={(e) => { e.stopPropagation(); openWindow(zapUrl); }}>" +
			"<p>Swap</p><LinkButton href={" + address + "} label=\"Zapper\" /></div>;"
		found, reason := clickFinding(t, "/app/card.tsx", source, template.DialectHTML)
		if !found || (reason != "") != contextual {
			t.Errorf("%s: found=%t reason=%q, want contextual=%t", address, found, reason, contextual)
		}
	}
}

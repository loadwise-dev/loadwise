package corerules_test

import (
	"strings"
	"testing"
)

func TestChoiceInsideTheClickedElementIsContext(t *testing.T) {
	const vueCard = `<script setup>
function toggleRow(row) {
  if (props.locked) return
  row.selected = !row.selected
}
</script>
<template><div @click="toggleRow(row)"><FormControl type="checkbox" v-model="row.selected" :disabled="locked" /><p>{{ row.name }}</p></div></template>`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"disabled by the same flag", "/p/Lots.tsx", component(`<div onClick={() => !locked && toggleLot(lot)}><Checkbox checked={on} disabled={locked} /></div>`), true},
		{"the click works only while the checkbox is off", "/p/Lots.tsx", component(`<div onClick={() => locked && toggleLot(lot)}><Checkbox checked={on} disabled={locked} /></div>`), false},
		{"disabled by another flag", "/p/Lots.tsx", component(`<div onClick={() => !locked && toggleLot(lot)}><Checkbox checked={on} disabled={busy} /></div>`), false},
		{"checkbox with an empty change handler", "/p/All.tsx", component(`<div onClick={() => all ? unselectAll() : selectAll()}><input type="checkbox" checked={all} onChange={() => null} /></div>`), true},
		{"checkbox that does something else", "/p/All.tsx", component(`<div onClick={() => all ? unselectAll() : selectAll()}><input type="checkbox" checked={all} onChange={() => save()} /></div>`), false},
		{"form component told to be a checkbox", "/p/Card.vue", vueCard, true},
		{"picture of a checkbox", "/p/Card.vue", strings.Replace(vueCard, ` v-model="row.selected"`, "", 1), false},
		{"form component for text", "/p/Card.vue", strings.Replace(vueCard, `type="checkbox"`, `type="text"`, 1), false},
	})
}

func TestClickAlreadyOfferedAroundOrBesideIsContext(t *testing.T) {
	const upload = `<div><div (click)="choose()"><i class="photo"></i></div><acme-button (buttonClick)="choose()">Choose</acme-button></div>`
	const banner = `<html lang="en"><body><div><a href="#" onclick="banner.hide();return false;">Hide<div class="cross" onclick="banner.hide();return false;"></div></a></div></body></html>`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"button component with its own click event", "/p/upload.component.html", upload, true},
		{"button component that does something else", "/p/upload.component.html", strings.Replace(upload, `(buttonClick)="choose()"`, `(buttonClick)="remove()"`, 1), false},
		{"inside a link with the same handler", "/p/banner.html", banner, true},
		{"inside a link with another handler", "/p/banner.html", strings.Replace(banner, `<a href="#" onclick="banner.hide()`, `<a href="#" onclick="banner.open()`, 1), false},
	})
}

func TestRouterLinkAroundItsSlotIsContext(t *testing.T) {
	const link = `<template><router-link :to="{ name: 'List' }" v-slot="{ navigate }"><span class="more" @click="navigate">All</span></router-link></template>`
	manifest := func(version string) string { return `{"dependencies":{"vue-router":"` + version + `"}}` }
	examples := []struct {
		name, source, version string
		contextual            bool
	}{
		{"router 4 keeps the link", link, "^4.2.0", true},
		{"router 3 drops the link", link, "^3.5.0", false},
		{"custom drops the link", strings.Replace(link, "<router-link", "<router-link custom", 1), "^4.2.0", false},
		{"another action", strings.Replace(link, `"navigate">`, `"remove">`, 1), "^4.2.0", false},
	}
	for _, example := range examples {
		t.Run(example.name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/src/More.vue": example.source, "/p/package.json": manifest(example.version)},
				"/p/src/More.vue", "a11y-clickable-non-interactive", example.contextual)
		})
	}
}

func TestClickThatIsNotTheElementsOwnIsContext(t *testing.T) {
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"a trigger from the caller may be a bare icon", "/p/Dialog.tsx", component(`<div style={props.style} onClick={() => { setOpen(true); }}>{props.trigger}</div>`), false},
		{"content is a label", "/p/Dialog.tsx", component(`<div style={props.style} onClick={() => { setOpen(true); }}>{props.label}</div>`), false},
	})
}

func TestClickThatOnlyLooksLikeAControl(t *testing.T) {
	const plus = `<div onClick={add} className={cn("absolute", disabled ? "pointer-events-none" : "")}><Button disabled={disabled}>Add</Button></div>`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"the button is off together with the element", "/p/Add.tsx", component(plus), true},
		{"the click runs only while the button is off", "/p/Add.tsx", component(`<div onClick={() => disabled && showUpgrade()}><Button disabled={disabled}>Export</Button></div>`), false},
		{"the guard lets only the turned off state through", "/p/Add.tsx", component(`<div onClick={() => { if (!disabled) return; showUpgrade(); }}><Button disabled={disabled}>Export</Button></div>`), false},
		{"both do nothing while disabled", "/p/Add.tsx", component(`<div onClick={() => { if (disabled) return; add(); }}><Button disabled={disabled}>Add</Button></div>`), true},
		{"the click may explain why the button is off", "/p/Add.tsx", component(strings.Replace(plus, "pointer-events-none", "opacity-50", 1)), false},
	})
}

func TestLibraryChoiceWithoutAHandler(t *testing.T) {
	const manifest = `{"dependencies":{"antd":"5.0.0"}}`
	const option = `<div onClick={onClick}><div><Radio checked={selected} /><span>{label}</span></div></div>`
	const fromLibrary, fromProject = "import { Radio } from 'antd';\n", "import { Radio } from './icons';\n"
	for _, example := range []struct {
		name, imports, markup string
		contextual            bool
	}{
		{"without a handler", fromLibrary, option, true},
		{"with its own handler", fromLibrary, strings.Replace(option, "{selected} />", "{selected} onChange={rename} />", 1), false},
		{"in a row that opens something", fromLibrary, strings.Replace(option, "{onClick}", "{() => openDetails(row)}", 1), false},
		{"a component of the project", fromProject, option, false},
		{"declared in the file", "const Radio = () => <span className=\"dot\" />;\n", option, false},
	} {
		t.Run(example.name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/Option.tsx": example.imports + component(example.markup), "/p/package.json": manifest},
				"/p/Option.tsx", "a11y-clickable-non-interactive", example.contextual)
		})
	}
}

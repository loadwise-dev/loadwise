package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A state that only appears after a click, or on some visits, leaves the control without one until then.
func TestCheckedStateScriptMustRunUnasked(t *testing.T) {
	const page = `<div id="modes"><button role="radio" data-theme-mode="dark">Dark</button></div>`
	const loop = `document.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-checked', String(option === chosen)));`
	for _, sample := range []struct {
		name, script string
		explained    bool
	}{
		{"called as the script starts", `function sync() { ` + loop + ` } sync();`, true},
		{"called once the document is ready", `const sync = () => { ` + loop + ` }; document.addEventListener('DOMContentLoaded', sync);`, true},
		{"exported and reached through another function", `function sync() { ` + loop + ` } function start() { sync(); } export { start };`, true},
		{"after a guard on the container", `export function sync() { const control = document.getElementById('modes'); if (!control) return; control.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-checked', 'false')); }`, true},
		{"two containers under one name", `function other() { const control = document.getElementById('other'); control.focus(); } export function sync() { const control = document.getElementById('modes'); control.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-checked', 'false')); }`, true},
		{"the name means another container here", `function modes() { const control = document.getElementById('modes'); control.focus(); } export function sync() { const control = document.getElementById('other'); control.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-checked', 'false')); } function last() { const control = document.getElementById('modes'); control.focus(); }`, false},
		{"only in a click listener", `document.addEventListener('click', () => { ` + loop + ` });`, false},
		{"held collection written in a click listener", `const options = document.querySelectorAll('[data-theme-mode]'); options.forEach(option => { option.addEventListener('click', () => { options.forEach(other => other.setAttribute('aria-checked', String(other === option))); }); });`, false},
		{"function called by a click listener alone", `function select() { ` + loop + ` } save.addEventListener('click', () => select());`, false},
		{"function handed to a click property", `function select() { ` + loop + ` } save.onclick = select;`, false},
		{"function nobody calls", `function select() { ` + loop + ` }`, false},
		{"jQuery in a click handler", `$('.mode').click(function () { $('[data-theme-mode]').attr('aria-checked', 'false'); });`, false},
		{"jQuery behind a condition", `if (touch) { $('[data-theme-mode]').attr('aria-checked', 'false'); }`, false},
		{"jQuery when the page is ready", `$(function () { $('[data-theme-mode]').attr('aria-checked', 'false'); });`, true},
		{"loop behind a condition", `if (saved) { ` + loop + ` }`, false},
		{"call behind a condition", `function sync() { ` + loop + ` } if (saved) sync();`, false},
		{"loop after an early return", `export function sync() { if (!saved) return; ` + loop + ` }`, false},
		{"unknown owner", `export function sync(dialog) { dialog.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-checked', 'false')); }`, false},
		{"document of a frame", `export function sync(document) { ` + loop + ` }`, false},
	} {
		explainedState(t, sample.name, "a11y-aria-role-missing-checked", "/app/index.html", template.DialectHTML, map[string]string{
			"/app/package.json": `{}`, "/app/src/settings.js": sample.script, "/app/index.html": page,
		}, sample.explained)
	}
}

func TestCheckedStateOfCallersNeedsEveryUse(t *testing.T) {
	const component = "<template>\n  <button role=\"switch\"><slot /></button>\n</template>\n"
	const passing = "<script setup>\nimport ToggleSwitch from './ToggleSwitch.vue'\n</script>\n<template><ToggleSwitch :aria-checked=\"on\" /></template>"
	for _, sample := range []struct {
		name, manifest, component, file, source string
		explained                               bool
	}{
		{"unrelated file", `{}`, component, "/app/src/Other.vue", `<template><div /></template>`, true},
		{"re-exported by its folder", `{}`, component, "/app/src/index.ts", "import ToggleSwitch from './ToggleSwitch.vue'\nexport default ToggleSwitch", true},
		{"use in a comment", `{}`, component, "/app/src/Other.vue", `<template><!-- <ToggleSwitch /> --><div /></template>`, true},
		{"empty state", `{}`, component, "/app/src/Other.vue", `<template><ToggleSwitch aria-checked="" /></template>`, false},
		{"undefined state", `{}`, component, "/app/src/Other.vue", `<template><ToggleSwitch :aria-checked="undefined" /></template>`, false},
		{"page at the package root", `{}`, component, "/app/app.vue", `<template><ToggleSwitch /></template>`, false},
		{"folder prefix added by auto-import", `{}`, component, "/app/src/Other.vue", `<template><BaseToggleSwitch /></template>`, false},
		{"dynamic component", `{}`, component, "/app/src/Other.vue", `<template><component :is="ToggleSwitch" /></template>`, false},
		{"render function", `{}`, component, "/app/src/list.ts", "import ToggleSwitch from './ToggleSwitch.vue'\nexport const cell = () => h(ToggleSwitch)", false},
		{"re-exported under another name", `{}`, component, "/app/src/index.ts", `export { default as Flip } from './ToggleSwitch.vue'`, false},
		{"loaded later under another name", `{}`, component, "/app/src/lazy.ts", `const Flip = defineAsyncComponent(() => import('./ToggleSwitch.vue'))`, false},
		{"component of a library with the same name", `{}`, component, "/app/src/Other.vue", "<script setup>\nimport { ToggleSwitch } from 'some-kit'\n</script>\n<template><ToggleSwitch :aria-checked=\"on\" /></template>", false},
		{"published library", `{"exports":"./dist/index.js"}`, component, "/app/src/Other.vue", `<template><div /></template>`, false},
		{"state declared as a prop", `{}`, component + "<script setup>defineProps({ ariaChecked: Boolean })</script>", "/app/src/Other.vue", `<template><div /></template>`, false},
		{"second root", `{}`, "<template>\n  <button role=\"switch\"><slot /></button>\n  <p>Help</p>\n</template>\n", "/app/src/Other.vue", `<template><div /></template>`, false},
	} {
		explainedState(t, sample.name, "a11y-aria-role-missing-checked", "/app/src/ToggleSwitch.vue", template.DialectVue, map[string]string{
			"/app/package.json": sample.manifest, "/app/src/ToggleSwitch.vue": sample.component, "/app/src/Panel.vue": passing, sample.file: sample.source,
		}, sample.explained)
	}
}

func TestTooltipOptionNeedsItsLabel(t *testing.T) {
	explainedState(t, "no aria-label", "a11y-invalid-aria", "/app/src/status.html", template.DialectHTML, map[string]string{
		"/app/package.json": `{}`, "/app/manifest.json": `{"id":"x","minAppVersion":"1.0.0"}`, "/app/src/status.html": `<div aria-label-classes="wide"></div>`,
	}, false)
}

func TestImageInsideButtonWithAnotherRole(t *testing.T) {
	for _, sample := range []struct {
		name, markup string
		explained    bool
	}{
		{"switch hides its content", `<button role="switch" aria-checked="true" aria-label="Wifi"><svg role="img"></svg></button>`, true},
		{"menu item shows its content", `<button role="menuitem" aria-label="Copy"><svg role="img"></svg></button>`, false},
		{"role only known at run time", `<button :role="kind" aria-label="Copy"><svg role="img"></svg></button>`, false},
	} {
		explainedState(t, sample.name, "a11y-svg-image-missing-name", "/app/src/Tool.vue", template.DialectVue,
			map[string]string{"/app/src/Tool.vue": "<template>" + sample.markup + "</template>"}, sample.explained)
	}
}

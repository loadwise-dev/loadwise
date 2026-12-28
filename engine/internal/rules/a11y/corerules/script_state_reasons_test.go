package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// explainedState reports whether the only finding of the rule carries a reason.
func explainedState(t *testing.T, name, ruleID, file string, dialect template.TemplateDialect, files map[string]string, want bool) {
	t.Helper()
	fileSystem := vfstest.FromMap(files, true)
	findings := corerules.CheckMarkupInFileSystem(fileSystem, template.TemplateDocument(file, files[file], dialect, nil))
	reported := 0
	for _, finding := range findings {
		if finding.RuleID() != ruleID {
			continue
		}
		reported++
		if (finding.String("contextualReason") != "") != want {
			t.Errorf("%s: want explained=%v, got %q", name, want, finding.String("contextualReason"))
		}
	}
	if reported != 1 {
		t.Errorf("%s: want one %s finding, got %d", name, ruleID, reported)
	}
}

func TestCheckedStateWrittenByScript(t *testing.T) {
	const page = `<div id="modes"><button role="radio" data-theme-mode="dark">Dark</button></div>`
	for _, sample := range []struct {
		name, script string
		explained    bool
	}{
		{"loop in the container", `const control = document.getElementById('modes'); control.querySelectorAll('[data-theme-mode]').forEach((option) => { const on = option.dataset.themeMode === mode; option.setAttribute('aria-checked', on ? 'true' : 'false'); });`, true},
		{"jQuery", `$('[data-theme-mode]').attr('aria-checked', 'false')`, true},
		{"reflected property", `for (const option of document.querySelectorAll('[data-theme-mode]')) { option.ariaChecked = String(option === chosen) }`, true},
		{"another container", `const control = document.getElementById('other'); control.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-checked', 'false'))`, false},
		{"behind a condition", `document.querySelectorAll('[data-theme-mode]').forEach(option => { if (option.active) option.setAttribute('aria-checked', 'true') })`, false},
		{"another attribute written", `document.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-pressed', 'true')); // aria-checked`, false},
		{"another selection", `document.querySelectorAll('[data-other]').forEach(option => option.setAttribute('aria-checked', 'true'))`, false},
		{"another element written", `document.querySelectorAll('[data-theme-mode]').forEach(option => summary.setAttribute('aria-checked', 'true'))`, false},
		{"empty value", `document.querySelectorAll('[data-theme-mode]').forEach(option => option.setAttribute('aria-checked', ''))`, false},
	} {
		explainedState(t, sample.name, "a11y-aria-role-missing-checked", "/app/index.html", template.DialectHTML, map[string]string{
			"/app/package.json": `{}`, "/app/src/settings.js": sample.script, "/app/index.html": page,
		}, sample.explained)
	}
}

func TestCheckedStatePassedByEveryCaller(t *testing.T) {
	const component = "<template>\n  <button role=\"switch\"><slot /></button>\n</template>\n"
	const imported = "<script setup>\nimport ToggleSwitch from './ToggleSwitch.vue'\n</script>\n"
	for _, sample := range []struct {
		name, component, caller string
		explained               bool
	}{
		{"every use passes it", component, imported + `<template><ToggleSwitch :aria-checked="on" /></template>`, true},
		{"one use does not", component, imported + `<template><ToggleSwitch :aria-checked="on" /><toggle-switch @click="flip" /></template>`, false},
		{"no use", component, `<template><div /></template>`, false},
		{"another local name", component, "<script setup>\nimport Flip from './ToggleSwitch.vue'\n</script>\n<template><ToggleSwitch :aria-checked=\"on\" /><Flip /></template>", false},
		{"attributes not passed on", component + "<script>export default { inheritAttrs: false }</script>", imported + `<template><ToggleSwitch :aria-checked="on" /></template>`, false},
		{"not the root", "<template>\n  <div><button role=\"switch\"><slot /></button></div>\n</template>\n", imported + `<template><ToggleSwitch :aria-checked="on" /></template>`, false},
	} {
		explainedState(t, sample.name, "a11y-aria-role-missing-checked", "/app/src/ToggleSwitch.vue", template.DialectVue, map[string]string{
			"/app/package.json": `{}`, "/app/src/ToggleSwitch.vue": sample.component, "/app/src/Panel.vue": sample.caller,
		}, sample.explained)
	}
}

func TestMisspelledAttributeBesideTheCorrectOne(t *testing.T) {
	for _, sample := range []struct {
		name, markup string
		explained    bool
	}{
		{"same value", `<input aria-label="Volume" aria-value-now="1" aria-valuenow="1">`, true},
		{"different value", `<input aria-label="Volume" aria-value-now="2" aria-valuenow="1">`, false},
		{"correct one absent", `<input aria-label="Volume" aria-value-now="1">`, false},
	} {
		explainedState(t, sample.name, "a11y-invalid-aria", "/app/page.html", template.DialectHTML,
			map[string]string{"/app/page.html": sample.markup}, sample.explained)
	}
}

func TestObsidianTooltipAttribute(t *testing.T) {
	const markup = `<div aria-label="Poisoned" aria-label-classes="wide"></div>`
	for _, sample := range []struct {
		name, manifest string
		explained      bool
	}{
		{"an Obsidian plugin", `{"id":"x","minAppVersion":"1.0.0"}`, true},
		{"a web manifest", `{"name":"x"}`, false},
	} {
		explainedState(t, sample.name, "a11y-invalid-aria", "/app/src/status.html", template.DialectHTML, map[string]string{
			"/app/package.json": `{}`, "/app/manifest.json": sample.manifest, "/app/src/status.html": markup,
		}, sample.explained)
	}
}

func TestImageInsideNamedButton(t *testing.T) {
	for _, sample := range []struct {
		name, markup string
		explained    bool
	}{
		{"button with a label", `<button aria-label="Back"><svg role="img"></svg></button>`, true},
		{"button without one", `<button><svg role="img"></svg></button>`, false},
		{"empty label", `<button aria-label=" "><svg role="img"></svg></button>`, false},
		{"link with a label", `<a href="/" aria-label="Back"><svg role="img"></svg></a>`, false},
	} {
		explainedState(t, sample.name, "a11y-svg-image-missing-name", "/app/page.html", template.DialectHTML,
			map[string]string{"/app/page.html": sample.markup}, sample.explained)
	}
}

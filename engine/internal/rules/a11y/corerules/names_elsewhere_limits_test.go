package corerules_test

import (
	"strings"
	"testing"
)

// Projects that look like the ones of names_elsewhere_test.go, where the name or the hiding is not proven.

func TestSvelteFieldsWithUnprovenCallersStayReported(t *testing.T) {
	const field = `<script>export let value;</script><input type="color" bind:value />`
	const caller = `<script>import ColorPicker from './ColorPicker.svelte';</script><label>Text <ColorPicker /></label>`
	const manifest = `{"name":"app"}`
	base := map[string]string{"/p/package.json": manifest, "/p/src/ColorPicker.svelte": field, "/p/src/Options.svelte": caller}
	expectContext(t, base, "/p/src/ColorPicker.svelte", callerLabelRule, true)
	for name, changed := range map[string]map[string]string{
		"repeated in one label":     {"/p/src/Options.svelte": strings.Replace(caller, "<ColorPicker />", `{#each colors as color}<ColorPicker />{/each}`, 1)},
		"after another component":   {"/p/src/Options.svelte": strings.Replace(caller, "<ColorPicker />", `<Toggle /><ColorPicker />`, 1)},
		"twice in one label":        {"/p/src/Options.svelte": strings.Replace(caller, "<ColorPicker />", `<ColorPicker /><ColorPicker />`, 1)},
		"only a state as text":      {"/p/src/Options.svelte": strings.Replace(caller, "Text ", `{invalid && 'Invalid'}`, 1)},
		"only an icon":              {"/p/src/Options.svelte": strings.Replace(caller, "Text ", `{labelIcon}`, 1)},
		"namesake elsewhere":        {"/p/src/theme/ColorPicker.svelte": `<p>theme</p>`},
		"namesake of a library":     {"/p/src/Options.svelte": strings.Replace(caller, "import ColorPicker from './ColorPicker.svelte'", "import { ColorPicker } from 'color-kit'", 1)},
		"used by an Astro page":     {"/p/src/pages/index.astro": `<ColorPicker client:load />`},
		"library of a workspace":    {"/p/package.json": `{"name":"@app/ui","private":true,"exports":{"./*":"./src/*"}}`},
		"entry of a nested package": {"/package.json": `{"name":"root"}`, "/p/package.json": `{"name":"@app/ui","private":true,"main":"src/index.js"}`},
		"made for other projects":   {"/p/package.json": `{"name":"ui","peerDependencies":{"svelte":"^4"}}`},
		"slot before the field":     {"/p/src/ColorPicker.svelte": `<slot name="before" />` + field},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{}
			for path, source := range base {
				files[path] = source
			}
			for path, source := range changed {
				files[path] = source
			}
			expectContext(t, files, "/p/src/ColorPicker.svelte", callerLabelRule, false)
		})
	}
}

func TestVueFieldsWithUnprovenCallersStayReported(t *testing.T) {
	const field = `<template><div><input type="color"></div></template>`
	const caller = `<template><label>Text <color-picker /></label></template><script>import ColorPicker from './ColorPicker.vue'; export default { components: { ColorPicker } }</script>`
	for name, sample := range map[string]struct {
		field, caller string
		contextual    bool
	}{
		"every use labelled":      {field, caller, true},
		"registered by its tag":   {field, strings.Replace(caller, "{ ColorPicker }", "{ 'color-picker': ColorPicker }", 1), true},
		"registered as another":   {field, strings.Replace(caller, "{ ColorPicker }", "{ ColorPicker, Swatch: ColorPicker }", 1) + `<!-- --><template><Swatch /></template>`, false},
		"repeated in one label":   {field, strings.Replace(caller, "<color-picker />", `<color-picker v-for="color in colors" :key="color" />`, 1), false},
		"after a component's tag": {strings.Replace(field, "<input", `<base-button /><input`, 1), caller, false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/package.json": `{"name":"app"}`, "/p/src/ColorPicker.vue": sample.field, "/p/src/Options.vue": sample.caller},
				"/p/src/ColorPicker.vue", callerLabelRule, sample.contextual)
		})
	}
}

func TestJSXFieldsWithUnprovenCallersStayReported(t *testing.T) {
	const field = `export function HostInput({ value }) { const open = () => { return 1; }; return <div><input value={value} /></div>; }`
	const caller = `import { HostInput } from './host-input'; export const Form = () => <label><Trans>Address</Trans><HostInput /></label>;`
	for name, sample := range map[string]struct {
		field, caller string
		contextual    bool
	}{
		"every use labelled":     {field, caller, true},
		"arrow component":        {`export const HostInput = ({ value }) => (<input value={value} />);`, caller, true},
		"imported under another": {field, caller + `import { HostInput as Bare } from './host-input'; export const Other = () => <Bare />;`, false},
		"default export":         {strings.Replace(field, "export function", "export default function", 1), caller + `import Bare from './host-input'; export const Other = () => <Bare />;`, false},
		"default export below":   {strings.Replace(field, "export function", "function", 1) + ` export default HostInput;`, caller + `import Bare from './host-input'; export const Other = () => <Bare />;`, false},
		"rows with a body":       {`export function HostInput({ rows }) { return <div>{rows.map((row) => { return <input value={row} />; })}</div>; }`, caller, false},
		"rendered by a helper":   {`export function HostInput({ value }) { const field = () => { return <input value={value} />; }; return <div><button>x</button>{field()}</div>; }`, caller, false},
		"held by a name":         {`export function HostInput({ value }) { const field = <input value={value} />; return <div><button>x</button>{field}</div>; }`, caller, false},
		"held after a return":    {`export function HostInput({ value }) { if (!value) { return null; } const field = <input value={value} />; return <div><button>x</button>{field}</div>; }`, caller, false},
		"component comes first":  {strings.Replace(field, "<div><input", `<div><Toggle /><input`, 1), caller, false},
		"children come first":    {strings.Replace(field, "<div><input", `<div>{children}<input`, 1), caller, false},
		"repeated in one label":  {field, strings.Replace(caller, "<HostInput />", `{hosts.map((host) => <HostInput key={host} />)}`, 1), false},
		"namesake of a library":  {field, strings.Replace(caller, "'./host-input'", "'host-kit'", 1), false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/package.json": `{"name":"app"}`, "/p/src/host-input.tsx": sample.field, "/p/src/form.jsx": sample.caller},
				"/p/src/host-input.tsx", callerLabelRule, sample.contextual)
		})
	}
}

func TestStylesForPrintDoNotHideAControl(t *testing.T) {
	expectContext(t, map[string]string{"/p/Slider.svelte": `<input type="number" /><style media="print">input { display: none; }</style>`},
		"/p/Slider.svelte", callerLabelRule, false)
}

func TestImagesThatOtherCodeMayDisplayStayReported(t *testing.T) {
	const rule = "a11y-img-missing-alt"
	for name, body := range map[string]string{
		"shown by a directive":      `<img src="a.png" x-show="open" style="display: none">`,
		"bound style":               `<img src="a.png" :style="look" style="display: none">`,
		"faded in":                  `<img src="a.png" id="a" style="display: none"><script>$("#a").fadeTo(200, 1);</script>`,
		"style assigned at once":    `<img src="a.png" id="a" style="display: none"><script>Object.assign(a.style, { display: "block" });</script>`,
		"style held by a name":      `<img src="a.png" id="a" style="display: none"><script>const look = a.style; look.display = "block";</script>`,
		"library that was not read": `<div id="show"><img src="a.png" style="display: none"></div><script src="https://cdnjs.cloudflare.com/ajax/libs/jquery.cycle/3.0.3/jquery.cycle.all.min.js"></script><script>$("#show").cycle();</script>`,
		"display class":             `<img src="a.png" class="d-md-block" style="display: none">`,
		"dialog around it":          `<div id="help" style="display: none"><img src="a.png"></div><script>$("#help").dialog();</script>`,
		"copied from a template":    `<div id="card" style="display: none"><img src="a.png"></div><script>list.innerHTML = card.innerHTML;</script>`,
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/page.html": `<!DOCTYPE html><html lang="en"><head><title>a</title><style>p { margin: 0 }</style></head><body>` + body + `</body></html>`}, "/p/page.html", rule, false)
		})
	}
}

func TestJqueryNamesThatAreNotProvenStayReported(t *testing.T) {
	const lang = `App.translate = function () { $('#redo').attr('title', MSG['redo']); };`
	const app = `App.init = function () { App.translate(); };`
	const button, scripts = `<button id="redo"></button>`, `<script src="lang.js"></script><script src="app.js"></script>`
	for name, sample := range map[string]struct {
		onload, body, lang, app string
		contextual              bool
	}{
		"called on load":             {"App.init()", button + scripts, lang, app, true},
		"after another call":         {"setUp(); App.init();", button + scripts, lang, app, true},
		"condition in the handler":   {"if (wide) App.init()", button + scripts, lang, app, false},
		"runs before the button":     {"", scripts + button, `$('#redo').attr('title', 'Redo');`, ``, false},
		"ready before the button":    {"", scripts + button, `$(document).ready(function () { $('#redo').attr('title', 'Redo'); });`, ``, true},
		"load of a picture":          {"", button + scripts, `picture.addEventListener('load', function () { $('#redo').attr('title', 'Redo'); });`, ``, false},
		"ready player":               {"", button + scripts, `player.ready(function () { $('#redo').attr('title', 'Redo'); });`, ``, false},
		"load of the window":         {"", button + scripts, `window.addEventListener('load', function () { $('#redo').attr('title', 'Redo'); });`, ``, true},
		"namesake in another script": {"init()", button + scripts, `(function () { function init() { $('#redo').attr('title', 'Redo'); } button.onclick = init; })();`, `function init() {}`, false},
		"title taken away":           {"App.init()", button + scripts, lang, app + `$('#redo').removeAttr('title');`, false},
		"title emptied":              {"App.init()", button + scripts, lang, app + `$('#redo').attr('title', '');`, false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{
				"/p/index.html": `<!DOCTYPE html><html lang="en"><head><title>a</title></head><body onload="` + sample.onload + `">` + sample.body + `</body></html>`,
				"/p/lang.js":    sample.lang, "/p/app.js": sample.app,
			}, "/p/index.html", "a11y-button-missing-name", sample.contextual)
		})
	}
}

func TestTextHelpersThatWriteElsewhereStayReported(t *testing.T) {
	const page = `<!DOCTYPE html><html lang="en"><head><title>a</title></head><body><button id="buy"></button><script src="shop.js"></script></body></html>`
	for name, helper := range map[string]string{
		"element replaced":     `const setText = (element, text) => { element = element.nextElementSibling; element.textContent = text };`,
		"namesake that writes": `const setText = (element, text) => { log(text) }; function other() { const setText = (element, text) => { element.textContent = text }; setText(footer, 'x') } other();`,
		"called on a click":    `const setText = (element, text) => { element.textContent = text }; document.body.addEventListener('click', () => setText(document.getElementById('buy'), 'Buy'));`,
	} {
		t.Run(name, func(t *testing.T) {
			script := helper + "\nconst buy = document.getElementById('buy');"
			if name != "called on a click" {
				script += " setText(buy, 'Buy');"
			}
			expectContext(t, map[string]string{"/p/index.html": page, "/p/shop.js": script}, "/p/index.html", "a11y-button-missing-name", false)
		})
	}
}

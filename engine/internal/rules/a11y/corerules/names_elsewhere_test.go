package corerules_test

import (
	"strings"
	"testing"
)

const callerLabelRule = "a11y-missing-form-label"

func TestFieldsLabelledByEveryCallerAreContext(t *testing.T) {
	const manifest = `{"name":"app"}`
	const field = `<script>export let value;</script><input type="color" bind:value />`
	const caller = `<script>import ColorPicker from './ColorPicker.svelte';</script>
<label><ColorPicker bind:value={background} /> {$_('background')}</label>
<label><span>Text</span><ColorPicker bind:value={foreground} /></label>`
	for name, sample := range map[string]struct {
		field, caller, manifest string
		contextual              bool
	}{
		"every use labelled":    {field, caller, manifest, true},
		"one bare use":          {field, caller + `<ColorPicker />`, manifest, false},
		"label without text":    {field, `<script>import ColorPicker from './ColorPicker.svelte';</script><label><ColorPicker /></label>`, manifest, false},
		"label for another":     {field, strings.Replace(caller, "<label>", `<label for="other">`, 1), manifest, false},
		"another control first": {field, strings.Replace(caller, "<label><ColorPicker", `<label><input><ColorPicker`, 1), manifest, false},
		"rendered dynamically":  {field, caller + `<svelte:component this={ColorPicker} />`, manifest, false},
		"never used":            {field, `<p>none</p>`, manifest, false},
		"field comes second":    {`<input aria-label="first">` + field, caller, manifest, false},
		"field in a loop":       {`<script>export let value;</script>{#each list as item}<input bind:value={item}>{/each}`, caller, manifest, false},
		"open export map":       {field, caller, `{"name":"kit","exports":{"./*":"./src/*"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{
				"/p/package.json":           sample.manifest,
				"/p/src/ColorPicker.svelte": sample.field,
				"/p/src/Options.svelte":     sample.caller,
			}, "/p/src/ColorPicker.svelte", callerLabelRule, sample.contextual)
		})
	}
}

func TestLocalJSXFieldLabelledByEveryCallerIsContext(t *testing.T) {
	const source = `function GroupPicker({ creating, value }) {
  if (creating) {
    return <div><input value={value} placeholder="name" /><button type="button" title="back" /></div>;
  }
  return null;
}
export function Form() {
  return <form><label><span>{t("Folder")}</span><GroupPicker /></label></form>;
}
`
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"every use labelled":   {source, true},
		"alternative in label": {strings.Replace(source, "<GroupPicker />", `{edit ? <GroupPicker /> : <input readOnly aria-label="x" />}`, 1), true},
		"one bare use":         {source + "export const Other = () => <GroupPicker />;\n", false},
		"passed as a value":    {source + "export const registry = { picker: GroupPicker };\n", false},
		"repeated in callback": {strings.Replace(source, `<div><input value={value} placeholder="name" />`, `<div>{list.map((item) => <input key={item} />)}`, 1), false},
		"exported, no package": {strings.Replace(source, "function GroupPicker", "export function GroupPicker", 1), false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/app.tsx": sample.source}, "/p/app.tsx", callerLabelRule, sample.contextual)
		})
	}
}

func TestControlsNotDisplayedByTheirOwnStylesAreContext(t *testing.T) {
	const field = `<input type="number" value={value} /><div class="thumb"></div>`
	const hidden = `<style>input { display: none; }</style>`
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"hidden by tag":       {field + hidden, true},
		"shown in one state":  {field + `<style>input { display: none; } .open input { display: block; }</style>`, false},
		"hidden in one place": {field + `<style>.compact input { display: none; }</style>`, false},
		"script shows it":     {`<script>node.style.display = "block";</script>` + field + hidden, false},
		"handed to code":      {`<input type="number" bind:this={node} />` + hidden, false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/Slider.svelte": sample.source}, "/p/Slider.svelte", callerLabelRule, sample.contextual)
		})
	}
}

func TestElementsWithInlineDisplayNoneAreContext(t *testing.T) {
	const rule = "a11y-img-missing-alt"
	page := func(body string) string {
		return `<!DOCTYPE html><html lang="en"><head><title>a</title><style>p { margin: 0 }</style></head><body>` + body + `</body></html>`
	}
	const image = `<img src="sprite.png" id="sprite" style="display:none;">`
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"never shown":         {page(image + `<script>draw(sprite);</script>`), true},
		"script text braces":  {page(image + "<script>draw(sprite, \"${size}px\");</script>"), true},
		"hidden ancestor":     {page(`<div style="display: none"><img src="a.png"></div>`), false},
		"script shows it":     {page(image + `<script>sprite.style.display = "block";</script>`), false},
		"animated in":         {page(image + `<script>$("#sprite").fadeIn();</script>`), false},
		"fragment of a page":  {`<style>p { margin: 0 }</style><div style="display:none"><img src="a.png"></div>`, false},
		"other display value": {page(`<img src="a.png" style="display:block">`), false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/page.html": sample.source}, "/p/page.html", rule, sample.contextual)
		})
	}
}

func TestCheckedStateBoundByKnockoutIsContext(t *testing.T) {
	const rule = "a11y-aria-role-missing-checked"
	expectContext(t, map[string]string{"/p/login.html": `<span role="switch" tabindex="0" data-bind="attr: {'aria-checked': shown}"></span>`},
		"/p/login.html", rule, true)
	expectContext(t, map[string]string{"/p/login.html": `<span role="switch" tabindex="0" data-bind="css: {'aria-checked': shown}"></span>`},
		"/p/login.html", rule, false)
}

func TestControlsNamedByJqueryAsThePageLoadsAreContext(t *testing.T) {
	const page = `<!DOCTYPE html><html lang="en"><head><title>a</title></head><body onload="App.init()"><button id="redo"></button><script src="lang.js"></script><script src="app.js"></script></body></html>`
	const lang = `App.translate = function () { $('#redo').attr('title', MSG['redo']); };`
	const app = `App.init = function () { App.setUp(); App.translate(); };`
	for name, sample := range map[string]struct {
		lang, app  string
		contextual bool
	}{
		"called on load":      {lang, app, true},
		"at once":             {`$('#redo').attr('title', 'Redo');`, ``, true},
		"when ready":          {`$(function () { $('#redo').attr('aria-label', 'Redo'); });`, ``, true},
		"called on a click":   {lang, `$('#redo').click(function () { App.translate(); });`, false},
		"called in one state": {lang, `App.init = function () { if (App.wide) { App.translate(); } };`, false},
		"never called":        {lang, `App.init = function () {};`, false},
		"empty title":         {`App.translate = function () { $('#redo').attr('title', ''); };`, app, false},
		"another element":     {`App.translate = function () { $('#undo').attr('title', 'Undo'); };`, app, false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/index.html": page, "/p/lang.js": sample.lang, "/p/app.js": sample.app},
				"/p/index.html", "a11y-button-missing-name", sample.contextual)
		})
	}
}

func TestButtonsHandedToATextHelperAreContext(t *testing.T) {
	const page = `<!DOCTYPE html><html lang="en"><head><title>a</title></head><body><button id="buy"></button><script src="shop.js"></script></body></html>`
	const helper = `const setText = (element, text) => { element.textContent = text };
function update() { const buy = document.getElementById('buy'); setText(buy, label()) }
update();`
	for name, sample := range map[string]struct {
		script     string
		contextual bool
	}{
		"written through the helper": {helper, true},
		"empty text":                 {strings.Replace(helper, "setText(buy, label())", "setText(buy, '')", 1), false},
		"another element":            {strings.Replace(helper, "getElementById('buy')", "getElementById('sell')", 1) + "// buy", false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{"/p/index.html": page, "/p/shop.js": sample.script},
				"/p/index.html", "a11y-button-missing-name", sample.contextual)
		})
	}
}

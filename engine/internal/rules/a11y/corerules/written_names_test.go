package corerules_test

import "testing"

const buttonRule = "a11y-button-missing-name"

func buttonPage(body string) string {
	return `<!doctype html><html lang="en"><body>` + body + `</body></html>`
}

func TestButtonNamedByATranslationDirective(t *testing.T) {
	const page = "/p/src/app/modal.component.html"
	example := func(name, markup, dependency string, contextual bool) projectExample {
		return projectExample{name, page, buttonRule, map[string]string{
			page: markup, "/p/package.json": `{"dependencies":{"` + dependency + `":"1"}}`,
		}, contextual}
	}
	checkProjects(t, []projectExample{
		example("transloco", `<button transloco="modal.save"></button>`, "@jsverse/transloco", true),
		example("bound key", `<button [transloco]="key"></button>`, "@ngneat/transloco", true),
		example("the library is not installed", `<button transloco="modal.save"></button>`, "rxjs", false),
		example("empty key", `<button transloco=""></button>`, "@jsverse/transloco", false),
	})
}

func TestButtonNamedByALoopOverItsKeyAttribute(t *testing.T) {
	const page = "/p/static/settings.html"
	const button = `<button data-i="back"></button>`
	inline := func(name, script string, contextual bool) projectExample {
		return projectExample{name, page, buttonRule, map[string]string{page: buttonPage(button + `<script>` + script + `</script>`)}, contextual}
	}
	checkProjects(t, []projectExample{
		inline("inline loop", `document.querySelectorAll('[data-i]').forEach(el => { el.innerHTML = t(el.getAttribute('data-i')); });`, true),
		inline("dataset and a table", `for (const el of document.querySelectorAll("[data-i]")) el.textContent = labels[el.dataset.i];`, true),
		inline("another attribute is read", `document.querySelectorAll('[data-i]').forEach(el => { el.textContent = t(el.dataset.other); });`, false),
		inline("another element is written", `document.querySelectorAll('[data-i]').forEach(el => { status.textContent = t(el.dataset.i); });`, false),
		inline("only an icon", `document.querySelectorAll('[data-i]').forEach(el => { el.innerHTML = icon(el.dataset.i); });`, false),
		inline("only a click listener", `document.querySelectorAll('[data-i]').forEach(el => { el.onclick = () => open(el.dataset.i); });`, false),
		{"pairs listed in the value", "/p/pages/index.html", buttonRule, map[string]string{
			"/p/pages/index.html": buttonPage(`<button data-msg-attr="aria-label=save"></button><script type="module" src="page.js"></script>`),
			"/p/pages/page.js":    `import { apply } from "./common.js"; apply();`,
			"/p/pages/common.js": `export function apply() { document.querySelectorAll('[data-msg-attr]').forEach(element => {
  element.dataset.msgAttr.split(',').forEach(pair => { const [key, value] = pair.split('='); element.setAttribute(key, message(value)) }) }) }`,
		}, true},
		{"pairs that name nothing", "/p/pages/index.html", buttonRule, map[string]string{
			"/p/pages/index.html": buttonPage(`<button data-msg-attr="data-tip=save"></button><script src="page.js"></script>`),
			"/p/pages/page.js": `document.querySelectorAll('[data-msg-attr]').forEach(element => {
  element.dataset.msgAttr.split(',').forEach(pair => { const [key, value] = pair.split('='); element.setAttribute(key, message(value)) }) })`,
		}, false},
	})
}

func TestButtonNamedThroughAScriptShorthandOrSelector(t *testing.T) {
	const page, script = "/p/popup.html", "/p/popup.js"
	example := func(name, button, code string, contextual bool) projectExample {
		return projectExample{name, page, buttonRule, map[string]string{
			page: buttonPage(button + `<script src="popup.js"></script>`), script: code,
		}, contextual}
	}
	const byClass, byID = `<button class="open"></button>`, `<button id="close"></button>`
	const lookup = `const el = (id) => document.getElementById(id); `
	const handshake = `window.addEventListener('message', function connect(e) {
  if (e.source !== parent) return;
  window.removeEventListener('message', connect);
  const port = e.ports[0];
  function fit(height) { if (!height) return; }
  function labels() { el('close').ariaLabel = el('close').title = t('close'); }
  labels();
});`
	const setText = `function show(messages) { const setText = (selector, text) => { document.querySelector(selector).textContent = text }; setText('.open', messages.open) }`
	checkProjects(t, []projectExample{
		example("class selector", byClass, `document.querySelector(".open").textContent = t("open");`, true),
		example("class on two elements", byClass+`<b class="open"></b>`, `document.querySelector(".open").textContent = t("open");`, false),
		example("the only button", `<button></button>`, `document.querySelector("button").textContent = t("open");`, true),
		example("one of two buttons", `<button></button><button>Save</button>`, `document.querySelector("button").textContent = t("open");`, false),
		example("presence guard", byID, `const close = document.getElementById("close"); if (close) { close.textContent = t("close") }`, true),
		example("another guard", byID, `const close = document.getElementById("close"); if (failed) { close.textContent = t("close") }`, false),
		example("lookup shorthand", byID, lookup+`el('close').title = t('close');`, true),
		example("message handshake", byID, lookup+handshake, true),
		example("any other message", byID, lookup+`window.addEventListener('message', () => { el('close').title = t('close') });`, false),
		example("helper called by a native host", byClass, setText+` webkit.messageHandlers.controller.postMessage("ready");`, true),
		example("helper nobody calls", byClass, setText, false),
		{"built from src", page, buttonRule, map[string]string{
			page: buttonPage(byID + `<script defer src="popup.js"></script>`), "/p/package.json": `{}`,
			"/p/src/popup.js": `document.getElementById("close").title = t("close");`,
		}, true},
		{"electron preload", "/p/app/pages/version.html", buttonRule, map[string]string{
			"/p/app/pages/version.html": buttonPage(`<button></button>`), "/p/package.json": `{"devDependencies":{"electron":"1"}}`,
			"/p/app/preload/version.js": `window.addEventListener("DOMContentLoaded", async () => { const button = document.querySelector("button"); if (button) { button.textContent = await translate("check") } })`,
		}, true},
		{"a preload of another page", "/p/app/pages/version.html", buttonRule, map[string]string{
			"/p/app/pages/version.html": buttonPage(`<button></button>`), "/p/package.json": `{"devDependencies":{"electron":"1"}}`,
			"/p/app/preload/other.js": `document.querySelector("button").textContent = "Check";`,
		}, false},
	})
}

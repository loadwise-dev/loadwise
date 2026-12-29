package corerules_test

import "testing"

func TestNameWrittenIntoEveryElementOfASelection(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	example := func(name, button, code string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><body>` + button + `<script src="popup.js"></script></body></html>`
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	const toggle = `<button class="auto" toggleid="4" format="x"></button>`
	const loop = `export function paint() { for (const toggle of document.querySelectorAll('.auto[toggleid]')) { `
	checkProjects(t, []projectExample{
		example("every branch writes", toggle, loop+`if (on) { toggle.textContent = t("on") } else { toggle.textContent = t("off") } } }`, true),
		example("data attribute", `<button data-label="import"></button>`,
			`for (const element of document.querySelectorAll("[data-label]")) element.textContent = text(element.dataset.label);`, true),
		example("forEach", toggle, `document.querySelectorAll(".auto").forEach((button) => { button.title = "Auto" });`, true),
		example("only one branch writes", toggle, loop+`if (on) { toggle.textContent = "On" } } }`, false),
		example("filtered", toggle, loop+`if (!toggle.id) continue; toggle.textContent = "On" } }`, false),
		example("other elements", toggle, `document.querySelectorAll(".manual").forEach((button) => { button.title = "Manual" });`, false),
		example("cleared", toggle, `document.querySelectorAll(".auto").forEach((button) => { button.textContent = "" });`, false),
		example("passing state", toggle, `document.querySelectorAll(".auto").forEach((button) => { button.textContent = "Loading…" });`, false),
		example("after a click", toggle, `addEventListener("click", () => document.querySelectorAll(".auto").forEach((button) => { button.title = "Auto" }));`, false),
		example("indexed loop", toggle, `const buttons = document.querySelectorAll(".auto"); for (let i = 0; i < buttons.length; i++) { buttons[i].textContent = "Auto" }`, true),
		example("callback inside indexed loop", toggle, `const buttons = document.querySelectorAll(".auto"); for (let i = 0; i < buttons.length; i++) { setTimeout(() => { buttons[i].textContent = "Auto" }, 0) }`, false),
	})
}

func TestNameWrittenByTheSourceOfABundle(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page = "/p/index.html"
	const markup = `<!doctype html><html lang="en"><body><button id="buy"></button><script src="./dist/out.js" defer></script></body></html>`
	const build = `build({ entryPoints: ['src/main.ts'], bundle: true, outfile: './dist/out.js' })`
	const dom = `export const byId = (id: string) => { return document.getElementById(id)! }`
	const main = `import { paint } from './visuals'; paint()`
	const helper = `import { byId } from './dom'
const write = (elementId: string, text: string) => { const element = byId(elementId); element.textContent = text }
export const paint = () => { if (open) write('buy', t('buy')) }`
	example := func(name, builder, visuals string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, "/p/package.json": "{}", "/p/scripts/build.mjs": builder,
			"/p/src/main.ts": main, "/p/src/dom.ts": dom, "/p/src/visuals.ts": visuals}, contextual}
	}
	checkProjects(t, []projectExample{
		example("helper that receives the id", build, helper, true),
		example("direct write", build, `import { byId } from './dom'; export const paint = () => { byId('buy').textContent = t('buy') }`, true),
		example("another id", build, `import { byId } from './dom'; export const paint = () => { byId('sell').textContent = t('sell') }`, false),
		example("no build names the output", `build({ entryPoints: ['src/main.ts'], outfile: './dist/other.js' })`, helper, false),
	})
}

func TestNameWrittenIntoThePageABuildInlines(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page = "/p/review.html"
	const script = `for (const element of document.querySelectorAll("[data-label]")) element.textContent = text(element.dataset.label);`
	example := func(name, inline string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><body><button data-label="import"></button><script>` + inline + `</script></body></html>`
		return projectExample{name, page, rule, map[string]string{page: markup, "/p/review.js": script}, contextual}
	}
	checkProjects(t, []projectExample{
		example("placeholder for the script", "/* REVIEW_JS */", true),
		example("inline code of its own", "start()", false),
	})
}

func TestLabelOfAnIdKeptInATable(t *testing.T) {
	const rule = "a11y-missing-form-label"
	const page = "/p/popup.html"
	const markup = `<!doctype html><html lang="en"><body><label for="engine">Engine</label><select id="engine"></select><input type="text" id="translateHost" placeholder="Host"><script src="services.js"></script><script src="popup.js"></script></body></html>`
	const decorate = `const el = (id) => document.getElementById(id);
function decorate(service) { const input = el(service.customKey); if (input) input.setAttribute("aria-label", service.name + " host") }
decorate(SERVICES.translate);`
	example := func(name, table string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, "/p/services.js": table, "/p/popup.js": decorate}, contextual}
	}
	checkProjects(t, []projectExample{
		example("property that the lookup reads", `window.SERVICES = {translate: {name: "Translate", customKey: "translateHost"}};`, true),
		example("another property", `window.SERVICES = {translate: {name: "Translate", statKey: "translateHost"}};`, false),
	})
}

func TestNameWrittenInACallbackOfTheHost(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page = "/p/photo.html"
	const markup = `<!doctype html><html lang="en"><body><button class="close"></button><script src="photo.js"></script></body></html>`
	const electron = `{"devDependencies":{"electron":"1"}}`
	const opening = `const view = window.photoView; const button = document.querySelector('.close');
view.onShow(data => { if (!data.items.length) { return; } `
	example := func(name, manifest, write string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, "/p/photo.js": opening + write + ` });`, "/p/package.json": manifest}, contextual}
	}
	checkProjects(t, []projectExample{
		example("text with a fallback", electron, `button.textContent = data.close || 'Close';`, true),
		example("label the host hands over", electron, `button.setAttribute('aria-label', data.close || '');`, true),
		example("empty value of its own", electron, `button.setAttribute('aria-label', label || '');`, false),
		example("no desktop host", "{}", `button.textContent = data.close || 'Close';`, false),
	})
}

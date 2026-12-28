package corerules_test

import "testing"

func TestLabelWrittenByAFunctionThePageScriptImports(t *testing.T) {
	const rule = "a11y-missing-form-label"
	const page, script, shared = "/p/panel.html", "/p/panel.js", "/p/shared.js"
	const markup = `<!doctype html><html lang="en"><body><select data-label="destination"></select><script type="module" src="panel.js"></script></body></html>`
	const labeller = `export function labelPage(lang) {
  for (const el of document.querySelectorAll('[data-label]')) {
    const label = translate(lang, el.dataset.label);
    el.setAttribute('aria-label', label);
  }
}`
	const imported = `import { labelPage } from './shared.js';
`
	example := func(name, code, module string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code, shared: module}, contextual}
	}
	const refresh = `let revision = 0;
async function refresh() {
  const current = ++revision;
  const prefs = await load();
  if (current !== revision) return;
  labelPage(prefs.lang);
}
void refresh();`
	checkProjects(t, []projectExample{
		example("called at the top level", imported+`labelPage("en");`, labeller, true),
		example("called by a load that a newer load replaces", imported+refresh, labeller, true),
		example("imported under another name", `import { labelPage as label } from './shared';
label("en");`, labeller, true),
		example("never called", imported, labeller, false),
		example("called only after a click", imported+`document.body.onclick = () => labelPage("en");`, labeller, false),
		example("called under a condition", imported+`if (translated) labelPage("en");`, labeller, false),
		example("called after an early exit", imported+`function start() { if (!user) return; labelPage("en") } start();`, labeller, false),
		example("another function of the module", `import { other } from './shared.js';
other();`, labeller+`
export function other() {}`, false),
		example("the loop runs only under a condition", imported+`labelPage("en");`, `export function labelPage(lang) {
  if (lang === 'en') return;
  for (const el of document.querySelectorAll('[data-label]')) el.setAttribute('aria-label', translate(lang, el.dataset.label));
}`, false),
	})
}

func TestImportedLabelLoopMustReachTheControl(t *testing.T) {
	const rule = "a11y-missing-form-label"
	const page, script, shared = "/p/panel.html", "/p/panel.js", "/p/shared.js"
	const field = `<select data-label="destination"></select>`
	const atEnd = `<html lang="en"><body>` + field + `<script type="module" src="panel.js"></script></body></html>`
	const inHead = `<html lang="en"><head><script src="panel.js"></script></head><body>` + field + `</body></html>`
	const write = `el.setAttribute('aria-label', translate(lang, el.dataset.label))`
	const loop = `for (const el of document.querySelectorAll('[data-label]')) ` + write + `;`
	const imported = `import { labelPage } from './shared.js';
`
	const callNow = imported + `labelPage("en");`
	const cancellable = imported + `let revision = 0;
async function refresh() {
  const current = ++revision;
  await load();
  if (current !== revision) return;
  labelPage("en");
}
void refresh();
`
	example := func(name, markup, code, body string, contextual bool) projectExample {
		module := `export function labelPage(lang, root) {
` + body + `
}`
		return projectExample{name, page, rule, map[string]string{page: markup, script: code, shared: module}, contextual}
	}
	checkProjects(t, []projectExample{
		example("callback loop", atEnd, callNow, `document.querySelectorAll('[data-label]').forEach((el) => { `+write+` });`, true),
		example("collection in a variable", atEnd, callNow, `const all = document.querySelectorAll('[data-label]'); all.forEach((el) => { `+write+` });`, true),
		example("loop under a condition", atEnd, callNow, `if (lang !== 'en') { `+loop+` }`, false),
		example("collection in a variable, loop under a condition", atEnd, callNow, `const all = document.querySelectorAll('[data-label]'); if (lang !== 'en') all.forEach((el) => { `+write+` });`, false),
		example("loop after a return", atEnd, callNow, `if (lang === 'en') return; `+loop, false),
		example("loop waits for a click", atEnd, callNow, `document.body.onclick = () => { `+loop+` };`, false),
		example("loop in a function nobody calls", atEnd, callNow, `const apply = () => { `+loop+` };`, false),
		example("loop below one element", atEnd, callNow, `for (const el of root.querySelectorAll('[data-label]')) `+write+`;`, false),
		example("loop over another attribute", atEnd, callNow, `for (const el of document.querySelectorAll('[data-hint]')) el.setAttribute('aria-label', translate(lang, el.dataset.hint));`, false),
		example("script runs above the field", inHead, callNow, loop, false),
		example("script above the field waits for the page", inHead, imported+`document.addEventListener('DOMContentLoaded', () => labelPage("en"));`, loop, true),
		example("page never loads the script", `<html lang="en"><body>`+field+`</body></html>`, callNow, loop, false),
		example("default of a parameter", atEnd, imported+`function start(done = labelPage("en")) {} start(1);`, loop, false),
		example("shadowed import", atEnd, imported+`function start(labelPage) { labelPage("en") } start(other);`, loop, false),
		example("newer run", atEnd, cancellable, loop, true),
		example("counter also raised to cancel", atEnd, cancellable+`function cancel() { revision++ } cancel();`, loop, false),
	})
}

// The page's button question leaves its label behind in the shared reading of the script.
func TestImportedLabelLoopIgnoresTheLabelOfAnotherQuestion(t *testing.T) {
	const page = "/p/panel.html"
	expectContext(t, map[string]string{
		page: `<html lang="en"><body><button id="go"></button><select data-label="destination"></select><script type="module" src="panel.js"></script></body></html>`,
		"/p/panel.js": `import { labelPage } from './shared.js';
function start() { labelPage("en"); }
if (app.labels) start();
document.getElementById("go").textContent = app.labels.go;`,
		"/p/shared.js": `export function labelPage(lang) {
  for (const el of document.querySelectorAll('[data-label]')) el.setAttribute('aria-label', translate(lang, el.dataset.label));
}`,
	}, page, "a11y-missing-form-label", false)
}

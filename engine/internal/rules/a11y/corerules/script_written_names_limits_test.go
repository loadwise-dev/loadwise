package corerules_test

import "testing"

func bundledPage(name, button, module string, contextual bool) projectExample {
	const page = "/p/index.html"
	return projectExample{name, page, "a11y-button-missing-name", map[string]string{
		page:                   `<!doctype html><html lang="en"><body>` + button + `<script src="./dist/out.js" defer></script></body></html>`,
		"/p/package.json":      "{}",
		"/p/scripts/build.mjs": `build({ entryPoints: ['src/main.ts'], bundle: true, outfile: './dist/out.js' })`,
		"/p/src/main.ts":       module,
	}, contextual}
}

func TestBundleWriteThatNamesNothing(t *testing.T) {
	const copyButton = `<button id="copy"></button>`
	const byID = `const byId = (id: string) => document.getElementById(id)!; `
	checkProjects(t, []projectExample{
		bundledPage("called function", copyButton, byID+`function paint() { byId('copy').textContent = 'Copy' } paint()`, true),
		bundledPage("called function named like a listener", copyButton, byID+`function on() { byId('copy').textContent = 'Copy' } on()`, true),
		bundledPage("function nobody calls", copyButton, byID+`function paint() { byId('copy').textContent = 'Copy' }`, false),
		bundledPage("function only a click starts", copyButton, byID+`function paint() { byId('copy').textContent = 'Undo' } byId('copy').addEventListener('click', paint)`, false),
		bundledPage("function a click and the page start", copyButton, byID+`function paint() { byId('copy').textContent = 'Undo' } paint(); byId('copy').addEventListener('click', paint)`, true),
		bundledPage("restores its own text", copyButton, byID+`function flash() { const copy = byId('copy'); const before = copy.textContent; copy.textContent = 'Copied!'; setTimeout(() => { copy.textContent = before }, 900) } flash()`, false),
		bundledPage("parameter that only gets passing states", copyButton, byID+`function show(state: string) { byId('copy').textContent = state } show('Loading...'); show('')`, false),
		bundledPage("parameter that gets a name", copyButton, byID+`function show(state: string) { byId('copy').textContent = state } show(''); show('Copy')`, true),
		bundledPage("title that explains one state", copyButton, byID+`function check() { if (!valid) { byId('copy').title = 'Fill in all fields first' } } check()`, false),
		bundledPage("title behind a question for the element", copyButton, byID+`function check() { const copy = byId('copy'); if (copy) { copy.title = 'Copy' } } check()`, true),
		bundledPage("title in both states", copyButton, byID+`function check() { const copy = byId('copy'); if (open) { copy.title = 'Close' } else { copy.title = 'Open' } } check()`, true),
		bundledPage("emptied variable", copyButton, byID+`function show() { let label; label = ''; byId('copy').textContent = label } show()`, false),
		bundledPage("destructured parameter of the same name", copyButton, byID+`const copy = byId('copy'); function paint({ copy }) { copy.textContent = 'Row' } paint(row); copy.focus()`, false),
		bundledPage("lookup that returns another element", copyButton, `function labelOf(id: string) { return document.getElementById(id)!.parentElement!.querySelector('span')! } function paint() { labelOf('copy').textContent = 'Copy' } paint()`, false),
		bundledPage("lookup that returns a relative of the element", copyButton, `function labelOf(id: string) { const field = document.getElementById(id)!; return field.closest('div')! } function paint() { labelOf('copy').textContent = 'Copy' } paint()`, false),
		bundledPage("lookup behind a cache", copyButton, `function find(id: string) { const known = cache[id]; if (known) { return known } const found = document.getElementById(id); if (!found) { throw new Error(id) } return found } function paint() { find('copy').textContent = 'Copy' } paint()`, true),
	})
}

func TestLoopThatNamesNothingNew(t *testing.T) {
	const page = "/p/popup.html"
	example := func(name, button, code string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><body>` + button + `<script src="popup.js"></script></body></html>`
		return projectExample{name, page, "a11y-button-missing-name", map[string]string{page: markup, "/p/popup.js": code}, contextual}
	}
	const plain = `<button class="tool"></button>`
	const second = `<span class="tool"></span>` + plain
	counted := func(step string, contextual bool) projectExample {
		return example("counted step "+step, second, `const tools = document.querySelectorAll('.tool'); for (let i = 0; i < tools.length; `+step+`) { tools[i].title = 'Crop'; }`, contextual)
	}
	checkProjects(t, []projectExample{
		example("title copied from the empty text", plain, `document.querySelectorAll('.tool').forEach(tool => { tool.title = tool.textContent.trim(); });`, false),
		example("label copied from the missing title", plain, `document.querySelectorAll('.tool').forEach(tool => { tool.setAttribute('aria-label', tool.title); });`, false),
		example("data the element lacks", plain, `document.querySelectorAll('.tool').forEach(tool => { tool.title = tool.dataset.tip; });`, false),
		example("data the element has", `<button class="tool" data-tip="Crop"></button>`, `document.querySelectorAll('.tool').forEach(tool => { tool.title = tool.dataset.tip; });`, true),
		example("attribute the element lacks", plain, `for (const tool of document.querySelectorAll('.tool')) { tool.title = tool.getAttribute('data-tip'); }`, false),
		example("selection reassigned", plain, `let tools = document.querySelectorAll('.tool'); tools = document.querySelectorAll('.other'); tools.forEach(tool => { tool.title = 'Crop'; });`, false),
		counted("i++", true),
		counted("++i", true),
		counted("i += 1", true),
		counted("i += 2", false),
		counted("i--", false),
		counted("j++", false),
		counted("", false),
		example("counted loop that skips the first", plain, `const tools = document.querySelectorAll('.tool'); for (let i = 1; i < tools.length; i++) { tools[i].title = 'Crop'; }`, false),
		example("first element in a counted loop", `<span class="tool"></span>`+plain, `const tools = document.querySelectorAll('.tool'); for (let i = 0; i < 3; i++) { tools[0].title = 'Crop'; }`, false),
		example("loop in a function nobody calls", plain, `function paint() { document.querySelectorAll('.tool').forEach(tool => { tool.title = 'Crop'; }); }`, false),
	})
}

func TestScriptThatIsNotTheBundleOfThePage(t *testing.T) {
	const page = "/p/index.html"
	const module = `document.querySelectorAll('.tool').forEach(tool => { tool.title = 'Crop'; });`
	example := func(name, address, build string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><body><button class="tool"></button><script src="` + address + `"></script></body></html>`
		return projectExample{name, page, "a11y-button-missing-name", map[string]string{page: markup, "/p/package.json": "{}", "/p/build.mjs": build, "/p/src/main.ts": module}, contextual}
	}
	const start = `build({ entryPoints: ['src/main.ts'], outfile: `
	checkProjects(t, []projectExample{
		example("same path", "dist/app.js", start+`'./dist/app.js' })`, true),
		example("only the file name", "app.js", start+`'dist/app.js' })`, true),
		example("longer name", "dist/app.js", start+`'dist/myapp.js' })`, false),
		example("another folder", "vendor/app.js", start+`'dist/app.js' })`, false),
		example("commented out", "dist/app.js", "// "+start+`'dist/app.js' })`, false),
	})
}

func TestPlaceholderThatIsOnlyAComment(t *testing.T) {
	const page = "/p/review.html"
	example := func(name, inline string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><body><button class="tool"></button><script>` + inline + `</script></body></html>`
		return projectExample{name, page, "a11y-button-missing-name", map[string]string{page: markup, "/p/review.js": `document.querySelectorAll('.tool').forEach(tool => { tool.title = 'Crop'; });`}, contextual}
	}
	checkProjects(t, []projectExample{
		example("placeholder", "/* INLINE_JS */", true),
		example("remark", "/* no script needed here */", false),
		example("remark in one word", "/* javascript */", false),
	})
}

func TestIdFromAnotherTable(t *testing.T) {
	const page = "/p/popup.html"
	const markup = `<!doctype html><html lang="en"><body><label for="engine">Engine</label><select id="engine"></select><input type="text" id="port" placeholder="Port"><script src="popup.js"></script></body></html>`
	const decorate = ` for (const field of labelled) { document.getElementById(field.inputId).setAttribute("aria-label", field.title); }`
	example := func(name, tables string, contextual bool) projectExample {
		return projectExample{name, page, "a11y-missing-form-label", map[string]string{page: markup, "/p/popup.js": tables + decorate}, contextual}
	}
	checkProjects(t, []projectExample{
		example("the only table", `const labelled = [{ inputId: "host", title: "Host" }, { inputId: "port", title: "Port" }];`, true),
		example("a second table with the property", `const labelled = [{ inputId: "host", title: "Host" }]; const plain = [{ inputId: "port" }];`, false),
	})
}

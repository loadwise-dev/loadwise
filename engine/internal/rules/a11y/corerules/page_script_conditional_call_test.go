package corerules_test

import "testing"

func TestPageScriptCallsThatMayBeSkipped(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const markup = `<!doctype html><html lang="en"><body><button id="save"></button><script src="popup.js"></script></body></html>`
	const lookup = `const save = document.querySelector("#save"); `
	example := func(name, code string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	checkProjects(t, []projectExample{
		example("conditional call", lookup+`function retry() { save.textContent = "Retry" } if (failed) retry();`, false),
		example("call after early return", lookup+`function show() { save.textContent = "Retry" } function init(){ if (!failed) return; show() } init();`, false),
		example("short circuit call", lookup+`function retry() { save.textContent = "Retry" } failed && retry();`, false),
		example("call in catch", lookup+`function retry() { save.textContent = "Retry" } try { start() } catch (error) { retry() }`, false),
		example("ready state idiom", lookup+`function init() { save.textContent = "Save" } if (document.readyState === "loading") { document.addEventListener("DOMContentLoaded", init) } else { init() }`, true),
		example("guard on the labels it writes", lookup+`function main() { save.textContent = app.labels.save } load().then(labels => { app.labels = labels; if (app.labels) main() });`, true),
		example("guard on something else", lookup+`function main() { save.textContent = app.labels.save } if (app.failed) main();`, false),
		example("returned call", lookup+`function init() { save.textContent = "Save" } function boot() { return init() } boot();`, true),
	})
}

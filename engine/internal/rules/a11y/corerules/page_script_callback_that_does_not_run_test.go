package corerules_test

import "testing"

func TestPageScriptCallbacksThatDoNotRunOnLoad(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const markup = `<!doctype html><html lang="en"><body><button id="save"></button><script src="popup.js"></script></body></html>`
	const lookup = `const save = document.querySelector("#save"); `
	example := func(name, code string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	checkProjects(t, []projectExample{
		example("rejection handler", lookup+`load().then(start, () => { save.textContent = "Retry" });`, false),
		example("file reader onload", lookup+`const reader = new FileReader(); reader.onload = () => { save.textContent = "Loaded" };`, false),
		example("load listener on a reader", lookup+`reader.addEventListener("load", () => { save.textContent = "Loaded" });`, false),
		example("window onload", lookup+`window.onload = () => { save.textContent = "Save" };`, true),
		example("body listener", lookup+`document.body.addEventListener("load", () => { save.textContent = "Save" });`, true),
	})
}

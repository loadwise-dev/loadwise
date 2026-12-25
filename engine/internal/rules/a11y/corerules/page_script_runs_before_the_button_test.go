package corerules_test

import "testing"

func TestPageScriptThatRunsBeforeTheButton(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const direct = `document.getElementById("save").textContent = "Save";`
	const ready = `document.addEventListener("DOMContentLoaded", () => { ` + direct + ` });`
	example := func(name, attributes, code string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><head><script src="popup.js"` + attributes + `></script></head><body><button id="save"></button></body></html>`
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	checkProjects(t, []projectExample{
		example("at once, above the button", "", direct, false),
		example("deferred", " defer", direct, true),
		example("once ready", "", ready, true),
	})
}

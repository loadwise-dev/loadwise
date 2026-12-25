package corerules_test

import "testing"

func TestPageScriptWritesToAnotherDocument(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const markup = `<!doctype html><html lang="en"><body><button id="save"></button><script src="popup.js"></script></body></html>`
	const lookup = `const save = document.querySelector("#save"); `
	example := func(name, code string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	checkProjects(t, []projectExample{
		example("parameter named document", lookup+`function paint(document) { document.getElementById("save").textContent = "Save" } paint(frame.contentDocument);`, false),
		example("variable named document", lookup+`const document = popup.document; document.getElementById("save").textContent = "Save";`, false),
	})
}

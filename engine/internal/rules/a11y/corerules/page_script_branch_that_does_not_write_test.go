package corerules_test

import "testing"

func TestPageScriptBranchThatDoesNotWrite(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const markup = `<!doctype html><html lang="en"><body><button id="save"></button><script src="popup.js"></script></body></html>`
	const lookup = `const save = document.querySelector("#save"); `
	example := func(name, code string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	checkProjects(t, []projectExample{
		example("handler in the other branch", lookup+`if (ok) { save.textContent = "Save" } else { save.onclick = () => { save.textContent = "x" } }`, false),
		example("condition in the other branch", lookup+`if (ok) { save.textContent = "Save" } else { if (other) save.title = "x" }`, false),
		example("nested branches all write", lookup+`if (ok) { save.textContent = "Save" } else { if (other) { save.title = "x" } else { save.title = "y" } }`, true),
	})
}

package corerules_test

import "testing"

func TestPageScriptWritesAValueThatMayBeEmpty(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const markup = `<!doctype html><html lang="en"><body><button id="save"></button><script src="popup.js"></script></body></html>`
	const lookup = `const save = document.querySelector("#save"); `
	example := func(name, code string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	checkProjects(t, []projectExample{
		example("empty variable", lookup+`let label = ""; save.textContent = label;`, false),
		example("empty and", lookup+`save.textContent = ready && "";`, false),
		example("filled variable", lookup+`const label = "Save"; save.textContent = label;`, true),
	})
}

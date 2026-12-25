package corerules_test

import "testing"

func TestPageScriptRemovesTheName(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const markup = `<!doctype html><html lang="en"><body><button id="save"></button><script src="popup.js"></script></body></html>`
	const lookup = `const save = document.querySelector("#save"); `
	example := func(name, code string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	checkProjects(t, []projectExample{
		example("replaced by icon markup", lookup+`save.textContent = "Save"; save.innerHTML = "<svg></svg>";`, false),
		example("title removed", lookup+`save.title = "Save"; save.removeAttribute("title");`, false),
		example("children replaced", lookup+`save.textContent = "Save"; save.replaceChildren(icon);`, false),
		example("icon beside a title", lookup+`save.title = "Save"; save.innerHTML = "<svg></svg>";`, true),
		example("markup with words", lookup+`save.textContent = "Save"; save.innerHTML = "<i></i> Save";`, true),
	})
}

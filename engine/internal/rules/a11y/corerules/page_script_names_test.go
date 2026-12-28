package corerules_test

import "testing"

func TestButtonNamedByAScriptThePageLoads(t *testing.T) {
	const rule = "a11y-button-missing-name"
	const page, script = "/p/popup.html", "/p/popup.js"
	const markup = `<!doctype html><html lang="en"><body><button id="save"></button><script src="popup.js"></script></body></html>`
	example := func(name, code string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, script: code}, contextual}
	}
	const lookup = `const save = document.querySelector("#save"); `
	checkProjects(t, []projectExample{
		example("text written at the top level", lookup+`save.textContent = t("save");`, true),
		example("direct lookup and a label", `document.getElementById("save").setAttribute("aria-label", "Save");`, true),
		example("function called once the page is ready", `window.addEventListener("DOMContentLoaded", () => {
  `+lookup+`
  function render() { save.textContent = labels[state]; requestAnimationFrame(render) }
  render()
});`, true),
		example("callback handed to a loader, both branches write", `(function(){ load().then(function(){ `+lookup+`
  function update(){ if (on) { save.title = a } else { save.title = b } }
  return settings.onloaded(update) }) })();`, true),
		example("written only after a click", lookup+`save.addEventListener("click", () => { save.textContent = "Saved" });`, false),
		example("written only by a function a click runs", lookup+`function done() { save.textContent = "Saved" }
save.onclick = () => done();`, false),
		example("written only under a condition", lookup+`if (failed) save.textContent = "Retry";`, false),
		example("cleared", lookup+`save.textContent = "Save"; save.textContent = "";`, false),
		example("empty fallback", lookup+`save.textContent = label || "";`, false),
		example("icon as markup", lookup+`save.innerHTML = "<svg></svg>";`, false),
		example("another element", `const other = document.querySelector("#other"); other.textContent = "Save";`, false),
		example("a name bound twice", lookup+`function show(save) { save.textContent = "x" } show(node);`, false),
		{"the page does not load the script", page, rule, map[string]string{
			page: `<!doctype html><html lang="en"><body><button id="save"></button></body></html>`, script: lookup + `save.textContent = "Save";`,
		}, false},
	})
}

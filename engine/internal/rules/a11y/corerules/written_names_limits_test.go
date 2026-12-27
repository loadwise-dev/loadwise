package corerules_test

import "testing"

func TestButtonThatNoScriptNamesOnLoad(t *testing.T) {
	const page, script = "/p/popup.html", "/p/popup.js"
	const byID = `<button id="retry"></button>`
	example := func(name, markup, code string, contextual bool) projectExample {
		return projectExample{name, page, buttonRule, map[string]string{
			page: buttonPage(markup + `<script src="popup.js"></script>`), script: code,
		}, contextual}
	}
	const native = ` webkit.messageHandlers.controller.postMessage("ready");`
	checkProjects(t, []projectExample{
		example("the function a Safari extension page is started with", byID, `function show(enabled) { document.getElementById("retry").textContent = "Retry" }`+native, true),
		example("a function only the markup calls", byID+`<a href="#" onclick="fail()">Go</a>`, `function fail() { document.getElementById("retry").textContent = "Retry" }`+native, false),
		example("show without a native host", byID, `function show(enabled) { document.getElementById("retry").textContent = "Retry" }`, false),
		example("one message that hands over a port", byID, `addEventListener("message", function connect(e) { if (e.data.key !== key) return; removeEventListener("message", connect); const port = e.ports[0]; document.getElementById("retry").textContent = t("retry") })`, true),
		example("one message that reports a failure", byID, `addEventListener("message", function failed(e) { if (e.data.type !== "error") return; removeEventListener("message", failed); document.getElementById("retry").textContent = t("retry") })`, false),
		example("a second filter in the handshake", byID, `addEventListener("message", function connect(e) { if (e.data.key !== key) return; if (!e.data.failed) return; removeEventListener("message", connect); const port = e.ports[0]; document.getElementById("retry").textContent = t("retry") })`, false),
		example("a call in a handshake parameter", byID, `addEventListener("message", function connect(e = first()) { removeEventListener("message", connect); use(e.ports[0]) }); function first() { document.getElementById("retry").textContent = t("retry") }`, false),
		example("a shorthand that is replaced", byID, `let el = (id) => document.getElementById(id); el = other; el("retry").textContent = "Retry"`, false),
		example("a writing shorthand given nothing", byID, `const setText = (id, text) => { document.getElementById(id).textContent = text }; setText("retry", "")`, false),
		example("a writing shorthand in a click", byID, `const setText = (id, text) => { document.getElementById(id).textContent = text }; go.onclick = () => setText("retry", "Retry")`, false),
		example("a selector of another tag", `<a class="retry" href="/x">Go</a>`+byID, `document.querySelector("a.retry").textContent = "Retry"`, false),
		{"electron preload that runs before the page exists", "/p/app/pages/version.html", buttonRule, map[string]string{
			"/p/app/pages/version.html": buttonPage(`<button></button>`), "/p/package.json": `{"devDependencies":{"electron":"1"}}`,
			"/p/app/preload/version.js": `document.querySelector("button").textContent = "Check";`,
		}, false},
	})
}

func TestListedPairsNameOnlyTheVisitedElement(t *testing.T) {
	const page = "/p/index.html"
	example := func(name, value, loop string, contextual bool) projectExample {
		return projectExample{name, page, buttonRule, map[string]string{
			page: buttonPage(`<button data-msg-attr="` + value + `"></button><script>` + loop + `</script>`),
		}, contextual}
	}
	const head = `document.querySelectorAll("[data-msg-attr]").forEach((item) => { `
	const split = `const [key, value] = item.dataset.msgAttr.split("="); `
	checkProjects(t, []projectExample{
		example("the visited element", "title=save", head+split+`item.setAttribute(key, message(value)) })`, true),
		example("another element", "title=save", head+split+`preview.setAttribute(key, message(value)) })`, false),
		example("no message key", "title=,data-tip=save", head+split+`item.setAttribute(key, message(value)) })`, false),
		example("a loop that is commented out", "title=save", "\n// "+head+split+`item.setAttribute(key, message(value)) })`, false),
		example("a write after the loop", "title=save", head+split+`log(key) }); item.setAttribute(key, "x")`, false),
	})
}

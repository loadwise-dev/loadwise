package corerules_test

import "testing"

// A drawer or a faded dialog is hidden until a script opens it, so its hidden state is no proof.
func TestWrapperThatAScriptOpensIsReached(t *testing.T) {
	const label = "a11y-missing-form-label"
	const field = `<input type="text" name="q" tabindex="-1">`
	const script = `<script src="https://cdn.example.com/menu.js"></script>`
	page := func(name, markup string, contextual bool) projectExample {
		return onePage(name, label, markup+script, contextual)
	}
	component := func(name, markup string, contextual bool) projectExample {
		const file = "/p/form.tsx"
		return projectExample{name, file, label, map[string]string{file: `export const Form = () => ` + markup}, contextual}
	}
	checkProjects(t, []projectExample{
		page("drawer beside the page", `<div id="drawer" style="position: fixed; left: -300px" aria-hidden="true">`+field+`</div>`, false),
		page("faded dialog", `<div id="dialog" style="opacity: 0" aria-hidden="true">`+field+`</div>`, false),
		page("faded dialog by class", `<div id="dialog" class="opacity-0" aria-hidden="true">`+field+`</div>`, false),
		page("far off screen with a class", `<div class="field" style="position: absolute; left: -9999px" aria-hidden="true">`+field+`</div>`, true),
		page("for screen readers only by class", `<div class="sr-only" aria-hidden="true">`+field+`</div>`, true),
		component("trap with a style object", `<div className="trap" style={{ opacity: 0, height: 0 }} aria-hidden="true"><input type="text" name="q" tabIndex={-1} /></div>`, true),
		component("hidden by state", `<div style={{ left: -9999 }} aria-hidden={!open}><input type="text" name="q" tabIndex={-1} /></div>`, false),
	})
}

func TestAngularTranslateNeedsItsDirective(t *testing.T) {
	checkProjects(t, []projectExample{
		onePage("no directive", "a11y-img-missing-alt", `<div><img src="a.svg" translate-attr-title="list.MUTED"></div>`, false),
		onePage("directive with data prefix", "a11y-img-missing-alt", `<div><img src="a.svg" data-translate data-translate-attr-title="list.MUTED"></div>`, true),
		onePage("directive of the object alone", "a11y-img-missing-alt", `<div><img src="a.svg" translate-attr="{ title: 'list.MUTED' }"></div>`, true),
	})
}

func TestRenderDefaultFollowsTheProps(t *testing.T) {
	const page = "/p/search.tsx"
	example := func(name, source string, contextual bool) projectExample {
		return projectExample{name, page, "a11y-missing-form-label", map[string]string{page: source}, contextual}
	}
	const other = `export const Box = ({ render, ...props }) => useRender({ render, props })
`
	checkProjects(t, []projectExample{
		example("another component merges", other+`export const Field = ({ render = <input />, ...props }) => <div {...props}>{render}</div>`, false),
		example("props of a later call without semicolons", `export const Field = ({ render, ...props }) => {
	const field = useRender({ render: render ?? <input />, props: { className: "s" } })
	const row = useRender({ render: <section />, props: props })
	return <div>{row}{field}</div>
}`, false),
		example("local element named render", `export const Field = ({ ...props }) => { const render = <input />; const row = useRender({ props }); return <div>{row}{render}</div> }`, false),
		example("rest of another object", `export const Field = ({ render, options }) => { const { size, ...rest } = options; return useRender({ render: render ?? <input />, props: rest }) }`, false),
		example("taken out of the props below", `export const Field = (all) => { const { render, ...rest } = all; return useRender({ props: { type: "text", ...rest }, render: render || <input /> }) }`, true),
		example("props first merged with defaults", `export const Field = ({ render = <input />, ...rest }) => useRender({ defaultTagName: "input", render, props: mergeProps<"input">({ className: "s" }, rest) })`, true),
		example("clone with more props", `export const Field = ({ render = <input />, ...rest }) => React.cloneElement(render, { ...rest, className: "s" })`, true),
	})
}

func TestTabLinkNeedsAnActiveState(t *testing.T) {
	const page = "/p/src/tabs.component.html"
	// Material gives the active link alone a place in the Tab order.
	checkProjects(t, []projectExample{{"no link is ever active", page, "a11y-placeholder-link-action", map[string]string{
		page:              `<nav mat-tab-nav-bar [tabPanel]="panel"><a mat-tab-link (click)="pick(item)">One</a></nav>`,
		"/p/package.json": `{"dependencies":{"@angular/material":"16.2.0"}}`,
	}, false}})
}

func TestLinkWithoutADestinationOnLoad(t *testing.T) {
	const page = "/p/index.html"
	example := func(name, scripts string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><body><a id="next" href="" onclick="track()">Next</a>` + scripts + `</body></html>`
		return projectExample{name, page, "a11y-placeholder-link-action", map[string]string{page: markup}, contextual}
	}
	const find = `const link = document.getElementById('next'); `
	checkProjects(t, []projectExample{
		example("load of a request the visitor starts", `<script>`+find+`document.getElementById('export').addEventListener('click', () => { const request = new XMLHttpRequest(); request.addEventListener('load', () => { link.href = address; }); request.send(); });</script>`, false),
		example("window listener", `<script>`+find+`window.addEventListener('DOMContentLoaded', () => { link.href = address; });</script>`, true),
		example("listener added after a click", `<script>`+find+`function prepare() { window.addEventListener('load', () => { link.href = address; }); }</script>`, false),
		example("another function of the same name", `<script>`+find+`function change() { link.href = address; } function start() { function change() {} change(); } start();</script>`, false),
		example("cancelled by another script", `<script>`+find+`link.href = address;</script><script>$('#next').on('click', event => { event.preventDefault(); go(); });</script>`, false),
		example("cancelled by return", `<script>`+find+`link.href = address; link.onclick = () => { go(); return false; };</script>`, false),
		example("other link cancelled", `<script>`+find+`link.href = address;</script><script>$('#menu').on('click', event => { event.preventDefault(); });</script>`, true),
		example("empty fallback", `<script>`+find+`link.href = address || '';</script>`, false),
		example("placeholder fallback", `<script>`+find+`link.href = ready ? address : '#';</script>`, false),
		example("empty variable", `<script>`+find+`let address = ''; link.href = address;</script>`, false),
		example("taken away again", `<script>`+find+`link.href = address; function reset() { link.removeAttribute('href'); }</script>`, false),
		example("script the browser does not run", `<script type="text/plain">`+find+`link.href = address;</script>`, false),
		example("early return", `<script>`+find+`function change() { if (!ready) return; link.href = address; } change();</script>`, false),
	})
}

func TestLinkALinkedScriptPointsSomewhere(t *testing.T) {
	const page, script = "/p/index.html", "/p/menu.js"
	const link = `<a id="next" class="step" href="" onclick="track()">Next</a>`
	const write = `document.getElementById('next').href = address;`
	example := func(name, body, source string, contextual bool) projectExample {
		return projectExample{name, page, "a11y-placeholder-link-action", map[string]string{
			page: `<!doctype html><html lang="en"><body>` + body + `</body></html>`, script: source,
		}, contextual}
	}
	checkProjects(t, []projectExample{
		example("script below the link", link+`<script src="menu.js"></script>`, write, true),
		example("script above the link", `<script src="menu.js"></script>`+link, write, false),
		example("deferred script above the link", `<script src="menu.js" defer></script>`+link, write, true),
		example("script above that waits for the page", `<script src="menu.js"></script>`+link, `document.addEventListener('DOMContentLoaded', () => { `+write+` });`, true),
		example("script that is not loaded", link, write, false),
		example("cancelled by the linked script", link+`<script src="menu.js"></script><script>`+write+`</script>`, `document.querySelector('.step').onclick = event => event.preventDefault();`, false),
	})
}

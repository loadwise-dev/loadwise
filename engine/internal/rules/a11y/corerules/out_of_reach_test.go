package corerules_test

import "testing"

func TestFieldNobodyMeetsBelowAHiddenWrapper(t *testing.T) {
	const label = "a11y-missing-form-label"
	const trap = `<input type="text" name="b_123" tabindex="-1">`
	// A page with a script is one whose markup may change, where only proof that the wrapper stays hidden counts.
	const script = `<script src="https://cdn.example.com/form.js"></script>`
	page := func(name, markup string, contextual bool) projectExample {
		return onePage(name, label, markup+script, contextual)
	}
	checkProjects(t, []projectExample{
		page("off screen", `<div style="position: absolute; left: -5000px" aria-hidden="true">`+trap+`</div>`, true),
		page("bare wrapper", `<div aria-hidden="true">`+trap+`</div>`, true),
		page("in the tab order", `<div style="left: -5000px" aria-hidden="true"><input type="text" name="q"></div>`, false),
		page("shown to screen readers", `<div style="left: -5000px">`+trap+`</div>`, false),
		page("wrapper a script can open", `<div class="modal" aria-hidden="true">`+trap+`</div>`, false),
		page("dialog with an id", `<div id="compose" aria-hidden="true">`+trap+`</div>`, false),
	})
}

func TestNameWrittenByAngularTranslate(t *testing.T) {
	const alt = "a11y-img-missing-alt"
	checkProjects(t, []projectExample{
		onePage("attribute directive", alt, `<div><img src="a.svg" translate translate-attr-title="list.MUTED"></div>`, true),
		onePage("attribute object", alt, `<div><img src="a.svg" translate translate-attr="{ title: 'list.MUTED' }"></div>`, true),
		onePage("another attribute", alt, `<div><img src="a.svg" translate translate-attr-class="list.KIND"></div>`, false),
		onePage("another attribute object", alt, `<div><img src="a.svg" translate translate-attr="{ class: 'list.KIND' }"></div>`, false),
	})
}

func TestDefaultElementOfARenderProp(t *testing.T) {
	const label = "a11y-missing-form-label"
	const page = "/p/search.tsx"
	example := func(name, source string, contextual bool) projectExample {
		return projectExample{name, page, label, map[string]string{page: source}, contextual}
	}
	wrapper := func(parameters, element, hook string) string {
		return `export const Search = (` + parameters + `) => { const input = ` + hook + `; return <div>{input}</div> }`
	}
	const parameters = `{ render, ...props }`
	checkProjects(t, []projectExample{
		example("merged by the hook", wrapper(parameters, "", `useRender({ render: render ?? <input />, props: mergeProps<"input">(props, { className: "s" }) })`), true),
		example("default of the prop", wrapper(`{ render = <input />, ...rest }`, "", `useRender({ render, props: rest })`), true),
		example("cloned", wrapper(parameters, "", `cloneElement(render ?? <input />, props)`), true),
		example("props not handed on", wrapper(parameters, "", `useRender({ render: render ?? <input />, props: { className: "s" } })`), false),
		example("plain element beside the hook", `export const Search = ({ render, ...props }) => { const row = useRender({ render, props }); return <div><input />{row}</div> }`, false),
		example("fallback of another value", wrapper(parameters, "", `useRender({ render: custom ?? <input />, props })`), false),
	})
}

func TestTabLinkOfAngularMaterial(t *testing.T) {
	const rule = "a11y-placeholder-link-action"
	const page = "/p/src/tabs.component.html"
	example := func(name, markup, manifest string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, "/p/package.json": manifest}, contextual}
	}
	const material = `{"dependencies":{"@angular/material":"16.2.0"}}`
	const bar = `<nav mat-tab-nav-bar [tabPanel]="panel"><a mat-tab-link [active]="item === picked" (click)="pick(item)">One</a></nav>`
	checkProjects(t, []projectExample{
		example("bar with a panel", bar, material, true),
		example("bar without a panel", `<nav mat-tab-nav-bar><a mat-tab-link [active]="item === picked" (click)="pick(item)">One</a></nav>`, material, false),
		example("plain link in the bar", `<nav mat-tab-nav-bar [tabPanel]="panel"><a (click)="pick(item)">One</a></nav>`, material, false),
		example("library not installed", bar, `{"dependencies":{}}`, false),
	})
}

func TestLinkTheScriptPointsSomewhereOnLoad(t *testing.T) {
	const rule = "a11y-placeholder-link-action"
	const page = "/p/index.html"
	example := func(name, handler, script string, contextual bool) projectExample {
		markup := `<!doctype html><html lang="en"><body><a id="next" href="" onclick="` + handler + `">Next</a><script>` +
			script + `</script></body></html>`
		return projectExample{name, page, rule, map[string]string{page: markup}, contextual}
	}
	const find = `const link = document.getElementById('next'); `
	const change = find + `function change(index) { link.href = slides[index].link; } `
	checkProjects(t, []projectExample{
		example("written by a call at the top", "track()", change+`change(0);`, true),
		example("written at the top", "track()", find+`link.setAttribute('href', address);`, true),
		example("kept in a variable", "track()", `function change() { let link = document.getElementById('next'); link.href = address; } change();`, true),
		example("variable assigned again", "track()", `let link = document.getElementById('next'); link = other; link.href = address;`, false),
		example("written on load", "track()", `addEventListener('load', () => { document.querySelector('#next').href = address; });`, true),
		example("never called", "track()", change, false),
		example("written after a click", "track()", find+`link.addEventListener('click', () => { link.href = address; });`, false),
		example("written under a condition", "track()", find+`if (ready) { link.href = address; }`, false),
		example("handler cancels", "event.preventDefault(); go()", change+`change(0);`, false),
		example("placeholder written", "track()", find+`link.href = '#';`, false),
		example("another element", "track()", `document.getElementById('other').href = address;`, false),
	})
}

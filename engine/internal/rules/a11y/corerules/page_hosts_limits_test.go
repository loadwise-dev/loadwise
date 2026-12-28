package corerules_test

import (
	"strings"
	"testing"
)

func TestFramedPageThatPeopleAlsoOpen(t *testing.T) {
	const page = "/p/public/story/index.html"
	const player = "/p/site/player.html"
	const markup = `<html lang="en"><head><title>Story</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Hi</p></body></html>`
	const frame = `<iframe src="/story/index.html"></iframe>`
	const playerFrame = `<iframe src="../site/player.html"></iframe>`
	index := func(name string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, zoomRule, markup, contextual, append(others, "/p/app/frame.html", frame)...)
	}
	named := func(name string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, player, zoomRule, markup, contextual, append(others, "/p/demo/frame.html", playerFrame)...)
	}
	checkProjects(t, []projectExample{
		index("only framed", true),
		index("linked by its folder", false, "/p/app/menu.html", `<a href="/story/">Read</a>`),
		index("linked by its folder without a slash", false, "/p/app/Menu.tsx", `export const Menu = () => <a href="/story?lang=en">Read</a>;`),
		index("linked in a template language", false, "/p/app/menu.haml", `%a{href: "/story/index.html"} Read`),
		index("linked by a page beside it", false, "/p/public/story/end.html", `<a href="index.html">Again</a>`),
		index("linked with its host by a page beside it", false, "/p/public/story/end.html", `<a href="https://site.test/index.html">Again</a>`),
		index("a page beside it links another index", true, "/p/public/story/end.html", `<a href="../home/index.html">Home</a>`),
		index("a file below its folder", true, "/p/app/menu.html", `<img src="/story/cover.png" alt="">`),
		index("a link inside a comment", true, "/p/app/menu.html", `<!-- <a href="/story/index.html">Read</a> -->`),
		repositoryPage("a frame inside a comment", page, zoomRule, markup, false, "/p/app/old.html", "<!-- "+frame+" -->"),
		repositoryPage("another attribute of a frame", page, zoomRule, markup, false, "/p/app/old.html", `<iframe src="about:blank" data-full="/story/index.html"></iframe>`),
		named("only framed, by name", true),
		named("linked from a shared partial", false, "/p/partials/menu.html", `<a href="player.html">Play</a>`),
		named("copied by a release script", true, "/p/tools/release.py", "for name in ['player.html', 'style.css']:\n    shutil.copy(name, target)\n"),
		named("linked without its extension", false, "/p/partials/menu.html", `<a href="/player">Play</a>`),
		named("a page of the same name beside the link", true, "/p/other/player.html", "<p>Hi</p>", "/p/other/menu.html", `<a href="player.html">Play</a>`),
	})
}

func TestBrowserThatIsNotAlwaysHidden(t *testing.T) {
	const page = "/p/content/extract/extract.html"
	const markup = `<html><head><title>Extract</title></head><body></body></html>`
	const loader = "this.view = null;\nthis.view = Zotero.Browser.createHiddenBrowser();\nthis.view.loadURI('chrome://tool/content/extract/extract.html');\n"
	example := func(name, script string, contextual bool) projectExample {
		return repositoryPage(name, page, langRule, markup, contextual, "/p/content/run.js", script)
	}
	checkProjects(t, []projectExample{
		example("always hidden", loader, true),
		example("an open tab first", strings.Replace(loader, "= Zotero", "= openTab || Zotero", 1), false),
		example("shown while debugging", loader+"if (debug) this.view = document.getElementById('preview');\n", false),
		example("a longer name is hidden", strings.Replace(loader, "this.view = Zotero", "this.preview = Zotero", 1), false),
	})
}

func TestDisabledButtonThatCanShow(t *testing.T) {
	const hides = `<style>button:disabled { visibility: collapse; }</style>`
	example := func(name, page, source string, contextual bool) projectExample {
		return repositoryPage(name, page, "a11y-button-missing-name", source, contextual)
	}
	checkProjects(t, []projectExample{
		example("a script enables it", "/p/page.html", `<html lang="en"><body><button disabled id="go"></button>`+hides+`<script>document.getElementById('go').disabled = false;</script></body></html>`, false),
		example("a script leaves it alone", "/p/page.html", `<html lang="en"><body><button disabled id="go"></button>`+hides+`<script>console.log('hi');</script></body></html>`, true),
		example("jQuery enables it", "/p/page.html", `<html lang="en"><body><button disabled></button>`+hides+`<script>$('button').prop('disabled', false);</script></body></html>`, false),
		example("a component script enables it", "/p/Row.svelte", `<script>let go; const ready = () => { go.disabled = false; };</script><button disabled bind:this={go}></button>`+hides, false),
		example("disabled is false", "/p/Row.svelte", `<button disabled={false}></button>`+hides, false),
		example("a later rule displays it", "/p/Row.svelte", `<button disabled class="wide"></button><style>button:disabled { display: none; } .bar button.wide { display: flex; }</style>`, false),
		example("a display rule leaves it invisible", "/p/Row.svelte", `<button disabled></button><style>button { display: flex; } button:disabled { visibility: hidden; }</style>`, true),
	})
}

func TestWidgetAnchorWhoseKeyDoesNothing(t *testing.T) {
	page := func(handler string) string {
		return `export const Steps = ({ go }) => <div role="tablist"><a role="tab" tabIndex={0} onClick={() => go(1)} onKeyDown={` + handler + `}>One</a></div>;`
	}
	expectExamples(t, "a11y-placeholder-link-action", []contextExample{
		{"Enter activates", "/p/Steps.tsx", page(`(event) => { if (event.key === 'Enter') go(1); }`), true},
		{"other keys leave", "/p/Steps.tsx", page(`(event) => { if (event.key !== 'Enter') return; go(1); }`), true},
		{"Enter leaves", "/p/Steps.tsx", page(`(event) => { if (event.key === 'Enter') return; go(1); }`), false},
		{"Enter is only kept back", "/p/Steps.tsx", page(`(event) => { if (event.key === 'Enter') { event.preventDefault(); } }`), false},
		{"template keeps Enter back", "/p/steps.component.html", `<div role="tablist"><a role="tab" tabindex="0" (click)="go(1)" (keydown.enter)="$event.preventDefault()">One</a></div>`, false},
	})
}

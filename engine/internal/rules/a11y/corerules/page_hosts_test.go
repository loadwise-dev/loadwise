package corerules_test

import (
	"strings"
	"testing"
)

const zoomRule = "a11y-viewport-zoom-disabled"

func TestViewportOfFramedPage(t *testing.T) {
	const page = "/p/public/story/index.html"
	const markup = `<html lang="en"><head><title>Story</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Hi</p></body></html>`
	const frame = `<iframe class="story" src="<%= asset_url "/story/index.html?lng=#{locale}" %>"></iframe>`
	example := func(name string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, zoomRule, markup, contextual, others...)
	}
	checkProjects(t, []projectExample{
		example("iframe in a view", true, "/p/app/_story.html.erb", frame),
		example("frame made by a script", true, "/p/js/load.js", `const box = document.createElement('iframe'); box.src = '../story/index.html';`),
		example("also linked", false, "/p/app/_story.html.erb", frame, "/p/app/menu.html", `<a href="/story/index.html">Read</a>`),
		example("opened by a script", false, "/p/app/_story.html.erb", frame, "/p/js/open.js", `window.open('/story/index.html');`),
		example("source of another element", false, "/p/app/list.html", `<iframe src="about:blank"></iframe><a data-src="/story/index.html">Read</a>`),
		example("named by nothing", false),
		example("linked from the root of the site", false, "/p/app/_story.html.erb", frame, "/p/other/menu.html", `<a href="//site.test/story/index.html">Read</a>`),
		example("another page of the same name", false, "/p/app/_story.html.erb", frame, "/p/other/story/index.html", ""),
	})
}

func TestLanguageOfPageInHiddenBrowser(t *testing.T) {
	const page = "/p/content/extract/extract.html"
	const markup = `<html><head><title>Extract</title></head><body></body></html>`
	const loader = "// Runs extract.html.\nthis.URL = 'chrome://tool/content/extract/extract.html';\nthis.hidden = Zotero.Browser.createHiddenBrowser();\nthis.hidden.loadURI(this.URL);\n"
	example := func(name, script string, contextual bool) projectExample {
		return repositoryPage(name, page, langRule, markup, contextual, "/p/content/run.js", script)
	}
	checkProjects(t, []projectExample{
		example("hidden browser", loader, true),
		example("offscreen document", `chrome.offscreen.createDocument({ reasons: ['DOM_PARSER'], url: 'extract/extract.html' });`, true),
		example("also opened in a window", loader+"window.openDialog(this.URL);\n", false),
		example("loaded into a browser of the window", strings.Replace(loader, "Zotero.Browser.createHiddenBrowser()", "document.getElementById('view')", 1), false),
		example("opened as a tab", `chrome.tabs.create({ url: 'extract/extract.html' });`, false),
	})
}

func TestDisabledSpacerButton(t *testing.T) {
	const page = "/p/Row.svelte"
	const hides = `<style>button:disabled { visibility: collapse; }</style>`
	example := func(name, source string, contextual bool) projectExample {
		return repositoryPage(name, page, "a11y-button-missing-name", source, contextual)
	}
	checkProjects(t, []projectExample{
		example("always disabled and hidden", `<button disabled></button>`+hides, true),
		example("disabled by a condition", `<button disabled={busy}></button>`+hides, false),
		example("style that only greys", `<button disabled></button><style>button:disabled { opacity: 0.5; }</style>`, false),
		example("class that the button lacks", `<button disabled></button><style>.spacer:disabled { visibility: hidden; }</style>`, false),
	})
}

func TestAnchorThatIsAnOperableWidget(t *testing.T) {
	const tab = `<div role="tablist"><a role="tab" tabindex="0" (click)="go(1)" (keydown.enter)="go(1)">One</a></div>`
	expectExamples(t, "a11y-placeholder-link-action", []contextExample{
		{"tab with Enter", "/p/steps.component.html", tab, true},
		{"no key handler", "/p/steps.component.html", strings.Replace(tab, ` (keydown.enter)="go(1)"`, "", 1), false},
		{"no Tab stop", "/p/steps.component.html", strings.Replace(tab, ` tabindex="0"`, "", 1), false},
		{"another key", "/p/steps.component.html", strings.Replace(tab, "keydown.enter", "keydown.escape", 1), false},
		{"no widget role", "/p/steps.component.html", strings.Replace(tab, ` role="tab"`, "", 1), false},
	})
}

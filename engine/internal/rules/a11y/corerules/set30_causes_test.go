package corerules_test

import "testing"

func TestLinkNamedAfterItsTargetInAnIndex(t *testing.T) {
	const link = "a11y-link-text-not-descriptive"
	const index = `<table><tr><td><a href="#io.glob">glob</a></td></tr><tr><td><a href="#io.link">link</a></td></tr><tr><td><a href="#io.open">open</a></td></tr></table>`
	checkProjects(t, []projectExample{
		onePage("entry of an index of names", link, index, true),
		onePage("menu of page sections", link, `<nav><a href="#about">about</a> <a href="#link">link</a> <a href="#contact">contact</a></nav>`, false),
		onePage("a lone link to an anchor of the same name", link, `<p>Read about it <a href="#more">more</a></p>`, false),
	})
}

func TestMessageWrittenFromTheI18nAttribute(t *testing.T) {
	const button = "a11y-button-missing-name"
	const page, script, manifest = "/p/src/popup.html", "/p/src/localise.js", "/p/package.json"
	example := func(name, markup, code string, contextual bool) projectExample {
		return projectExample{name, page, button, map[string]string{page: markup, script: code, manifest: "{}"}, contextual}
	}
	const lookup = `const SELECTOR = '[i18n]'; for (const node of document.querySelectorAll(SELECTOR)) node.prepend(message(node))`
	checkProjects(t, []projectExample{
		example("script reads the attribute", `<div><button i18n="save"></button></div>`, lookup, true),
		example("no script reads it", `<div><button i18n="save"></button></div>`, `save()`, false),
		example("the message only fills a placeholder", `<div><button i18n="placeholder:save"></button></div>`, lookup, false),
		example("the message only fills a tooltip", `<div><button i18n="title:save"></button></div>`, lookup, false),
		example("a marker without a key", `<div><button i18n></button></div>`, lookup, false),
	})
}

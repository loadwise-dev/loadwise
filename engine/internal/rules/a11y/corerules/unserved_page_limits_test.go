package corerules_test

import "testing"

func TestHeadingThatOnlyLooksLikeClosedDialogs(t *testing.T) {
	example := func(name, page, source string, contextual bool) projectExample {
		return repositoryPage(name, page, headingRule, source, contextual)
	}
	const page = "/p/settings.html"
	const title = `<div class="modal-dialog"><h5>Remove</h5></div>`
	checkProjects(t, []projectExample{
		example("hidden step of a dialog", page, htmlBody(`<h2>Import</h2><div id="dialog-step-two" style="display:none"><h4>Columns</h4></div>`), false),
		example("hidden tab about popups", page, htmlBody(`<h1>Settings</h1><section id="popupSettings" style="display:none"><h4>Size</h4></section>`), false),
		example("hidden dialog container", page, htmlBody(`<h1>Settings</h1><div id="editModalContainer2" style="display:none"><h4>Size</h4></div>`), true),
		example("modal the stylesheet displays", page, htmlBody(`<style>.modal { position: static; display: block }</style><h2>Sites</h2><div class="modal">`+title+`</div>`), false),
		example("modal without the framework's inner box", page, htmlBody(`<h2>Sites</h2><div class="modal"><h5>Remove</h5></div>`), false),
		example("heading after a dialog", page, htmlBody(`<h1>Sites</h1><h2>List</h2><dialog><h1>Remove</h1></dialog><h3>Name</h3>`), true),
		example("heading after a dialog that skips without it too", page, htmlBody(`<h1>Sites</h1><dialog><h2>Remove</h2></dialog><h4>Name</h4>`), false),
		example("dialog with a bound state in Vue", "/p/src/Page.vue", `<template><div><h2>Sites</h2><dialog :open="shown"><h5>Remove</h5></dialog></div></template>`, false),
		example("dialog with a bound state in React", "/p/src/Page.tsx", `export const Page = ({ shown }) => <div><h2>Sites</h2><dialog open={shown}><h5>Remove</h5></dialog></div>;`, false),
		example("closed dialog in React", "/p/src/Page.tsx", `export const Page = () => <div><h2>Sites</h2><dialog><h5>Remove</h5></dialog></div>;`, true),
		example("modal displayed in React", "/p/src/Page.tsx", `export const Page = () => <div><h2>Sites</h2><div className="modal" style={{ display: "block" }}>`+
			`<div className="modal-dialog"><h5>Remove</h5></div></div></div>;`, false),
	})
}

func TestPageThatOnlyLooksUnread(t *testing.T) {
	const skipped = `<h1>Docs</h1><h4>Part</h4>`
	example := func(name, page, source string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, headingRule, source, contextual, others...)
	}
	refresh := func(content string) string {
		return `<html><head><meta http-equiv="refresh" content="` + content + `"></head><body>` + skipped + `</body></html>`
	}
	const component = `export default function Page() { return <main>` + skipped + `</main>; }`
	checkProjects(t, []projectExample{
		example("refresh to a part of the same page", "/p/moved.html", refresh("0;url=#main"), false),
		example("refresh with an empty address", "/p/moved.html", refresh("0;url="), false),
		example("refresh with a quoted address", "/p/moved.html", refresh("0; URL='/new'"), true),
		example("refresh in a comment", "/p/moved.html", `<html><head><!--[if IE]><meta http-equiv="refresh" content="0;url=/old"><![endif]--></head><body>`+skipped+`</body></html>`, false),
		example("route that lists unused things", "/p/src/app/unused/page.tsx", component, false),
		example("page about unused things", "/p/tool/unused/list.html", htmlBody(`<h1>Unused images</h1><h4>Part</h4>`), false),
		example("component in an unused folder", "/p/src/unused/Card.tsx", component, true),
		example("change log of a static site", "/p/site/changelog.html", htmlBody(skipped), false, "/p/site/main.js", "", "/p/site/index.html", ""),
		example("change log an extension opens", "/p/src/changelog.html", `<html><head><link rel="stylesheet" href="changelog.css"></head><body>`+skipped+`</body></html>`, false, "/p/src/background.js", ""),
		example("quiz component", "/p/src/typing_test.tsx", component, false),
		example("quiz component with a pattern", "/p/src/typing_test.tsx", `const valid = (text) => /a/.test("a" + text);`+component, false),
	})
}

func TestViewportOfPopupOnPhones(t *testing.T) {
	const page = "/p/extension/popup.html"
	const markup = `<html lang="en"><head><title>Popup</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Hi</p></body></html>`
	checkProjects(t, []projectExample{
		repositoryPage("extension for Safari too", page, viewportRule, markup, false, "/p/extension/manifest.json",
			`{"manifest_version":3,"action":{"default_popup":"popup.html"},"browser_specific_settings":{"safari":{"strict_min_version":"15.4"}}}`),
		repositoryPage("side panel", page, viewportRule, markup, true, "/p/extension/manifest.json",
			`{"manifest_version":3,"side_panel":{"default_path":"popup.html"}}`),
	})
}

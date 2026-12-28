package corerules_test

import "testing"

const headingRule = "a11y-heading-level-skipped"

func htmlBody(body string) string {
	return `<html><head><title>Page</title></head><body>` + body + `</body></html>`
}

func repositoryPage(name, page, rule, source string, contextual bool, others ...string) projectExample {
	files := map[string]string{page: source}
	for index := 0; index+1 < len(others); index += 2 {
		files[others[index]] = others[index+1]
	}
	return projectExample{name, page, rule, inRepository(files), contextual}
}

func TestHeadingInsideClosedDialog(t *testing.T) {
	const page = "/p/options.html"
	example := func(name, body string, contextual bool) projectExample {
		return repositoryPage(name, page, headingRule, htmlBody(body), contextual)
	}
	const title = `<div class="modal-dialog"><h5>Remove</h5></div>`
	const styled = `<style>.editor { position: fixed; inset: 0 } .panel { color: red }</style>`
	checkProjects(t, []projectExample{
		example("Bootstrap modal title", `<h2>Sites</h2><div class="modal fade">`+title+`</div>`, true),
		example("dialog element", `<h2>Sites</h2><dialog><h5>Remove</h5></dialog>`, true),
		example("open dialog element", `<h2>Sites</h2><dialog open><h5>Remove</h5></dialog>`, false),
		example("hidden layer over the page", styled+`<h1>Chat</h1><div class="editor" style="display:none"><h4>Editor</h4></div>`, true),
		example("hidden section in the page flow", styled+`<h1>Chat</h1><div class="panel" style="display:none"><h4>Locked</h4></div>`, false),
		example("modal shown from the start", `<h2>Sites</h2><div class="modal show">`+title+`</div>`, false),
		example("gap between two headings of the dialog", `<h2>Sites</h2><div class="modal fade"><div class="modal-dialog"><h3>Remove</h3><h5>Why</h5></div></div>`, false),
	})
}

func TestHeadingOfPageNobodyReads(t *testing.T) {
	const skipped = `<h1>Docs</h1><h4>Part</h4>`
	example := func(name, page, source string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, headingRule, source, contextual, others...)
	}
	refresh := func(meta string) string { return `<html><head>` + meta + `</head><body>` + skipped + `</body></html>` }
	manual := `<html><head><title>Kit by Creative Tim</title></head><body>` + skipped + `</body></html>`
	checkProjects(t, []projectExample{
		example("template of a skill, which the project can have written", "/p/skills/art/templates/view.html", htmlBody(skipped), false, "/p/skills/art/SKILL.md", "---"),
		example("unused folder", "/p/unused/view.html", htmlBody(skipped), true),
		example("folder about unused things", "/p/unused-report/view.html", htmlBody(skipped), false),
		example("redirect at once", "/p/moved.html", refresh(`<meta http-equiv="refresh" content="0;url=https://example.com/">`), true),
		example("redirect after a while", "/p/moved.html", refresh(`<meta http-equiv="refresh" content="5;url=https://example.com/">`), false),
		example("redirect without scripting only", "/p/moved.html", refresh(`<noscript><meta http-equiv="refresh" content="0;url=/old.html"></noscript>`), false),
		example("library change log", "/p/assets/tips/changelog.html", htmlBody(skipped), true, "/p/assets/tips/tips.js", ""),
		example("change log page of the site", "/p/assets/tips/changelog.html", htmlBody(skipped), false),
		example("template manual", "/p/documentation/tutorial.html", manual, true),
		example("page of the template's maker", "/p/src/index.html", manual, false),
	})
}

func TestViewportOfExtensionPopup(t *testing.T) {
	const page = "/p/extension/popup.html"
	const markup = `<html lang="en"><head><title>Popup</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Hi</p></body></html>`
	example := func(name, manifest string, contextual bool) projectExample {
		return repositoryPage(name, page, viewportRule, markup, contextual, "/p/extension/manifest.json", manifest)
	}
	checkProjects(t, []projectExample{
		example("toolbar popup", `{"manifest_version":3,"action":{"default_popup":"popup.html"}}`, true),
		example("popup of another page", `{"manifest_version":3,"action":{"default_popup":"other.html"}}`, false),
		example("extension for Android too", `{"manifest_version":2,"browser_action":{"default_popup":"popup.html"},"browser_specific_settings":{"gecko_android":{}}}`, false),
		example("web app manifest", `{"default_popup":"popup.html"}`, false),
	})
}

func TestImageInTestSource(t *testing.T) {
	const host = `export const Host = () => <img src="a.png" />;`
	const imageRule = "a11y-img-missing-alt"
	checkProjects(t, []projectExample{
		repositoryPage("underscore test file", "/p/src/flag_test.tsx", imageRule, host+"\ndescribe('flag', () => {});", true),
		repositoryPage("component file", "/p/src/flag_tile.tsx", imageRule, host, false),
	})
}

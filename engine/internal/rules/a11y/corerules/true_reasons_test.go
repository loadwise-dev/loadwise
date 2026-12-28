package corerules_test

import "testing"

func TestInjectedHtmlIsJudgedByItsHandler(t *testing.T) {
	const rule = "a11y-clickable-non-interactive"
	const react, vue = "/p/src/Notice.tsx", "/p/src/Notice.vue"
	component := func(name, body string, contextual bool) projectExample {
		source := "export function Notice({ message }) {\n  const read = (event) => {\n    " + body + "\n  };\n  return <p dangerouslySetInnerHTML={{ __html: message }} onClick={read} />;\n}"
		return projectExample{name, react, rule, map[string]string{react: source, "/p/package.json": "{}"}, contextual}
	}
	template := func(name, script, call string, contextual bool) projectExample {
		return projectExample{name, vue, rule, map[string]string{vue: script + "\n<template><p v-html=\"message\" @click=\"" + call + "\"></p></template>", "/p/package.json": "{}"}, contextual}
	}
	const setup = "<script setup>\nfunction openLink(event) {\n  if (event.target.classList.contains('row')) { visit(id); }\n}\n</script>"
	const options = "<script>\nexport default {\n  methods: {\n    openLink(event) {\n      if (event.target.classList.contains('row')) { visit(id); }\n    },\n  },\n};\n</script>"
	const imported = "<script setup>\nimport { copyLink, openLink } from './links';\n</script>"
	checkProjects(t, []projectExample{
		component("leaves all but anchors, by tag", `if (event.target.tagName !== 'A') return; visit(event.target.href);`, true),
		component("leaves all but anchors, by null", `if (event.target.closest('a') === null) return; visit(event.target.href);`, true),
		component("leaves anchors by tag", `if (event.target.tagName === 'A') return; startEditing();`, false),
		template("declared function called with the event", setup, "openLink($event)", false),
		template("method for any element", options, "openLink", false),
		template("imported function that copies", imported, "copyLink($event)", false),
		template("imported function that opens the link", imported, "openLink($event)", true),
	})
}

func TestElectronPageInJoinedFolder(t *testing.T) {
	const rule = "a11y-viewport-zoom-disabled"
	const markup = `<html lang="en"><head><title>Player</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Hi</p></body></html>`
	example := func(name, page, script string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: markup, "/p/electron/main.js": script, "/p/package.json": `{"main":"electron/main.js","devDependencies":{"electron":"30.0.0"}}`}, contextual}
	}
	const joined = `window.loadFile(path.join(__dirname, 'views', 'index.html'))`
	checkProjects(t, []projectExample{
		example("page that opens", "/p/electron/views/index.html", joined, true),
		example("page of the same name beside the script", "/p/electron/index.html", joined, false),
		example("joined parent folder", "/p/index.html", `window.loadFile(path.join(__dirname, "..", "index.html"))`, true),
		example("folder from a variable", "/p/electron/index.html", `window.loadFile(path.join(__dirname, folder, 'index.html'))`, false),
	})
}

func TestCommentedOutLanguage(t *testing.T) {
	const page, rule = "/p/index.html", "a11y-html-missing-lang"
	example := func(name, source, script string, contextual bool) projectExample {
		return projectExample{name, page, rule, map[string]string{page: source, "/p/app.js": script, "/p/package.json": "{}"}, contextual}
	}
	const shown = `<html><head><title>Map</title></head><body><p>Hello</p><script src="app.js"></script></body></html>`
	checkProjects(t, []projectExample{
		example("written", shown, "document.documentElement.lang = 'fr';", true),
		example("commented out", shown, "// document.documentElement.lang = 'fr';\nstart();", false),
	})
	const shell = `<html><head><title>Map</title></head><body><div id="app"></div></body></html>`
	checkProjects(t, []projectExample{
		{"commented out in the package", page, rule, map[string]string{page: shell, "/p/package.json": "{}", "/p/src/other.ts": "/* document.documentElement.lang = 'fr' */ start();"}, false},
	})
}

func TestTextRoleOfAnElementWithoutContent(t *testing.T) {
	const page, rule = "/p/src/Score.tsx", "a11y-invalid-aria"
	checkProjects(t, []projectExample{
		{"closes itself", page, rule, map[string]string{page: `export const Score = ({ count }) => <div><div role="text" aria-label="score" />{count}</div>;`}, false},
	})
}

func TestFrameHiddenByVisibility(t *testing.T) {
	const rule = "a11y-iframe-missing-title"
	page := func(css string) string {
		return `<html lang="en"><head><style>` + css + `</style></head><body><form target="sink"></form><iframe name="sink" src="/empty.html" style="visibility: hidden"></iframe></body></html>`
	}
	checkProjects(t, []projectExample{
		onePage("hidden", rule, page("p { margin: 0 }"), true),
		onePage("shown by the stylesheet", rule, page("iframe { visibility: visible !important }"), false),
	})
}

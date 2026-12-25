package corerules_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	langRule     = "a11y-html-missing-lang"
	viewportRule = "a11y-viewport-zoom-disabled"
	frameRule    = "a11y-iframe-missing-title"
	roleRule     = "a11y-invalid-aria"
)

func pageAt(name, page, rule, source string, contextual bool) projectExample {
	return projectExample{name, page, rule, map[string]string{page: source, "/p/package.json": `{"name":"shop"}`}, contextual}
}

func titled(title string) string {
	return "<html><head><title>" + title + "</title></head><body><p>Hello there</p></body></html>"
}

func TestViewportOfElectronPage(t *testing.T) {
	const markup = `<html lang="en"><head><title>Player</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Hi</p></body></html>`
	const electron = `{"main":"electron/main.js","devDependencies":{"electron":"30.0.0"}}`
	example := func(name, page, manifest, script string, contextual bool) projectExample {
		return projectExample{name, page, viewportRule, map[string]string{page: markup, "/p/package.json": manifest, "/p/electron/main.js": script}, contextual}
	}
	checkProjects(t, []projectExample{
		example("file address", "/p/password.html", electron, `window.loadURL('file://' + __dirname + '/../password.html')`, true),
		example("loadFile", "/p/password.html", electron, `window.loadFile("password.html")`, true),
		example("another page", "/p/docs/index.html", electron, `window.loadFile("index.html")`, false),
		example("joined parent folder", "/p/electron/index.html", electron, `window.loadFile(path.join(__dirname, '..', 'index.html'))`, false),
		example("also a phone app", "/p/password.html", `{"main":"electron/main.js","dependencies":{"electron":"30.0.0","@capacitor/core":"6.0.0"}}`, `window.loadFile("password.html")`, false),
		example("web package", "/p/password.html", `{"main":"electron/main.js"}`, `window.loadFile("password.html")`, false),
		example("electron-vite renderer", "/p/src/renderer/index.html", `{"devDependencies":{"electron-vite":"2.0.0"}}`, "", true),
		example("also built for the web", "/p/src/renderer/index.html", `{"scripts":{"build:web":"vite build"},"devDependencies":{"electron-vite":"2.0.0"}}`, "", false),
		example("commented out", "/p/password.html", electron, `// window.loadFile("password.html")`, false),
		{"installable web page", "/p/password.html", viewportRule, map[string]string{
			"/p/password.html":    strings.Replace(markup, "</head>", `<link rel="manifest" href="/app.webmanifest"></head>`, 1),
			"/p/package.json":     electron,
			"/p/electron/main.js": `window.loadFile("password.html")`,
		}, false},
	})
}

func TestPageForDevelopers(t *testing.T) {
	checkProjects(t, []projectExample{
		pageAt("test page of an example", "/p/lib/examples/upload.html", langRule, titled("Media Upload Test Page"), true),
		pageAt("test page as a product", "/p/web/typing.html", langRule, titled("Typing Test Page"), false),
		pageAt("test page of a public demo", "/p/demo/printer.html", langRule, titled("Printer Test Page"), false),
		pageAt("quiz in a dev folder", "/p/dev/quiz.html", langRule, titled("Personality test"), false),
		pageAt("dev title in a dev folder", "/p/dev/track.html", langRule, titled("Viewer - Dev"), true),
		pageAt("dev title in published examples", "/p/examples/track.html", langRule, titled("Viewer - Dev"), false),
		pageAt("dev title elsewhere", "/p/web/index.html", langRule, titled("Jane Doe - Dev"), false),
		pageAt("dev community", "/p/apps/dev/index.html", langRule, titled("Dev - Community for coders"), false),
		pageAt("dev folder of the documentation", "/p/docs/dev/first.html", langRule, titled("Your first test page"), false),
	})
}

func TestDevelopmentVersionOfPageStaysReported(t *testing.T) {
	const page = `<html><body><p>Loading the editor</p></body></html>`
	checkProjects(t, []projectExample{
		{"development copy", "/p/index-dev.html", langRule, map[string]string{"/p/index-dev.html": page, "/p/index.html": page}, false},
	})
}

func TestPageSignedByLibraryPublisher(t *testing.T) {
	const page = "/p/assets/editor/dev/sample.html"
	signed := func(notice string) string {
		return "<!DOCTYPE html>\n<!--\n" + notice + "\n-->\n" + titled("Editor")
	}
	const publisher = "Copyright (c) 2003-2022, CKSource Holding. All rights reserved."
	checkProjects(t, []projectExample{
		pageAt("library publisher", page, langRule, signed(publisher), true),
		pageAt("publisher after a full stop", page, langRule, signed("   Copyright (c) 2012-2013. Sencha Inc."), true),
		pageAt("project author", page, langRule, signed("Copyright (c) 2022, Shop Ltd. All rights reserved."), false),
		pageAt("project author who names the library", page, langRule, signed("Copyright (c) 2022 Shop Ltd. Uses the editor of CKSource."), false),
		{"package of the publisher", page, langRule, map[string]string{page: signed(publisher), "/p/package.json": `{"name":"ckeditor4"}`}, false},
	})
}

func TestFrameThatIsNeverShown(t *testing.T) {
	const page = "/p/src/Player.tsx"
	component := func(name, frame string, contextual bool) projectExample {
		return pageAt(name, page, frameRule, "export function Player(props) {\n  const frame = useRef(null);\n  return <div><link rel=\"stylesheet\" href=\"/a.css\" />"+frame+"</div>;\n}", contextual)
	}
	const styled = `<html lang="en"><head><style>p { width: 1px !important }</style></head><body><form target="sink"></form>`
	const sink = styled + `<iframe name="sink" src="/empty.html" style="display: none"></iframe>`
	checkProjects(t, []projectExample{
		component("style object", "<iframe src={url} style={{\n // all: 'unset',\n display: \"none\", visibility: \"hidden\" }} />", true),
		component("own reference", `<iframe ref={frame} src={url} style={{ display: "none" }} />`, true),
		component("reference of the caller", `<iframe ref={props.frame} src={url} style={{ display: "none" }} />`, false),
		component("reference handed on", `<iframe ref={frame} src={url} style={{ display: "none" }} /><Opener frame={frame} />`, false),
		component("found by its id", `<iframe id="viewer" src={url} style={{ display: "none" }} />`, false),
		component("computed display", `<iframe src={url} style={{ display: open ? "block" : "none" }} />`, false),
		component("spread after it", `<iframe src={url} style={{ display: "none", ...style }} />`, false),
		component("shown by a script", `<button onClick={() => { frame.current.style.display = "" }} /><iframe ref={frame} src={url} style={{ display: "none" }} />`, false),
		onePage("form target", frameRule, sink+"</body></html>", true),
		onePage("style set by a library", frameRule, sink+`<script>$("iframe").css("display", "block")</script></body></html>`, false),
		onePage("style removed", frameRule, sink+`<script>$("iframe").removeAttr("style")</script></body></html>`, false),
		onePage("page element with an id", frameRule, styled+`<iframe id="viewer" src="/empty.html" style="display: none"></iframe></body></html>`, false),
		onePage("shown by a directive", frameRule, styled+`<iframe x-show="open" src="/empty.html" style="display: none"></iframe></body></html>`, false),
		{"shown by v-show", "/p/src/Frame.vue", frameRule, map[string]string{"/p/src/Frame.vue": "<template><div><iframe v-show=\"open\" src=\"/a\" style=\"display: none\"></iframe></div></template>\n<style>p{}</style>"}, false},
	})
}

func TestTextRoleOnComputedText(t *testing.T) {
	for source, want := range map[string]string{
		`<div role="text">{ name } { score }</div>`: "contextual",
		`<div role="txt">{ name } { score }</div>`:  "shown",
	} {
		if got := verdictFor(roleRule, template.TemplateDocument("/r/A.svelte", source, template.DialectSvelte, nil)); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func TestPageRunsTheCodeThatSetsItsLanguage(t *testing.T) {
	const page = "/p/examples/map.html"
	const shell = `<html><head><title>Map</title></head><body><div id="app"></div></body></html>`
	example := func(name, script string, contextual bool) projectExample {
		return projectExample{name, page, langRule, map[string]string{
			page: shell, "/p/package.json": `{"dependencies":{"maplib":"1.0.0"}}`, "/p/examples/map.js": script,
			"/p/src/locale/setup.ts": "export const setup = (code) => { document.documentElement.lang = code }",
			"/p/src/boot.ts":         "import { setup } from './locale/setup'",
			"/p/src/shapes.ts":       "export const shapes = []",
		}, contextual}
	}
	checkProjects(t, []projectExample{
		example("imports it", "import maplib from 'maplib';\nimport '../src/boot';", true),
		example("imports it by an alias", "import '@/boot';", true),
		example("imports other code", "import maplib from 'maplib';\nimport { shapes } from '../src/shapes';", false),
		example("import commented out", "// import '../src/boot';\nstart();", false),
		example("module that cannot be found", "import 'workspace/boot';", true),
	})
	large := map[string]string{page: shell, "/p/package.json": "{}", "/p/examples/map.js": "import '../src/part0';", "/p/src/locale.ts": "document.documentElement.lang = 'fr'"}
	for part := range 400 {
		large[fmt.Sprintf("/p/src/part%d.ts", part)] = fmt.Sprintf("import './part%d';", part+1)
	}
	large["/p/src/part400.ts"] = "start();"
	checkProjects(t, []projectExample{{"too many modules to follow", page, langRule, large, true}})

	const shellPage = "/p/index.html"
	injected := func(name, mainScript string, contextual bool) projectExample {
		return projectExample{name, shellPage, langRule, map[string]string{
			shellPage: shell, "/p/package.json": "{}", "/p/src/main.ts": mainScript,
			"/p/src/locale/setup.ts": "document.documentElement.lang = navigator.language",
		}, contextual}
	}
	checkProjects(t, []projectExample{
		injected("bundler adds the main script", "import './locale/setup';", true),
		injected("main script without a language", "start();", false),
	})
}

func TestFolderCalledSandbox(t *testing.T) {
	const page = `<html><head><title>Editor</title></head><body><div id="root"></div><script src="/bundle.js"></script></body></html>`
	checkProjects(t, []projectExample{
		pageAt("package", "/p/packages/sandbox/index.html", langRule, page, false),
		pageAt("extension page", "/p/public/sandbox.html", langRule, page, true),
	})
}

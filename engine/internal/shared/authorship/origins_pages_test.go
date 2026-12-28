package authorship

import (
	"strings"
	"testing"
)

type originCase struct {
	name, file string
	project    map[string]string
	want       string
}

func checkOrigins(t *testing.T, cases []originCase) {
	t.Helper()
	for _, test := range cases {
		if reason := reasonFor(t, test.project, test.file); reason != test.want {
			t.Errorf("%s: got %q, want %q", test.name, reason, test.want)
		}
	}
}

func projectWith(file, text string, others ...string) map[string]string {
	project := houseProject(file, text)
	for index := 0; index+1 < len(others); index += 2 {
		project[others[index]] = others[index+1]
	}
	return project
}

const demoBody = `<title>CodeMirror: Sassy mode</title><link rel=stylesheet href="../../doc/docs.css"><script src="../../lib/codemirror.js"></script>`

func TestDialectDemoPages(t *testing.T) {
	reason := "This file is part of a copy of CodeMirror. Check upstream before editing the copy."
	checkOrigins(t, []originCase{
		{"demo of a dialect", "web/editor/mode/css/sassy.html", projectWith("web/editor/mode/css/sassy.html", demoBody), reason},
		{"page of the project's own mode", "web/editor/mode/css/sassy.html", projectWith("web/editor/mode/css/sassy.html", "<title>Editor</title>"), ""},
	})
}

const viewerPage = "<!--\nCopyright 2012 Mozilla Foundation\n-->\n<html><script src=\"viewer.mjs\" type=\"module\"></script></html>"

func TestReleasedViewerAndManual(t *testing.T) {
	const manual = "<html><h1>Weave Manual</h1><p>Copyright &#169; 2008 Lantern Software Center Ltd</p></html>"
	const edited = "public/viewer/viewer.html"
	viewer := strings.Replace(viewerPage, "<html>", "<html><title>PDF.js viewer</title><button data-l10n-id=\"print\"></button><button class=\"toggle-button\"></button><button><span data-l10n-id=\"ok\">OK</span></button>", 1)
	const licence = "Copyright (c) 2008 Lantern Software Center Ltd\nAll rights reserved.\n"
	checkOrigins(t, []originCase{
		{"released viewer", "public/viewer/viewer.html", projectWith("public/viewer/viewer.html", viewer, "public/viewer/viewer.mjs.map", "{}"), viewerReason},
		{"viewer that the team renamed", edited, projectWith(edited, strings.Replace(viewer, "PDF.js viewer", "Harbor viewer", 1), "public/viewer/viewer.mjs.map", "{}"), ""},
		{"viewer with a button of the team", edited, projectWith(edited, viewer+"<button id=\"send\">Send</button>", "public/viewer/viewer.mjs.map", "{}"), ""},
		{"viewer with a picture of the team", edited, projectWith(edited, viewer+"<img src=\"logo.png\">", "public/viewer/viewer.mjs.map", "{}"), ""},
		{"viewer built from source", "public/viewer/viewer.html", projectWith("public/viewer/viewer.html", viewer), ""},
		{"manual of a released tool", "xml/weave/manual.html", projectWith("xml/weave/manual.html", manual, "xml/weave/copying.txt", licence, "xml/weave/weave.jar", "x"), manualReason},
		{"manual without the released archive", "xml/weave/manual.html", projectWith("xml/weave/manual.html", manual, "xml/weave/copying.txt", licence), ""},
	})
}

const bundled = "<html>\n<head>\n<title>Todo</title>\n<link rel=\"shortcut icon\" href=\"a.png\"></head>\n<body><div id=\"app\"></div>\n<script src=\"bundle.js\"></script></body>\n</html>"

const standalone = "//go:build ignore\n\npackage main\n"

var packedCode = strings.Repeat("function paint(a){a.b();a.c();if(a){a.d();a.e()}}", 40)

func TestBuiltPages(t *testing.T) {
	const stamped = `<html><script src="paint.js?build=1455"></script></html>`
	checkOrigins(t, []originCase{
		{"bundler page", "public/todo/index.html", projectWith("public/todo/index.html", bundled, "public/todo/bundle.js", "x", "public/todo/bundle.js.map", "{}"), injectedReason},
		{"hand-written page beside a bundle", "public/todo/index.html", projectWith("public/todo/index.html", strings.ReplaceAll(bundled, "></head>", ">\n</head>"), "public/todo/bundle.js", "x", "public/todo/bundle.js.map", "{}"), ""},
		{"short page typed on one line beside a bundle", "public/todo/index.html", projectWith("public/todo/index.html", strings.ReplaceAll(bundled, "\n", ""), "public/todo/bundle.js", "x", "public/todo/bundle.js.map", "{}"), ""},
		{"stamped release", "release/current/index.html", projectWith("release/current/index.html", stamped, "release/current/paint.js", packedCode), stampedReason},
		{"own page about releases", "web/releases/index.html", projectWith("web/releases/index.html", stamped, "web/releases/paint.js", "showReleases();\n"), ""},
		{"cache buster outside a release", "web/index.html", projectWith("web/index.html", stamped, "web/paint.js", packedCode), ""},
		{"written by a Go generator", "web/pages/Help.vue", projectWith("web/pages/Help.vue", "<template><img></template>", "source/generate_help.go", standalone+`	os.WriteFile("../web/pages/Help.vue", b, 0o644)`), writtenReason},
		{"version updated in place", "web/pages/Help.vue", projectWith("web/pages/Help.vue", "<template><img></template>", "source/gen.go", standalone+`	b, _ := os.ReadFile("../web/pages/Help.vue")
	os.WriteFile("../web/pages/Help.vue", b, 0o644)`), ""},
		{"started when absent", "web/pages/Help.vue", projectWith("web/pages/Help.vue", "<template><img></template>", "source/gen.go", standalone+`	if os.IsNotExist(err) { return }
	os.WriteFile("../web/pages/Help.vue", b, 0o644)`), ""},
		{"write that is commented out", "web/pages/Help.vue", projectWith("web/pages/Help.vue", "<template><img></template>", "source/gen.go", standalone+`	// os.WriteFile("../web/pages/Help.vue", b, 0o644)`), ""},
		{"part of the server", "web/pages/Help.vue", projectWith("web/pages/Help.vue", "<template><img></template>", "source/genesis.go", `	os.WriteFile("../web/pages/Help.vue", b, 0o644)`), ""},
		{"only read by a Go program", "web/pages/Help.vue", projectWith("web/pages/Help.vue", "<template><img></template>", "source/generate_help.go", standalone+`	os.ReadFile("../web/pages/Help.vue")`), ""},
	})
}

func TestConvertedPrintedAndFilledPages(t *testing.T) {
	const source = "# Getting ready\n\nRead [the plan](plan.md) of the **harbor** first.\n\n![Map](map.png)\n\n| Key | Use |\n|---|---|\n| `port` | Where it listens |\n\n## Check the port\n"
	const converted = `<html><h1 id="getting-ready">Getting ready</h1><p>Read <a href="plan.html">the plan</a> of the <b>harbor</b> first.</p><img src="map.png"><table><tr><th>Key</th><th>Use</th></tr><tr><td><code>port</code></td><td>Where it listens</td></tr></table><h2 id="check-the-port">Check the port</h2></html>`
	printed := []string{`<div class="picker">`, `<div class="tab">`, `<input type="radio">`, `<label>tab</label>`, `<span>one</span>`, `<div class="skins">`, `</div>`}
	script := ""
	for _, line := range printed {
		script += "print('" + line + "')\n"
	}
	const template = "<html>\n<head>\n<title>Api docs</title>\n<meta charset=\"utf-8\">\n<link href=\"ui.css\">\n</head>\n<div id=\"ui\"></div>\n<script>\n{{ spec }}\n</script>\n</html>\n"
	filled := strings.ReplaceAll(template, "{{ spec }}", "const spec = 1;")
	generator := `render("api-template.html"); out.write(text)`
	checkOrigins(t, []originCase{
		{"converted Markdown", "help/ready.html", projectWith("help/ready.html", converted, "help/ready.md", source), convertedReason},
		{"page typed beside its notes", "help/ready.html", projectWith("help/ready.html", strings.ReplaceAll(converted, ` id="check-the-port"`, ""), "help/ready.md", source), ""},
		{"page with other words than its notes", "help/ready.html", projectWith("help/ready.html", strings.ReplaceAll(converted, "Read", "Do not open"), "help/ready.md", source), ""},
		{"headings only", "help/ready.html", projectWith("help/ready.html", `<html><h1 id="about">About</h1><p>We ship.</p></html>`, "help/ready.md", "# About\n"), ""},
		{"printed by a script", "src/emoji-picker.html", projectWith("src/emoji-picker.html", strings.Join(printed, "\n")+"\n", "tools/generate-emoji-picker.py", script), printedReason},
		{"edited after printing", "src/emoji-picker.html", projectWith("src/emoji-picker.html", "<p>ours</p>\n"+strings.Join(printed, "\n"), "tools/generate-emoji-picker.py", script), ""},
		{"filled template", "docs/api.html", projectWith("docs/api.html", filled, "docs/api-template.html", template, "tools/generate_docs.py", generator), filledReason},
		{"page that people go on to write", "docs/api.html", projectWith("docs/api.html", filled, "docs/api-template.html", template, "tools/generate_docs.py", generator+"\nname = input('Name')"), ""},
		{"copy of a template that nothing fills", "docs/api.html", projectWith("docs/api.html", filled, "docs/api-template.html", template), ""},
	})
}

func TestCapturedAndScreenshotPages(t *testing.T) {
	const captured = `<html><link rel="stylesheet" href="/img/t0.css"><img></html>`
	const card = "<!-- Source of docs/card.png (preview). Render: open it and take a screenshot. -->\n<html></html>"
	const saved = "<!-- saved from url=(0030)https://files.example.com/share -->\n<html></html>"
	checkOrigins(t, []originCase{
		{"captured sample", "docs/pages/0321/share.html", projectWith("docs/pages/0321/share.html", captured, "docs/pages/0503/get.html", saved), capturedReason},
		{"docs whose stylesheet a build writes", "docs/pages/share.html", projectWith("docs/pages/share.html", captured), ""},
		{"docs beside a saved page elsewhere", "docs/pages/share.html", projectWith("docs/pages/share.html", captured, "docs/research/get.html", saved), ""},
		{"sample data export", "scripts/sample-legacy-data/a/summary.html", projectWith("scripts/sample-legacy-data/a/summary.html", captured), capturedReason},
		{"page whose stylesheet is here", "docs/pages/share.html", projectWith("docs/pages/share.html", captured, "docs/pages/get.html", saved, "public/img/t0.css", "a{}"), ""},
		{"published docs site", "docs/pages/share.html", projectWith("docs/pages/share.html", captured, "docs/pages/get.html", saved, "docs/index.html", "<html></html>"), ""},
		{"test server page", "test/leaks/index.html", projectWith("test/leaks/index.html", captured), ""},
		{"page beside its server", "docs/demo/share.html", projectWith("docs/demo/share.html", captured, "docs/demo/get.html", saved, "docs/demo/server.js", "serve();"), ""},
		{"page the application serves", "web/share.html", projectWith("web/share.html", captured), ""},
		{"screenshot source", ".github/card.html", projectWith(".github/card.html", card, "docs/card.png", "x"), screenshotReason},
		{"note about a missing picture", ".github/card.html", projectWith(".github/card.html", card), ""},
	})
}

func TestDeclaredPackageExamples(t *testing.T) {
	const attributes = "packages/reader/** linguist-vendored\n"
	const upstream = `{"name":"@shop/reader","repository":"https://github.com/adamoss/reader.js"}`
	example := func(file, manifest string) map[string]string {
		return projectWith(file, "<html></html>", ".gitattributes", attributes, "packages/reader/package.json", manifest)
	}
	checkOrigins(t, []originCase{
		{"example of a declared package", "packages/reader/examples/hooks.html", example("packages/reader/examples/hooks.html", upstream), linguistReason},
		{"source of that package", "packages/reader/src/book.js", example("packages/reader/src/book.js", upstream), ""},
		{"package taken back by a later line", "packages/reader/examples/hooks.html", projectWith("packages/reader/examples/hooks.html", "<html></html>", ".gitattributes", attributes+"packages/reader/examples/** -linguist-vendored\n", "packages/reader/package.json", upstream), ""},
		{"folder marked for statistics only", "packages/reader/examples/hooks.html", example("packages/reader/examples/hooks.html", `{"name":"reader"}`), ""},
	})
}

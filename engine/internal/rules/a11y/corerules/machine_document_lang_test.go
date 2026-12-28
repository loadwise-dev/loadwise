package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMissingLangOnMachineDocuments(t *testing.T) {
	const simple = `<html><body><script>window.location = "https://example.org/help";</script></body></html>`
	const catalog = `{% load i18n %}
        {# This file is only used for translation #}
        <html><span>{% trans "Save" %}</span><span>{% trans "Open" %}</span></html>`
	const redirect = "public/404.html"
	const script = `var route = window.location
        route.replace(route.protocol + '//' + route.hostname + '/?/' + route.pathname.slice(1) + route.hash)`
	const fallback = `<!doctype html><html><head><meta charset="utf-8"><title>Single Page Apps for GitHub Pages</title>
        <script type="text/javascript">
        // https://github.com/rafgraph/spa-github-pages
        var keep = window.location.origin.endsWith('.github.io') ? 1 : 0
        ` + script + `
        </script></head><body></body></html>`
	const verification = "static/engine_1098abdc1076fedc.html"
	const marker = `<html><head><meta charset="utf-8"></head><body>Verification: 1098abdc1076fedc</body></html>`
	const background = "app/background/index.html"
	const shell = `<!doctype html><html><head><meta charset="utf-8">
        <script>global.isBackground = true; startWorker();</script></head><body></body></html>`
	const runtime = "public/sdk/runtime/index.html"
	const loader = `<html><body><script type="module" src="bootstrap.js"></script></body></html>`
	const editor = "static/writer/editor.html"
	const bundled = `<html><head><link rel="canonical" href="https://writer.example/">
        <script src="lib/writer.min.js?v=1"></script></head><body class="editor"></body></html>`
	for _, sample := range []struct {
		name, path, text, missing, want string
	}{
		{"static redirect", "help.html", simple, "", "no title"},
		{"redirect with BOM", "help.html", "\uFEFF" + simple, "", "no title"},
		{"redirect text", "help.html", strings.Replace(simple, "</body>", "Continue</body>", 1), "", ""},
		{"redirect expression", "help.html", strings.Replace(simple, ";", "+ location.search;", 1), "", "no title"},
		{"redirect comment", "help.html", strings.Replace(simple, "window.", "// window.", 1), "", "no title"},
		{"translation catalog", "templates/i18n.html", catalog, "", "translation"},
		{"translated page", "templates/i18n.html", strings.Replace(catalog, "only", "also", 1), "", ""},
		{"rendered control", "templates/i18n.html", strings.Replace(catalog, "<html>", "<html><input>", 1), "", ""},
		{"routing fallback", redirect, fallback, "", "redirect"},
		{"visible fallback text", redirect, strings.Replace(fallback, "<body>", "<body>Not found", 1), "", ""},
		{"fallback link", redirect, strings.Replace(fallback, "<body>", `<body><a href="/">Home</a>`, 1), "", ""},
		{"commented replacement", redirect, strings.Replace(fallback, "route.replace", "// route.replace", 1), "", ""},
		{"other receiver", redirect, strings.Replace(fallback, "route.replace", "text.replace", 1), "", ""},
		{"unrelated code", redirect, strings.Replace(fallback, script, "showMessage()", 1), "", ""},
		{"renders before redirect", redirect, strings.Replace(fallback, "window.location.origin.endsWith('.github.io') ? 1 : 0", "showMessage()", 1), "", ""},
		{"other script", redirect, strings.Replace(fallback, "</head>", "<script>showMessage()</script></head>", 1), "", ""},
		{"ordinary entry", "public/home.html", fallback, "", ""},
		{"verification", verification, marker, "", "verification"},
		{"other marker", verification, strings.Replace(marker, "1098", "9999", 1), "", ""},
		{"user content", verification, strings.Replace(marker, "</body>", " More</body>", 1), "", ""},
		{"normal page", "static/index.html", marker, "", ""},
		{"background worker", background, shell, "", "no title"},
		{"main window", "app/main/index.html", shell, "", "no title"},
		{"commented marker", background, strings.Replace(shell, "global", "//global", 1), "", "no title"},
		{"visible fallback", background, strings.Replace(shell, "</body>", "Wait</body>", 1), "", ""},
		{"runtime", runtime, loader, "", "runtime"},
		{"incomplete runtime", runtime, loader, "mono-config.json", "nothing but scripts"},
		{"application mount", runtime, strings.Replace(loader, "<script", "<div id='app'></div><script", 1), "", ""},
		{"distributed library", editor, bundled, "", "library"},
		{"missing notice", editor, bundled, "NOTICE.txt", ""},
		{"missing license", editor, bundled, "LICENSE", ""},
		{"missing bundle", editor, bundled, "writer.min.js", ""},
		{"custom page", editor, strings.Replace(bundled, "</body>", "Open editor</body>", 1), "", ""},
		{"unrelated library", editor, strings.Replace(bundled, "writer.min", "other.min", 1), "", ""},
		{"local editor", editor, strings.Replace(bundled, "writer.example", "local.example", 1), "", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			const root = "/app/"
			file := root + sample.path
			files := map[string]string{root + "package.json": "{}", file: sample.text}
			for asset, text := range map[string]string{
				"public/sdk/runtime/dotnet.wasm":      "wasm",
				"public/sdk/runtime/mono-config.json": "{}",
				"public/sdk/runtime/bootstrap.js":     "export {}",
				"static/writer/LICENSE":               "license",
				"static/writer/NOTICE.txt":            "Dependencies included in the distributed Writer library",
				"static/writer/lib/writer.min.js":     "start()",
			} {
				if sample.missing == "" || !strings.HasSuffix(asset, sample.missing) {
					files[root+asset] = text
				}
			}
			document := template.TemplateDocument(file, sample.text, template.DialectHTML, nil)
			for _, finding := range CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
				if finding.RuleID() != "a11y-html-missing-lang" {
					continue
				}
				reason := finding.String("contextualReason")
				if (reason == "") != (sample.want == "") || !strings.Contains(reason, sample.want) {
					t.Errorf("got context %q, want %q", reason, sample.want)
				}
				return
			}
			t.Fatal("missing language finding")
		})
	}
}

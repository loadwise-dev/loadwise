package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMissingLangOnMachineDocuments(t *testing.T) {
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
		{"verification", verification, marker, "", "verification"},
		{"other marker", verification, strings.Replace(marker, "1098", "9999", 1), "", ""},
		{"user content", verification, strings.Replace(marker, "</body>", " More</body>", 1), "", ""},
		{"normal page", "static/index.html", marker, "", ""},
		{"background worker", background, shell, "", "background"},
		{"main window", "app/main/index.html", shell, "", ""},
		{"commented marker", background, strings.Replace(shell, "global", "//global", 1), "", ""},
		{"visible fallback", background, strings.Replace(shell, "</body>", "Wait</body>", 1), "", ""},
		{"runtime", runtime, loader, "", "runtime"},
		{"incomplete runtime", runtime, loader, "mono-config.json", ""},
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

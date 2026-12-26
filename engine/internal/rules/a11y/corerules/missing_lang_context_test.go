package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMissingLangContext(t *testing.T) {
	const shell = `<html><head><title>Ledger</title></head><body><div id="app"></div><script src="/src/boot.js"></script></body></html>`
	const untitled = `<html><body><div id="tiles"></div><script>paintTiles()</script></body></html>`
	const readable = `<html><head><title>Opening hours</title></head><body><p>Closed on Sunday.</p><script src="x.js"></script></body></html>`
	const i18n = `i18n.on("languageChanged", code => document.documentElement.setAttribute("lang", code))`
	manifest := func(script string) string { return `{"scripts": {"docs": "` + script + `"}}` }
	for _, sample := range []struct {
		name, path, page string
		files            map[string]string
		contextual       bool
	}{
		{"untitled rig", "layout/index.html", untitled, nil, true},
		{"untitled with text", "layout/index.html", strings.Replace(untitled, "</div>", "Loading</div>", 1), nil, false},
		{"untitled with label", "layout/index.html", strings.Replace(untitled, `id="tiles"`, `aria-label="Tiles"`, 1), nil, false},
		{"untitled server slot", "layout/index.html", `<html><body th:utext="${content}"><script>run()</script></body></html>`, nil, false},
		{"untitled bundle shell", "index.html", strings.Replace(shell, "<title>Ledger</title>", "", 1), nil, false},
		{"shell", "index.html", shell, nil, false},
		{"shell with language code", "index.html", shell, map[string]string{"src/locale/setup.ts": i18n}, true},
		{"shell with head helper", "index.html", shell, map[string]string{"src/App.vue": `useHead({ htmlAttrs: { lang: locale } })`}, true},
		{"injected bundle shell", "src/index.html", `<html><head><title>Ledger</title></head><body><ledger-root></ledger-root></body></html>`, map[string]string{"src/locale/setup.ts": i18n}, true},
		{"injected shell, no language", "src/index.html", `<html><head><title>Ledger</title></head><body><ledger-root></ledger-root></body></html>`, nil, false},
		{"textless without mount", "src/index.html", `<html><head><title>Ledger</title></head><body><div></div></body></html>`, map[string]string{"src/locale/setup.ts": i18n}, false},
		{"language only read", "index.html", shell, map[string]string{"src/a.ts": `const lang = document.documentElement.lang == "de"`}, false},
		{"language code in a test", "index.html", shell, map[string]string{"src/a.test.ts": i18n}, false},
		{"page with its own text", "index.html", readable, map[string]string{"src/a.ts": i18n}, false},
		{"demo folder", "kit/__demo__/index.html", readable, nil, true},
		{"end-to-end folder", "apps/web-test-e2e/view/index.html", readable, nil, true},
		{"demo file name", "kit/demo.html", readable, nil, false},
		{"script output", "site/reference/index.html", readable, map[string]string{"package.json": manifest("apidoc -i lib -o site/reference")}, true},
		{"script output elsewhere", "site/about.html", readable, map[string]string{"package.json": manifest("apidoc -i lib -o site/reference")}, false},
		{"script input", "site/about.html", readable, map[string]string{"package.json": manifest("html-minify -i site")}, false},
		{"blank folder guard", "cache/index.html", "<html>\n<head>\n<title></title>\n</head>\n<body>\n&nbsp;\n</body>\n</html>", nil, true},
		{"empty root", "public/frame.html", "<!DOCTYPE html>\n<html></html>\n", nil, true},
		{"titled blank page", "public/frame.html", "<html><head><title>Loading</title></head><body></body></html>", nil, false},
		{"empty build template", "src/index.html", `<html><head><meta charset="utf-8"></head><body></body></html>`, nil, false},
		{"blank with server slot", "cache/index.html", "<html><body>{{ content }}</body></html>", nil, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			const root = "/work/"
			files := map[string]string{root + "package.json": "{}", root + sample.path: sample.page}
			for name, text := range sample.files {
				files[root+name] = text
			}
			document := template.TemplateDocument(root+sample.path, sample.page, template.DialectHTML, nil)
			var reasons []string
			for _, finding := range CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
				if finding.RuleID() == "a11y-html-missing-lang" {
					reasons = append(reasons, finding.String("contextualReason"))
				}
			}
			if len(reasons) != 1 || (reasons[0] != "") != sample.contextual {
				t.Errorf("got reasons %q, want one finding with contextual=%v", reasons, sample.contextual)
			}
		})
	}
}

type countingScanFiles struct {
	vfs.FS
	scan  *rule.Scan
	reads map[string]int
}

func (files countingScanFiles) LoadwiseScan() *rule.Scan { return files.scan }

func (files countingScanFiles) ReadFile(path string) (string, bool) {
	files.reads[path]++
	return files.FS.ReadFile(path)
}

func TestPackageLanguageSearchRunsOncePerScan(t *testing.T) {
	const source = "/work/src/boot.ts"
	for _, sample := range []struct {
		shares bool
		reads  int
	}{{true, 1}, {false, 2}} {
		files := countingScanFiles{
			FS:    vfstest.FromMap(map[string]string{"/work/package.json": "{}", source: "startApp()"}, true),
			scan:  &rule.Scan{SharesDiskAnswers: sample.shares},
			reads: map[string]int{},
		}
		for _, page := range []string{"/work/index.html", "/work/admin.html"} {
			if packageSetsDocumentLanguage(files, page) {
				t.Errorf("%s: no source sets the language", page)
			}
		}
		if files.reads[source] != sample.reads {
			t.Errorf("shared=%v: read the source %d times, want %d", sample.shares, files.reads[source], sample.reads)
		}
	}
}

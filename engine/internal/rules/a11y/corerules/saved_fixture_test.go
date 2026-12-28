package corerules

import (
	"path"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFixedArtworkSource(t *testing.T) {
	const artwork = "/r/posts/_asset_sources/campaign/poster.html"
	const stage = `<!doctype html><html><head><link rel="stylesheet" href="theme.css"></head><body>
        <div class="stage " style="width:980px;height:1240px"><img src="assets/cover.png"></div>
        <script src="draw.js"></script></body></html>`
	const alt = "a11y-img-missing-alt"
	for _, sample := range []struct {
		file, source, rule string
		contextual         bool
	}{
		{artwork, stage, alt, true},
		{artwork, stage, "a11y-html-missing-lang", true},
		{"/r/public/_asset_sources/campaign/poster.html", stage, alt, false},
		{"/r/posts/campaign/poster.html", stage, alt, false},
		{artwork, strings.Replace(stage, "980px", "100%", 1), alt, false},
		{artwork, strings.Replace(stage, "<img", `<img role="button"`, 1), alt, false},
		{artwork, strings.Replace(stage, "<img", "<button>Go</button><img", 1), alt, false},
		{artwork, strings.Replace(stage, "</body>", "<p>More</p></body>", 1), alt, false},
		{artwork, strings.Replace(stage, "</div>", `</div><div>Details<img src="details.png"></div>`, 1), alt, false},
		{artwork, strings.Replace(stage, "</div>", `<div><span>Caption</span></div></div>`, 1), alt, true},
	} {
		files := vfstest.FromMap(map[string]string{"/r/.git/HEAD": "main", sample.file: sample.source}, true)
		document := template.TemplateDocument(sample.file, sample.source, template.DialectHTML, nil)
		found := false
		for _, finding := range CheckMarkupInFileSystem(files, document) {
			if finding.RuleID() == sample.rule {
				found = true
				if reason := finding.String("contextualReason"); (reason != "") != sample.contextual {
					t.Errorf("%s %s got %q, want contextual %v", sample.file, sample.rule, reason, sample.contextual)
				}
			}
		}
		if !found {
			t.Errorf("lost %s for %s", sample.rule, sample.file)
		}
	}
}

func TestBundledPluginPageRequiresProvenance(t *testing.T) {
	const notice = "<!-- Copyright (c) 2021, Example Tools. See LICENSE for details. -->"
	const legacy = "<!DOCTYPE HTML PUBLIC \"Example\">\r\n<!--\r\nCopyright (c) 2010, Example Tools.\r\nFor licensing see terms.\r\n-->"
	const page = "<html><body></body></html>"
	const base = "/app/public/editor"
	for _, scenario := range []struct {
		name, root, markup, missing string
		contextual                  bool
	}{
		{"bundled dialog", base, legacy + page, "", true},
		{"static asset", "/app/static/js/editor", notice + page, "", true},
		{"local dialog", base, page, "", false},
		{"credit only", base, "<!-- Copyright Example Tools -->" + page, "", false},
		{"license outside notice", base, "<!-- Copyright Example Tools --><!-- LICENSE -->" + page, "", false},
		{"notice in body", base, "<html><body>" + notice + "</body></html>", "", false},
		{"local source", "/app/src/editor", notice + page, "", false},
		{"unbundled", base, notice + page, "editor.js", false},
		{"no plugin", base, notice + page, "plugin.js", false},
		{"no license", base, notice + page, "LICENSE.md", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			plugin := scenario.root + "/plugins/format"
			name := plugin + "/dialogs/options.html"
			content := map[string]string{"/app/package.json": "{}", name: scenario.markup}
			for _, asset := range []string{scenario.root + "/editor.js", plugin + "/plugin.js", plugin + "/LICENSE.md"} {
				if path.Base(asset) != scenario.missing {
					content[asset] = "asset"
				}
			}
			document := template.TemplateDocument(name, scenario.markup, template.DialectHTML, nil)
			for _, finding := range CheckMarkupInFileSystem(vfstest.FromMap(content, true), document) {
				if finding.RuleID() == "a11y-html-missing-lang" {
					if reason := finding.String("contextualReason"); (reason != "") != scenario.contextual {
						t.Errorf("contextual reason %q, want contextual %v", reason, scenario.contextual)
					}
					return
				}
			}
			t.Fatal("lost the language finding")
		})
	}
}

func TestScriptHtmlSamplesRequireActiveTestReader(t *testing.T) {
	const title = "<title>Typography test page</title>"
	const credit = "<p>Adapted from the international type archive.</p>"
	const page = "<html><head>" + title + "</head><body>" + credit + "</body></html>"
	const header = "/* Local rendering tests */\n"
	const read = `const input = fs.readFileSync(path.join(__dirname, "./data/type.html"))`
	const directory = "/app/scripts"
	for _, scenario := range []struct {
		name, folder, markup, source string
		contextual                   bool
	}{
		{"sample", directory, page, header + read, true},
		{"active sibling", directory, page, header + strings.Replace(read, "type.html", "other.html", 1), true},
		{"contact credit", directory, strings.Replace(page, credit, `<blockquote><a href="mailto:author@example.org">Author</a></blockquote>`, 1), header + read, true},
		{"ordinary template", directory, strings.Replace(page, title, "<title>Invoice</title>", 1), header + read, false},
		{"without attribution", directory, strings.Replace(page, credit, "", 1), header + read, false},
		{"public", "/app/public/scripts", page, header + read, false},
		{"runtime", "/app/src", page, header + read, false},
		{"non-test script", directory, page, read, false},
		{"disabled", directory, page, header + "// " + read, false},
		{"disabled block", directory, page, header + "/*\n" + read + "\n*/", false},
		{"different folder", directory, page, header + strings.Replace(read, "data", "templates", 1), false},
		{"missing input", directory, page, header + strings.Replace(read, "type.html", "missing.html", 1), false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			name := scenario.folder + "/data/type.html"
			files := vfstest.FromMap(map[string]string{
				"/app/package.json":                  "{}",
				name:                                 scenario.markup,
				scenario.folder + "/data/other.html": page,
				scenario.folder + "/render.js":       scenario.source,
			}, true)
			document := template.TemplateDocument(name, scenario.markup, template.DialectHTML, nil)
			for _, finding := range CheckMarkupInFileSystem(files, document) {
				if finding.RuleID() == "a11y-html-missing-lang" {
					if got := finding.String("contextualReason"); (got != "") != scenario.contextual {
						t.Errorf("contextual reason %q, want contextual %v", got, scenario.contextual)
					}
					return
				}
			}
			t.Fatal("lost the language finding")
		})
	}
}

func TestGeneratedEmailNeedsOutputPathAndMJMLStructure(t *testing.T) {
	const style = `<style>.mj-outlook-group-fix { width:100% !important; }</style>`
	const column = `<div class="mj-column-per-100 mj-outlook-group-fix">`
	const page = `<html lang="en"><head>` + style + `</head><body>` + column + `<img src="{{ avatar }}"></div></body></html>`
	for _, scenario := range []struct {
		folder, markup string
		contextual     bool
	}{
		{"templates/generated_html", page, true},
		{"generated-html", page, true},
		{"templates", page, false},
		{"public/generated_html", page, false},
		{"templates/generated_html", strings.Replace(page, style, "", 1), false},
		{"templates/generated_html", strings.Replace(page, column, "<div>", 1), false},
		{"templates/generated_html", strings.Replace(page, column, "<!--"+column+"--><div>", 1), false},
	} {
		name := "/app/" + scenario.folder + "/welcome.html"
		files := vfstest.FromMap(map[string]string{"/app/package.json": "{}", name: scenario.markup}, true)
		document := template.TemplateDocument(name, scenario.markup, template.DialectHTML, nil)
		found := false
		for _, finding := range CheckMarkupInFileSystem(files, document) {
			if finding.RuleID() == "a11y-img-missing-alt" {
				found = true
				if got := finding.String("contextualReason"); (got != "") != scenario.contextual {
					t.Errorf("%s: contextual reason %q, want contextual %v", name, got, scenario.contextual)
				}
			}
		}
		if !found {
			t.Errorf("lost image finding for %s", name)
		}
	}
}

func TestSavedHtmlFixtureNeedsBothPageAndTestEvidence(t *testing.T) {

	const page = `<!doctype html><html lang="en"><head><title>News Today</title></head><body><a href="/read"><button>Read</button></a><img alt="Logo" src="./News Today_files/logo.png"></body></html>`
	const parserTest = `it.each(["article.html"])("parses a page", file => parse(readFileSync(path.join(__dirname, "html", file), "utf8")))`
	const testFile = "/app/src/parse.test.ts"

	for _, scenario := range []struct {
		name, page, reader, script string
		contextual                 bool
	}{
		{"saved input", page, testFile, parserTest, true},
		{"public page", page, "/app/public/parse.test.ts", parserTest, false},
		{"static page", page, "/app/static/parse.test.ts", parserTest, false},
		{"live page", strings.Replace(page, "./News Today_files/", "/assets/", 1), testFile, parserTest, false},
		{"unrelated assets", strings.Replace(page, "./News Today_files/", "./Other_files/", 1), testFile, parserTest, false},
		{"no reader", page, testFile, "", false},
		{"another page", page, testFile, strings.Replace(parserTest, "article.html", "other.html", 1), false},
		{"another folder", page, testFile, strings.Replace(parserTest, "html\", file", "other\", file", 1), false},
		{"runtime reader", page, "/app/src/serve.ts", parserTest, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			directory := path.Dir(scenario.reader)
			pageFile := directory + "/html/article.html"
			files := vfstest.FromMap(map[string]string{"/app/package.json": "{}", pageFile: scenario.page, scenario.reader: scenario.script}, true)
			document := template.TemplateDocument(pageFile, scenario.page, template.DialectHTML, nil)
			for _, finding := range CheckMarkupInFileSystem(files, document) {
				if finding.RuleID() != "a11y-nested-interactive" {
					continue
				}
				if got := finding.String("contextualReason"); (got != "") != scenario.contextual {
					t.Errorf("contextual reason %q, want contextual %v", got, scenario.contextual)
				}
				return
			}
			t.Fatal("lost the nested-interactive finding")
		})
	}
}

package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func expectPageReason(t *testing.T, name string, files map[string]string, page, ruleID string, contextual bool) {
	t.Helper()
	var reasons []string
	document := template.TemplateDocument(page, files[page], template.DialectHTML, nil)
	for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
		if finding.RuleID() == ruleID {
			reasons = append(reasons, finding.String("contextualReason"))
		}
	}
	if len(reasons) != 1 || (reasons[0] != "") != contextual {
		t.Errorf("%s: reasons %q, want one with a reason %v", name, reasons, contextual)
	}
}

func TestQuasarPageLanguage(t *testing.T) {
	const page = "<!DOCTYPE html>\n<html><head><title>a</title></head><body><!-- quasar:entry-point --></body></html>"
	for name, sample := range map[string]struct {
		dependency, config string
		contextual         bool
	}{
		"built by Quasar":     {`@quasar/app-vite`, `export default {}`, true},
		"attributes disabled": {`@quasar/app-vite`, `export default { framework: { config: { lang: { noHtmlAttrs: true } } } }`, false},
		"another tool":        {`vite`, `export default {}`, false},
	} {
		expectPageReason(t, name, map[string]string{
			"/app/package.json":     `{"devDependencies":{"` + sample.dependency + `":"1"}}`,
			"/app/quasar.config.js": sample.config,
			"/app/index.html":       page,
		}, "/app/index.html", "a11y-html-missing-lang", sample.contextual)
	}
}

func TestImageLabelledByAPageScript(t *testing.T) {
	const page = `<body><svg role="img" data-i18n-aria="demo"></svg><script src="i18n.js"></script></body>`
	for name, sample := range map[string]struct {
		write      string
		contextual bool
	}{
		"writes the label":      {`node.setAttribute('aria-label', t(node.getAttribute('data-i18n-aria')))`, true},
		"writes the text alone": {`node.textContent = t(node.getAttribute('data-i18n-aria'))`, false},
	} {
		expectPageReason(t, name, map[string]string{
			"/site/page.html": page,
			"/site/i18n.js":   `document.querySelectorAll('[data-i18n-aria]').forEach((node) => { ` + sample.write + ` })`,
		}, "/site/page.html", "a11y-svg-image-missing-name", sample.contextual)
	}
}

func TestEditorSourceTextarea(t *testing.T) {
	const scripts = `<link rel="stylesheet" href="a.css"><script src="editormd.js"></script>`
	for name, sample := range map[string]struct {
		build      string
		contextual bool
	}{
		"Editor.md takes the box": {`editormd("box", {})`, true},
		"built on another box":    {`editormd("other", {})`, false},
	} {
		plain := scripts + `<body><div id="box"><textarea style="display:none"></textarea></div><script>` + sample.build + `</script></body>`
		expectPageReason(t, name, map[string]string{"/site/page.html": plain}, "/site/page.html", "a11y-missing-form-label", sample.contextual)
	}
}

func TestPrintStylesheetHidesNoDialog(t *testing.T) {
	for name, sample := range map[string]struct {
		media      string
		contextual bool
	}{
		"for the screen": {``, true},
		"for print only": {` media="print"`, false},
	} {
		expectPageReason(t, name, map[string]string{
			"/site/page.html": `<head><link rel="stylesheet" href="a.css"` + sample.media + `></head><body><div class="modal"><h2>a</h2></div><h4>b</h4></body>`,
			"/site/a.css":     `.modal { display: none; }`,
		}, "/site/page.html", "a11y-heading-level-skipped", sample.contextual)
	}
}

// A root address in a folder without a package must not become a relative path, which stops the whole page.
func TestRootScriptAddressOutsideAPackage(t *testing.T) {
	expectPageReason(t, "no package", map[string]string{
		"/site/page.html": `<body><svg role="img" data-i18n-aria="demo"></svg><script src="/js/i18n.js"></script></body>`,
	}, "/site/page.html", "a11y-svg-image-missing-name", false)
}

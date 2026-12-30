package corerules

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestImmediateRedirect(t *testing.T) {
	const refresh = `<meta http-equiv="refresh" content="0; url=./index.html">`
	for _, sample := range []struct {
		head, body string
		contextual bool
	}{
		{refresh, "", true},
		{refresh, "<body></body>", true},
		{refresh, "<body>Redirecting</body>", true},
		{refresh, "<body><a href='/'>Continue</a></body>", true},
		{refresh + "<title>Welcome</title>", "", true},
		{`<meta http-equiv="refresh" content="5; url=./index.html">`, "", false},
		{`<meta http-equiv="refresh" content="0">`, "", false},
	} {
		source := "<html><head>" + sample.head + "</head>" + sample.body + "</html>"
		finding := missingLangFinding("index.html", source)
		if finding == nil || (findingReason(finding) != "") != sample.contextual {
			t.Errorf("unexpected lang context for %s", source)
		}
	}
}

func TestEmptyBackgroundDocumentLang(t *testing.T) {
	const bridge = "pages/MessageBridge/index.html"
	const hidden = "pages/AudioOffscreen/index.html"
	for _, sample := range []struct {
		path, title, body string
		contextual        bool
	}{
		{bridge, "Message bridge", "", true},
		{hidden, "Audio offscreen", "<!-- Only hosts a worker. -->", true},
		{bridge, "Message bridge", "<div id='app'></div>", false},
		{hidden, "Audio offscreen", "Running", false},
		{bridge, "Message bridge", "<!-- Internal -->Hello<!-- UI -->", false},
		{"pages/Profile/index.html", "Message bridge", "", false},
		{bridge, "Profile", "", false},
		{hidden, "Message bridge", "", false},
	} {
		source := `<!doctype html><html><head><meta charset="utf-8" /><title>` + sample.title + "</title></head><body>" + sample.body + "</body></html>"
		finding := missingLangFinding(sample.path, source)
		if finding == nil || (findingReason(finding) != "") != sample.contextual {
			t.Errorf("unexpected language context for %s: %s", sample.path, source)
		}
	}
}

func missingLangFinding(file string, source string) *rule.Finding {
	document := template.TemplateDocument(file, source, template.DialectHTML, nil)
	for _, finding := range CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == "a11y-html-missing-lang" {
			return finding
		}
	}
	return nil
}

func findingReason(finding *rule.Finding) string {
	if finding == nil {
		return ""
	}
	return finding.String("contextualReason")
}

func TestInlineScriptLangAddsContextualReasonWithoutSuppressing(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{"head literal", `<html><head><script>document.documentElement.lang = 'fr';</script></head><body><p>Bonjour</p></body></html>`},
		{"spaced property", `<html><head><script>document.documentElement. /* locale */ lang = 'fr';</script></head><body>Bonjour</body></html>`},
		{"literal property", `<html><head><script>document['documentElement']['lang'] = 'fr';</script></head><body>Bonjour</body></html>`},
		{"literal method", `<html><head><script>document.documentElement['setAttribute']('LANG', 'fr');</script></head><body>Bonjour</body></html>`},
		{"setAttribute literal", `<html><head><script>document.documentElement.setAttribute('lang', 'fr-CA');</script></head><body><p>Bonjour</p></body></html>`},
		{"body start iife", `<html><body><script>(() => { document.documentElement.lang = "ja"; })();</script><p>Hello</p></body></html>`},
		{"function iife with fallback", `<html><body><script>(function () { var locale = new URLSearchParams(location.search).get('lng'); if (!locale) { try { locale = localStorage.getItem('lng'); } catch (_) {} } if (!locale) locale = navigator.language || 'en-US'; document.documentElement.lang = locale; })();</script><p>Hi</p></body></html>`},
		{"redirect guard before lang", `<html><head><script>(function () { function ok() { return true; } if (!ok()) { window.location.href = '/not-compatible.html'; return; } var locale = navigator.language || 'en-US'; document.documentElement.lang = locale; })();</script></head><body>Hi</body></html>`},
		{"initialized variable", `<html><head><script>const locale = 'pt-BR'; document.documentElement.lang = locale;</script></head><body>Oi</body></html>`},
		{"literal fallback", `<html><head><script>let locale; locale = locale || 'en'; document.documentElement.lang = locale;</script></head><body>Hi</body></html>`},
		{"nested function return ignored", `<html><head><script>(function () { function helper() { if (Math.random() > 0.5) return 'a'; return 'b'; } document.documentElement.lang = 'en'; })();</script></head><body>Hi</body></html>`},
		{"empty explicit lang", `<html lang=""><head><script>document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
	}
	for _, testCase := range cases {
		finding := missingLangFinding("page.html", testCase.source)
		if finding == nil {
			t.Errorf("%s: missing-lang finding was suppressed", testCase.name)
			continue
		}
		if findingReason(finding) != inlineScriptLanguageReason {
			t.Errorf("%s: contextualReason = %q", testCase.name, findingReason(finding))
		}
	}
}

func TestInlineScriptLangLeavesUnprovenPagesAlone(t *testing.T) {
	cases := []struct {
		name   string
		file   string
		source string
	}{
		{"string only", "page.html", `<html><head><script>const sample = "document.documentElement.lang = 'en'";</script></head><body>Hi</body></html>`},
		{"comment only", "page.html", `<html><head><script>/* document.documentElement.lang = 'en'; */</script></head><body>Hi</body></html>`},
		{"external script", "page.html", `<html><head><script src="lang.js">document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
		{"module script", "page.html", `<html><head><script type="module">document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
		{"json script", "page.html", `<html><head><script type="application/json">{"lang":"en"}</script></head><body>Hi</body></html>`},
		{"deferred script", "page.html", `<html><head><script defer>document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
		{"unguarded early return", "page.html", `<html><head><script>(function () { return; document.documentElement.lang = 'en'; })();</script></head><body>Hi</body></html>`},
		{"early return without redirect", "page.html", `<html><head><script>if (ready) return; document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
		{"conditional assignment", "page.html", `<html><head><script>if (ready) document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
		{"dynamic property", "page.html", `<html><head><script>document.documentElement[lang] = 'en';</script></head><body>Hi</body></html>`},
		{"optional method", "page.html", `<html><head><script>document.documentElement?.['setAttribute']('lang', 'en');</script></head><body>Hi</body></html>`},
		{"different target", "page.html", `<html><head><script>document['body']['lang'] = 'en';</script></head><body>Hi</body></html>`},
		{"late body script", "page.html", `<html><body><p>Hi</p><script>document.documentElement.lang = 'en';</script></body></html>`},
		{"shadowed document", "page.html", `<html><head><script>var document = { documentElement: {} }; document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
		{"missing fallback", "page.html", `<html><head><script>let locale; document.documentElement.lang = locale;</script></head><body>Hi</body></html>`},
		{"invalid language", "page.html", `<html><head><script>document.documentElement.lang = 'english';</script></head><body>Hi</body></html>`},
		{"async iife", "page.html", `<html><head><script>(async () => { document.documentElement.lang = 'en'; })();</script></head><body>Hi</body></html>`},
		{"jsx file name", "App.tsx", `<html><head><script>document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`},
		{"two html roots", "page.html", `<html><head><script>document.documentElement.lang = 'en';</script></head><body>Hi</body></html><html><body>Other</body></html>`},
		{"if with else", "page.html", `<html><head><script>let x = 'en'; if (ready) x = 'de'; else x = stored; document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"several statements in a branch", "page.html", `<html><head><script>let x = 'en'; if (ready) { ready = false; x = stored; } document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"assignment in a condition", "page.html", `<html><head><script>let x = 'en'; if (x = stored) ready = true; document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"assignment in try", "page.html", `<html><head><script>let x = 'en'; try { x = stored; } catch (error) {} document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"assignment in a loop", "page.html", `<html><head><script>let x = 'en'; for (const item of list) x = item; document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"loop target", "page.html", `<html><head><script>let x = 'en'; for (x of list) {} document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"assignment in switch", "page.html", `<html><head><script>let x = 'en'; switch (mode) { case 1: x = stored; } document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"compound assignment", "page.html", `<html><head><script>let x = 'en'; x += suffix; document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"increment", "page.html", `<html><head><script>let x = 'en'; x++; document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"array destructuring", "page.html", `<html><head><script>let x = 'en'; [x] = list; document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"object destructuring", "page.html", `<html><head><script>let x = 'en'; ({ x } = options); document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"destructuring declaration", "page.html", `<html><head><script>var x = 'en'; var { x } = options; document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"nested function", "page.html", `<html><head><script>let x = 'en'; function load() { x = stored; } load(); document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"invoked function reassigns outer", "page.html", `<html><head><script>let x = 'en'; (() => { x = stored; })(); document.documentElement.lang = x;</script></head><body>Hi</body></html>`},
		{"parameter shadows a proven variable", "page.html", `<html><head><script>const x = 'en'; (function (x) { document.documentElement.lang = x; })(stored);</script></head><body>Hi</body></html>`},
	}
	for _, testCase := range cases {
		finding := missingLangFinding(testCase.file, testCase.source)
		if finding == nil {
			t.Errorf("%s: expected a missing-lang finding", testCase.name)
			continue
		}
		if findingReason(finding) != "" {
			t.Errorf("%s: unexpected contextualReason %q", testCase.name, findingReason(finding))
		}
	}
}

func TestInlineScriptLangPreservesFixtureContextAndOtherLangRules(t *testing.T) {
	fixture := missingLangFinding("src/fixtures/page.html", `<html><head><script>document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`)
	if fixture == nil {
		t.Fatal("fixture page lost its missing-lang finding")
	}
	if findingReason(fixture) != "HTML fixture for tests; verify whether this document is served to users." {
		t.Errorf("fixture contextualReason = %q", findingReason(fixture))
	}

	invalid := template.TemplateDocument("page.html", `<html lang="en_US"><head><script>document.documentElement.lang = 'en';</script></head><body>Hi</body></html>`, template.DialectHTML, nil)
	var sawInvalid bool
	for _, finding := range CheckMarkupInFileSystem(nil, invalid) {
		if finding.RuleID() == "a11y-html-missing-lang" {
			t.Fatal("an invalid explicit lang must stay on a11y-html-invalid-lang")
		}
		if finding.RuleID() == "a11y-html-invalid-lang" {
			sawInvalid = true
		}
	}
	if !sawInvalid {
		t.Fatal("expected a11y-html-invalid-lang for en_US")
	}
}

func TestInlineScriptLangCorpusSpotCheck(t *testing.T) {
	corpusRoot := os.Getenv("LOADWISE_CORPUS_ROOT")
	if corpusRoot == "" {
		t.Skip("set LOADWISE_CORPUS_ROOT to run corpus spot check")
	}
	cases := []struct {
		rel    string
		expect string
	}{
		{"lobe-chat/apps/desktop/index.html", inlineScriptLanguageReason},
		{"lobe-chat/apps/desktop/popup.html", inlineScriptLanguageReason},
		{"lobe-chat/apps/workbench/index.html", inlineScriptLanguageReason},
		{"lobe-chat/public/_dangerous_local_dev_proxy.html", ""},
		{"actual/packages/api/e2e/harness.html", ""},
		{"PeerTube/client/src/index.html", ""},
		{"PeerTube/client/src/standalone/videos/test-embed.html", ""},
		{"PeerTube/client/src/standalone/videos/embed.html", ""},
		{"juice-shop/frontend/src/assets/private/threejs-demo.html", ""},
		{"immich/web/src/app.html", ""},
		{"Ghost/ghost/core/server/views/maintenance.html", ""},
		{"Ghost/ghost/test/utils/fixtures/admin-build/index.html", "HTML fixture for tests; verify whether this document is served to users."},
		{"n8n/packages/nodes-base/nodes/SpreadsheetFile/test/spreadsheet.html", "HTML fixture for tests; verify whether this document is served to users."},
	}
	for _, tc := range cases {
		full := filepath.Join(corpusRoot, filepath.FromSlash(tc.rel))
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("read %s: %v", tc.rel, err)
		}
		finding := missingLangFinding(full, string(data))
		if finding == nil {
			t.Errorf("%s: missing-lang finding was suppressed", tc.rel)
			continue
		}
		if got := findingReason(finding); got != tc.expect {
			t.Errorf("%s: contextualReason = %q, want %q", tc.rel, got, tc.expect)
		}
	}
}

package markupscan

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestRenderBlockingScripts(t *testing.T) {
	for _, test := range []struct {
		name, text string
		count      int
		contextual bool
	}{
		{"shell", `<!doctype html><html><head><script src="a"></script></head></html>`, 1, true},
		{"implicit body", `<head><meta><script src="a" type=" TEXT/JAVASCRIPT "></script><div></div><script src="b"></script>`, 1, false},
		{"playground", `<html><head><title>My playground</title><script src="./playground/x"></script></head></html>`, 1, true},
		{"flags", `<head><script src="a" async></script><script src="b" nomodule></script><script src="c" type="module"></script><script src="d" defer></script></head>`, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			document := template.TemplateDocument("index.html", test.text, template.DialectHTML, nil)
			findings := RenderBlockingScriptFindings(document)
			if len(findings) != test.count {
				t.Fatalf("got %d findings, want %d", len(findings), test.count)
			}
			for _, finding := range findings {
				if _, ok := finding.Get("contextualReason"); ok != test.contextual {
					t.Fatalf("unexpected contextualReason on %v", finding)
				}
			}
		})
	}
}

func TestModuleEntryBlockedByHeadScript(t *testing.T) {
	const setup = `<script src="/setup.js"></script>`
	const container = `<div id="view"></div>`
	const module = `<script type="module" src="/main.js"></script>`
	const body = container + module
	const basePath = `<script src="/{{ prefix }}/assets/boot.js" type="text/javascript"></script>`
	for _, test := range []struct {
		name, head, body string
		count            int
		confirmed        bool
	}{
		{"entry", setup, body, 1, true},
		{"templated path", basePath + setup, "<noscript>Enable JS</noscript>" + body, 2, true},
		{"unknown url", `<script src="{{ url }}"></script>`, body, 1, false},
		{"inline data", `<script src="data:text/javascript,1"></script>`, body, 1, false},
		{"deferred", `<script src="/setup.js" defer></script>`, body, 0, false},
		{"playground", "<title>UI Playground</title>" + setup, body, 1, false},
		{"no container", setup, module, 1, false},
		{"no module", setup, container, 1, false},
		{"classic body", setup, container + setup, 1, false},
		{"inline module", setup, container + `<script type="module">start()</script>`, 1, false},
		{"data module", setup, container + `<script type="module" src=" DaTa:text/javascript,1"></script>`, 1, false},
		{"fragment module", setup, container + `<script type="module" src="#entry"></script>`, 1, false},
		{"remote module", setup, container + `<script type="module" src="https://cdn.example.com/app.js"></script>`, 1, true},
		{"server rendered", setup, `<div id="view"><p>Ready</p></div>` + module, 1, false},
		{"reversed", setup, module + container, 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := "<!doctype html><html><head>\n" + test.head + "</head><body>" + test.body + "</body></html>"
			findings, _ := ScanPerfMarkup("index.html", text)
			if len(findings) != test.count {
				t.Fatalf("got %d findings, want %d", len(findings), test.count)
			}
			for _, finding := range findings {
				if (finding.String("confidence") == "confirmed") != test.confirmed {
					t.Fatalf("unexpected confidence on %v", finding)
				}
				if test.confirmed && (finding.String("confidenceReason") != evidence.BlockedModuleEntry || finding.String("message") != blockedEntryMessage) {
					t.Fatalf("missing parser barrier evidence or ordering guidance on %v", finding)
				}
			}
		})
	}
}

func TestSvelteOmittedAttributes(t *testing.T) {
	text := `<svelte:head>🌎<script src={null}></script><script src={url} defer={false}></script><script src={url} async={flag}></script></svelte:head>`
	document := template.TemplateDocument("app.svelte", text, template.DialectSvelte, nil)
	findings := RenderBlockingScriptFindings(document)
	if len(findings) != 1 || findings[0].Column() != 44 {
		t.Fatalf("expected only second script, got %v", findings)
	}
}

func TestPerfMarkupFiles(t *testing.T) {
	for file, want := range map[string]bool{
		"/app/A.VUE": true, "/app/a.svelte": true, "/app/.vue": false, "/app/.svelte": false,
		"/app/Index.html": true, "/app/src/app.html": true, "/app/app.html": false,
	} {
		if got := IsPerfMarkupFile(file); got != want {
			t.Errorf("IsPerfMarkupFile(%q) = %v, want %v", file, got, want)
		}
	}
}

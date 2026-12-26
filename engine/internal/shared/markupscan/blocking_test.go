package markupscan

import (
	"testing"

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

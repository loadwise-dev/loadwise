package corerules_test

import "testing"

func TestViewportTagsReplacedByLaterOnes(t *testing.T) {
	const zoom = "a11y-viewport-zoom-disabled"
	const fixed = `<meta name="viewport" content="width=device-width, user-scalable=no">`
	const free = `<meta name="viewport" content="width=device-width">`
	page := func(head string) string {
		return `<html><head><title>Hi</title>` + head + `</head><body><p>Hi</p></body></html>`
	}
	const shell = "/p/index.html"
	checkProjects(t, []projectExample{
		onePage("later tag", zoom, page(fixed+free), true),
		onePage("earlier tag", zoom, page(free+fixed), false),
		onePage("django branches", zoom, page(`{% if mobile %}`+fixed+`{% else %}`+free+`{% endif %}`), false),
		onePage("handlebars branches", zoom, page(`{{#if mobile}}`+fixed+`{{else}}`+free+`{{/if}}`), false),
		onePage("php branches", zoom, page(`<?php if ($mobile): ?>`+fixed+`<?php else: ?>`+free+`<?php endif; ?>`), false),
		{"web app with a desktop shell", shell, zoom, map[string]string{
			shell:             page(fixed),
			"/p/package.json": `{"scripts":{"dev":"vite","build":"vite build","deploy":"vercel deploy"},"devDependencies":{"electron":"40.0.0"}}`,
			"/p/src/main.ts":  `import { BrowserWindow } from 'electron'; new BrowserWindow().loadFile('dist/index.html');`,
		}, false},
	})
}

func TestPagesNobodyReads(t *testing.T) {
	const lang = "a11y-html-missing-lang"
	const lorem = `<html><head><title>Lorem</title></head><body><p>Lorem ipsum</p></body></html>`
	probe, article := "/p/public/akamai/sureroute-test-object.html", "/p/public/akamai/network.html"
	const guide = "/p/public/help/domain-verification.html"
	checkProjects(t, []projectExample{
		{"network probe", probe, lang, map[string]string{probe: lorem}, true},
		{"article about verification", guide, lang, map[string]string{guide: `<html><head><title>Help</title></head><body><h1>How to verify your domain</h1></body></html>`}, false},
		{"purge input", "/p/templates/purgecss-home/full.html", lang, map[string]string{"/p/templates/purgecss-home/full.html": lorem, "/p/package.json": "{}"}, true},
		{"article about the purge tool", "/p/docs/purgecss/index.html", lang, map[string]string{"/p/docs/purgecss/index.html": lorem, "/p/package.json": "{}"}, false},
		{"folder of the purge tool", "/p/templates/purgecss/index.html", lang, map[string]string{"/p/templates/purgecss/index.html": lorem, "/p/package.json": "{}"}, false},
		{"documented samples", "/p/docs/purgecss-samples/index.html", lang, map[string]string{"/p/docs/purgecss-samples/index.html": lorem, "/p/package.json": "{}"}, false},
		{"article", article, lang, map[string]string{article: lorem}, false},
		onePage("redirect with a colon", lang, `<html><head><meta http-equiv="Refresh" content="0:URL=https://example.com"><title>Moving</title></head><body><p>Moving</p></body></html>`, true),
	})
}

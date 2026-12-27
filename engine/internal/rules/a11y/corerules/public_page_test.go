package corerules_test

import (
	"strings"
	"testing"
)

const altRule = "a11y-img-missing-alt"

func publicFiles(page, source string, others map[string]string) map[string]string {
	files := inRepository(map[string]string{page: source, "/p/package.json": `{"name":"shop"}`})
	for name, text := range others {
		files[name] = text
	}
	return files
}

func TestCordovaStarterPage(t *testing.T) {
	const page, zoomRule = "/p/cordova/www/index.html", "a11y-viewport-zoom-disabled"
	const starter = "<!DOCTYPE html>\n<!-- Licensed to the Apache Software Foundation (ASF) -->\n" +
		`<html><head><meta name="viewport" content="user-scalable=no, initial-scale=1, maximum-scale=1, minimum-scale=1, width=device-width">` +
		`<link rel="stylesheet" type="text/css" href="css/index.css"><title>Hello World</title></head><body><div class="app"><h1>Apache Cordova</h1>` +
		`<div id="deviceready" class="blink"><p class="event listening">Connecting to Device</p><p class="event received">Device is Ready</p></div></div>` +
		`<script type="text/javascript" src="cordova.js"></script><script type="text/javascript" src="js/index.js"></script></body></html>`
	const lastScript = `<script type="text/javascript" src="js/index.js">`
	checkProjects(t, []projectExample{
		pageAt("unchanged starter", page, langRule, starter, true),
		pageAt("zoom limit of the starter", page, zoomRule, starter, true),
		pageAt("zoom limit the team wrote", page, zoomRule, strings.Replace(starter, "user-scalable=no, initial-scale=1, maximum-scale=1, minimum-scale=1", "initial-scale=1, maximum-scale=1", 1), false),
		pageAt("starter with a control", page, langRule, strings.Replace(starter, lastScript, `<div onclick="order()">Order</div>`+lastScript, 1), false),
		pageAt("starter with a list", page, langRule, strings.Replace(starter, lastScript, `<select id="shop"></select>`+lastScript, 1), false),
		pageAt("starter that loads the team's script", page, langRule, strings.Replace(starter, "js/index.js", "js/shop.js", 1), false),
		pageAt("retitled starter", page, langRule, strings.Replace(starter, "Hello World", "Shop", 1), false),
	})
}

func TestMaterialThemePartial(t *testing.T) {
	const page = "/p/docs/theme/partials/header.html"
	const notice = "<!--\n  Copyright (c) 2016-2019 Martin Donath <martin.donath@squidfunk.com>\n-->\n"
	const themeLogo = `<header><img src="{{ config.theme.logo | url }}" width="24"></header>`
	example := func(name, source, manifest string, contextual bool) projectExample {
		files := publicFiles(page, source, map[string]string{"/p/package.json": manifest})
		return projectExample{name, page, altRule, files, contextual}
	}
	checkProjects(t, []projectExample{
		example("upstream tag", notice+themeLogo, `{"name":"shop"}`, true),
		example("tag the team added", notice+`<header><img src="/shop.png"></header>`, `{"name":"shop"}`, false),
		example("banner the team keeps in its own setting", notice+`<header><img src="{{ config.extra.banner }}"></header>`, `{"name":"shop"}`, false),
		example("logo with a class of the team", notice+`<header><img class="shop-logo" src="{{ config.theme.logo | url }}"></header>`, `{"name":"shop"}`, false),
		example("the theme's own repository", notice+themeLogo, `{"name":"mkdocs-material"}`, false),
		example("no author notice", themeLogo, `{"name":"shop"}`, false),
	})
}

func TestCopiedDrawioPage(t *testing.T) {
	const page = "/p/src/static/cdn/drawio/teams.html"
	const markup = `<html><head><title>Flowchart Maker &amp; Online Diagram Software</title></head><body><img src="a.png"></body></html>`
	editor := map[string]string{"/p/src/static/cdn/drawio/js/diagramly/EditorUi.js": "x"}
	checkProjects(t, []projectExample{
		{"copy served as is", page, altRule, publicFiles(page, markup, editor), true},
		{"the team's own page of that name", page, altRule, publicFiles(page, strings.Replace(markup, "Flowchart Maker", "Our teams", 1), editor), false},
		{"no editor beside it", page, altRule, publicFiles(page, markup, nil), false},
		{"the editor's own repository", "/p/src/main/webapp/teams.html", altRule, publicFiles("/p/src/main/webapp/teams.html", markup,
			map[string]string{"/p/src/main/webapp/js/diagramly/EditorUi.js": "x"}), false},
		{"page the team added", "/p/src/static/cdn/drawio/shop.html", altRule, publicFiles("/p/src/static/cdn/drawio/shop.html", markup, editor), false},
	})
}

func TestClaudeDesignExport(t *testing.T) {
	const page = "/p/design/App.dc.html"
	const markup = `<html><head><script src="./support.js"></script></head><body><x-dc><img src="a.png"></x-dc></body></html>`
	const runtime = "// GENERATED from dc-runtime/src/*.ts — do not edit.\n"
	checkProjects(t, []projectExample{
		{"export with its runtime", page, altRule, publicFiles(page, markup, map[string]string{"/p/design/support.js": runtime}), true},
		{"page that never loads the runtime", page, altRule, publicFiles(page, strings.Replace(markup, `<script src="./support.js"></script>`, "", 1),
			map[string]string{"/p/design/support.js": runtime}), false},
		{"own support script", page, altRule, publicFiles(page, markup, map[string]string{"/p/design/support.js": "init()"}), false},
	})
}

func TestSkillPages(t *testing.T) {
	const viewer, clickRule = "/p/skills/skill-creator/eval-viewer/viewer.html", "a11y-clickable-non-interactive"
	const markup = `<html lang="en"><head><title>Eval Review</title></head><body><div class="grades-toggle" onclick="toggleGrades()">Grades</div></body></html>`
	example := func(name, source string, others map[string]string, contextual bool) projectExample {
		return projectExample{name, viewer, clickRule, publicFiles(viewer, source, others), contextual}
	}
	const generator, marketplace = "/p/skills/skill-creator/eval-viewer/generate_review.py", "/p/.claude-plugin/marketplace.json"
	checkProjects(t, []projectExample{
		example("published review viewer", markup, map[string]string{generator: "x"}, true),
		example("plugin of another publisher", markup, map[string]string{generator: "x", marketplace: `{"name": "shop"}`}, true),
		example("control the team added", strings.Replace(markup, "toggleGrades()", "exportGrades()", 1), map[string]string{generator: "x"}, false),
		example("the repository that publishes the skill", markup, map[string]string{generator: "x", marketplace: `{"name": "anthropic-agent-skills"}`}, false),
		example("viewer without its generator", markup, nil, false),
	})
}

func TestCapturedPage(t *testing.T) {
	const page = "/p/docs/pages/login.html"
	const markup = `<html><head><link rel="stylesheet" href="/css/site.css"><script src="/js/core.js"></script></head><body><a href="/account.php?action=login">Log in</a><img src="a.png"></body></html>`
	checkProjects(t, []projectExample{
		{"asks for files the project lacks", page, altRule, publicFiles(page, markup, nil), true},
		{"the project holds one", page, altRule, publicFiles(page, markup, map[string]string{"/p/docs/js/core.js": "x"}), false},
		{"served from a static folder", page, altRule, publicFiles(page, markup, map[string]string{"/p/static/css/site.css": "x"}), false},
		{"outside documentation", "/p/web/login.html", altRule, publicFiles("/p/web/login.html", markup, nil), false},
		{"demo of an unbuilt library", page, altRule, publicFiles(page,
			strings.Replace(markup, "/js/core.js", "../dist/core.js", 1), nil), false},
		{"page that climbs out of its folder", page, altRule, publicFiles(page,
			strings.Replace(markup, "/js/core.js", "../../src/core.js", 1), nil), false},
		{"application folder named doc", "/p/www/doc/index.html", altRule, publicFiles("/p/www/doc/index.html", markup, nil), false},
		{"styles and scripts a build writes", page, altRule, publicFiles(page, strings.Replace(markup, "/account.php?action=login", "/account", 1), nil), false},
		{"server page of another host", page, altRule, publicFiles(page, strings.Replace(markup, "/account.php", "https://shop.example/account.php", 1), nil), false},
		{"the project answers the server page", page, altRule, publicFiles(page, markup, map[string]string{"/p/web/account.php": "x"}), false},
		{"style in another part of the project", page, altRule, publicFiles(page, markup, map[string]string{"/p/backend/public/css/site.css": "x"}), false},
		{"base that moves the references", page, altRule, publicFiles(page, strings.Replace(markup, "<head>", `<head><base href="/shop/">`, 1), nil), false},
		{"one missing file", page, altRule, publicFiles(page,
			strings.Replace(markup, `<script src="/js/core.js"></script>`, "", 1), nil), false},
	})
}

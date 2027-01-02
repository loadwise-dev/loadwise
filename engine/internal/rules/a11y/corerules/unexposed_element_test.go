package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// shownFor counts the findings of one rule that are shown by default.
func shownFor(files map[string]string, file, ruleID string) (shown, all int) {
	dialect := template.DialectHTML
	switch {
	case strings.HasSuffix(file, ".vue"):
		dialect = template.DialectVue
	case strings.HasSuffix(file, ".svelte"):
		dialect = template.DialectSvelte
	}
	document := template.TemplateDocument(file, files[file], dialect, nil)
	for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
		if finding.RuleID() == ruleID {
			all++
			if finding.String("contextualReason") == "" {
				shown++
			}
		}
	}
	return shown, all
}

type reachCase struct {
	name, rule, file string
	files            map[string]string
	shown            bool
}

func TestPositiveTabindexOnUnreachableElements(t *testing.T) {
	const html, jsx = "/app/index.html", "/app/Page.tsx"
	const ruleID = "a11y-positive-tabindex"
	page := func(body string) string {
		return "<html><body>" + body + "</body></html>"
	}
	for _, sample := range []struct {
		file, source string
		contextual   bool
	}{
		{html, page(`<div inert><button tabindex="2">Go</button></div>`), true},
		{html, page(`<div inert="false"><button tabindex="2">Go</button></div>`), true},
		{html, page(`<div id="box" inert="false"><button tabindex="2">Go</button></div><script>box.inert = false</script>`), false},
		{html, page(`<button tabindex="2">Go</button>`), false},
		{jsx, `const Page = () => <div inert={false}><button tabIndex={2}>Go</button></div>`, false},
		{jsx, `const Page = () => <div inert={busy}><button tabIndex={2}>Go</button></div>`, false},
		{html, page(`<input type="hidden" tabindex="3">`), true},
		{html, page(`<input type="HIDDEN" tabindex="3">`), true},
		{html, page(`<input type="text" tabindex="3">`), false},
		{html, page(`<input type="hidden" id="field" tabindex="3"><script>field.type = "text"</script>`), false},
		{html, page(`<input type="hidden" id="field" tabindex="3"><button onclick="field.type='text'">Show</button>`), false},
		{html, `<input type="hidden" tabindex="3">`, false},
		{jsx, `const Page = () => <input type={kind} tabIndex={3} />`, false},
	} {
		expectContext(t, map[string]string{sample.file: sample.source}, sample.file, ruleID, sample.contextual)
	}
}

func TestElementsNobodyReachesAndNamesGivenElsewhere(t *testing.T) {
	const iframe, label = "a11y-iframe-missing-title", "a11y-missing-form-label"
	vue := func(markup, script string) map[string]string {
		return map[string]string{"/app/View.vue": "<template>" + markup + "</template>\n<script>" + script + "</script>"}
	}
	logout := func(script string) map[string]string {
		return map[string]string{
			"/app/lms/templates/out.html":  `<!DOCTYPE html><html lang="en"><body><div id="frames" style="visibility: hidden"><iframe src="/a"></iframe></div><script src="{% static 'js/out.js' %}"></script></body></html>`,
			"/app/lms/static/js/out.js":    script,
			"/app/lms/templates/.keep.txt": "",
			"/app/package.json":            "{}",
			"/app/.git/HEAD":               "ref: refs/heads/main",
		}
	}
	popup := func(script string) map[string]string {
		return map[string]string{
			"/app/popup.html": `<!DOCTYPE html><html lang="en"><head><style>p { margin: 0 }</style><link rel="stylesheet" href="popup.css"></head><body><label for="other">Other</label><input id="other"><input id="proxy" hidden><script src="popup.js"></script></body></html>`,
			"/app/popup.css":  `[hidden] { display: none !important; }`,
			"/app/popup.js":   script,
		}
	}
	action := func(body, use string) map[string]string {
		return map[string]string{
			"/app/package.json":     "{}",
			"/app/src/tooltip.ts":   "export function tooltip(node, content) {\n" + body + "\n}",
			"/app/src/Party.svelte": "<script>import { tooltip } from \"src/tooltip\";</script>\n<input type=\"checkbox\" " + use + ">",
		}
	}
	for _, sample := range []reachCase{
		{"inert frame", iframe, "/app/View.vue", vue(`<iframe src="/a" inert="true"></iframe>`, ""), false},
		{"inert ancestor", label, "/app/View.vue", vue(`<div inert><input type="text"></div>`, ""), false},
		{"script lifts inert", label, "/app/View.vue", vue(`<div inert><input type="text"></div>`, "el.inert = false"), true},
		{"bound inert", iframe, "/app/View.vue", vue(`<iframe src="/a" :inert="busy"></iframe>`, ""), true},
		{"Odoo invisible class", label, "/app/View.vue", vue(`<div class="o_invisible_modifier"><input type="text"></div>`, ""), false},
		{"Odoo class removed by script", label, "/app/View.vue", vue(`<div class="o_invisible_modifier"><input type="text"></div>`, "el.classList.remove('o_invisible_modifier')"), true},
		{"invisible ancestor", iframe, "/app/lms/templates/out.html", logout(`$("#frames").find("iframe").on("load", leave)`), false},
		{"script makes it visible", iframe, "/app/lms/templates/out.html", logout(`$("#frames")[0].style.visibility = "visible"`), true},
		{"the page's own script does not name it", iframe, "/app/lms/templates/out.html", logout(`window.location = "/"`), true},
		{"hidden attribute kept by style", label, "/app/popup.html", popup(`proxy = document.getElementById("proxy"); proxy.value = 1`), false},
		{"script shows the field", label, "/app/popup.html", popup(`document.getElementById("proxy").hidden = false`), true},
		{"action sets the name", label, "/app/src/Party.svelte", action(`node.setAttribute("aria-labelledby", id)`, `use:tooltip={{ label: "Pick" }}`), false},
		{"action without a label", label, "/app/src/Party.svelte", action(`node.setAttribute("aria-labelledby", id)`, `use:tooltip={{ text: "Pick" }}`), true},
		{"action only listens", label, "/app/src/Party.svelte", action(`node.addEventListener("focus", show)`, `use:tooltip={{ label: "Pick" }}`), true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			shown, all := shownFor(sample.files, sample.file, sample.rule)
			if all != 1 || (shown == 1) != sample.shown {
				t.Errorf("%d findings, %d shown", all, shown)
			}
		})
	}
}

func TestPagesThatAreNeverRead(t *testing.T) {
	const lang = "a11y-html-missing-lang"
	const office = `<!DOCTYPE html><html><head><script src="https://appsforoffice.microsoft.com/lib/1/hosted/office.js"></script></head><body> </body></html>`
	bundle := func(readme string) map[string]string {
		return map[string]string{
			"/app/.git/HEAD":                  "ref: refs/heads/main",
			"/app/design/README.md":           readme,
			"/app/design/project/colors.html": `<!DOCTYPE html><html><body><p>Green</p></body></html>`,
		}
	}
	for _, sample := range []reachCase{
		{"Office function file", lang, "/app/src/commands.html", map[string]string{"/app/src/commands.html": office}, false},
		{"Office task pane", lang, "/app/src/taskpane.html", map[string]string{"/app/src/taskpane.html": office}, true},
		{"command page that shows something", lang, "/app/src/commands.html", map[string]string{"/app/src/commands.html": strings.Replace(office, "<body> ", "<body><p>Pick a command</p>", 1)}, true},
		{"empty page of the project", lang, "/app/src/commands.html", map[string]string{"/app/src/commands.html": `<!DOCTYPE html><html><head><script src="/app.js"></script></head><body> </body></html>`}, true},
		{"handoff prototype", lang, "/app/design/project/colors.html", bundle("# READ THIS FIRST\n\nThis is a **handoff bundle** from Claude Design (claude.ai/design).\n"), false},
		{"own design folder", lang, "/app/design/project/colors.html", bundle("Our design system."), true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			shown, all := shownFor(sample.files, sample.file, sample.rule)
			if all != 1 || (shown == 1) != sample.shown {
				t.Errorf("%d findings, %d shown", all, shown)
			}
		})
	}
}

// Each of these looks like a hiding case and leaves somebody who meets the element.
func TestReasonsThatNeedEveryScriptAtHand(t *testing.T) {
	const iframe, label = "a11y-iframe-missing-title", "a11y-missing-form-label"
	page := func(head, body string, files map[string]string) map[string]string {
		pages := map[string]string{
			"/app/package.json": "{}", "/app/.git/HEAD": "ref: refs/heads/main",
			"/app/index.html": `<!DOCTYPE html><html lang="en"><head>` + head + `</head><body>` + body + `</body></html>`,
		}
		for name, text := range files {
			pages[name] = text
		}
		return pages
	}
	const frame = `<div id="box" style="visibility: hidden"><iframe src="/a"></iframe></div>`
	const dialog = `<div id="box" inert><input type="text"></div>`
	const kept = `<style>[hidden] { display: none !important; }</style>`
	const panel = `<section id="box" class="tab" hidden><input type="text"></section><p id="other" hidden></p>`
	single := func(file, text string) map[string]string {
		return map[string]string{"/app/package.json": "{}", file: text}
	}
	for _, sample := range []reachCase{
		{"whole page without scripts", iframe, "/app/index.html", page("", frame, nil), false},
		{"library beside it", iframe, "/app/index.html", page("", frame+`<script src="js/jquery-3.7.1.min.js"></script>`, nil), false},
		{"own minified script", iframe, "/app/index.html", page("", frame+`<script src="js/app.min.js"></script>`, nil), true},
		{"own script on another host", iframe, "/app/index.html", page("", frame+`<script src="https://static.example.com/app.js"></script>`, nil), true},
		{"module imported inline", iframe, "/app/index.html", page("", frame+`<script type="module">import "./app.js"</script>`, map[string]string{"/app/app.js": `box.style.visibility = "inherit"`}), true},
		{"module that is not followed", iframe, "/app/index.html", page("", frame+`<script type="module">import("./app.js")</script>`, nil), true},
		{"utility class shows it", iframe, "/app/index.html", page("", frame+`<script>box.classList.add("visible")</script>`, nil), true},
		{"partial page", iframe, "/app/part.html", single("/app/part.html", frame), true},
		{"partial page nobody can find it in", iframe, "/app/part.html", single("/app/part.html", `<div style="visibility: hidden"><iframe src="/a"></iframe></div>`), false},
		{"layout with a script block", iframe, "/app/part.html", single("/app/part.html", `<html lang="en"><body>`+frame+`{% block scripts %}{% endblock %}</body></html>`), true},
		{"computed style beside it", iframe, "/app/View.vue", single("/app/View.vue", `<template><div style="visibility: hidden" :style="look"><iframe src="/a"></iframe></div></template>`), true},

		{"inert page dialog", label, "/app/index.html", page("", dialog, nil), false},
		{"inert lifted through an object", label, "/app/index.html", page("", dialog+`<script>Object.assign(box, { inert: false })</script>`, nil), true},
		{"inert in a partial page", label, "/app/part.html", single("/app/part.html", dialog), true},
		{"inert element with an id in a component", label, "/app/View.vue", single("/app/View.vue", `<template>`+dialog+`</template>`), true},
		{"inert element handed to a composable", label, "/app/View.vue", single("/app/View.vue", `<template><div ref="box" inert><input type="text"></div></template><script setup>const box = ref(); useDialog(box)</script>`), true},
		{"inert element with an action", label, "/app/View.svelte", single("/app/View.svelte", `<div use:dialog inert><input type="text"></div>`), true},

		{"another element is shown", label, "/app/index.html", page(kept, panel+`<script>const other = document.getElementById("other"); other.hidden = false; document.querySelector("#box .note").hidden = false</script>`, nil), false},
		{"loop over the panels", label, "/app/index.html", page(kept, panel+`<script>document.querySelectorAll("section").forEach((part) => { part.hidden = part.id !== name })</script>`, nil), true},
		{"helper that shows an element", label, "/app/index.html", page(kept, panel+`<script>function show(node) { node.hidden = false } show(document.getElementById("box"))</script>`, nil), true},
		{"helper whose parameter hides a constant", label, "/app/index.html", page(kept, panel+`<script>const node = document.getElementById("other"); function show(node) { node.hidden = false } show(box)</script>`, nil), true},
		{"variable that receives a second element", label, "/app/index.html", page(kept, panel+`<script>let node = document.getElementById("other"); node = next(); node.hidden = false</script>`, nil), true},
		{"name computed for the lookup", label, "/app/index.html", page(kept, panel+"<script>document.getElementById(`${name}`).hidden = false</script>", nil), true},
		{"shown by its class", label, "/app/index.html", page(kept, panel+`<script>document.querySelector("section.tab").hidden = false</script>`, nil), true},
		{"shown with jQuery", label, "/app/index.html", page(kept, panel+`<script>$("#box").prop("hidden", false)</script>`, nil), true},
		{"shown under its global name", label, "/app/index.html", page(kept, panel+`<script>box.hidden = false</script>`, nil), true},

		{"Odoo class in a list of names", label, "/app/View.vue", single("/app/View.vue", `<template><div class="o_invisible_modifier"><input type="text"></div></template><script>const name = "o_invisible_modifier"; node.classList.toggle(name)</script>`), true},
		{"Odoo class removed by a linked script", label, "/app/index.html", page("", `<div class="o_invisible_modifier"><input type="text"></div><script src="app.js"></script>`, map[string]string{"/app/app.js": `$(".o_invisible_modifier").removeClass(hidden)`}), true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			shown, all := shownFor(sample.files, sample.file, sample.rule)
			if all != 1 || (shown == 1) != sample.shown {
				t.Errorf("%d findings, %d shown", all, shown)
			}
		})
	}
}

func TestActionsThatDoNotNameTheControl(t *testing.T) {
	for _, sample := range []struct {
		name, module, use string
		shown             bool
	}{
		{"names its element", `export const tip = (node, text) => { node.setAttribute("aria-label", text) }`, `use:tip={hint}`, false},
		{"names it through the host", `import { setTooltip } from "obsidian"; export function tip(node: HTMLElement, text: string) { setTooltip(node, text) }`, `use:tip={"Pick"}`, false},
		{"labels its own tip", `export function tip(node, text) { const box = document.createElement("div"); box.setAttribute("aria-label", text); node.after(box) }`, `use:tip={hint}`, true},
		{"host labels its own tip", `import { setTooltip } from "obsidian"; export function tip(node, text) { setTooltip(icon, text) }`, `use:tip={hint}`, true},
		{"no text", `export function tip(node, text) { node.setAttribute("aria-label", text) }`, `use:tip`, true},
		{"empty text", `export function tip(node, text) { node.setAttribute("aria-label", text) }`, `use:tip={""}`, true},
		{"empty label", `export function tip(node, options) { node.setAttribute("aria-label", options.label) }`, `use:tip={{ label: "" }}`, true},
		{"label in place", `export function tip(node, options) { node.setAttribute("aria-label", options.label) }`, `use:tip={{ label }}`, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			files := map[string]string{
				"/app/package.json": "{}", "/app/src/tip.ts": sample.module,
				"/app/src/View.svelte": "<script>import { tip } from \"./tip\";</script>\n<input type=\"checkbox\" " + sample.use + ">",
			}
			shown, all := shownFor(files, "/app/src/View.svelte", "a11y-missing-form-label")
			if all != 1 || (shown == 1) != sample.shown {
				t.Errorf("%d findings, %d shown", all, shown)
			}
		})
	}
}

func TestHandoffStatementNextToRealPages(t *testing.T) {
	const lang = "a11y-html-missing-lang"
	const statement = "# READ THIS FIRST\n\nThis is a **handoff bundle** from Claude Design (claude.ai/design).\n"
	for name, sample := range map[string]struct {
		readme, page string
		shown        bool
	}{
		"page of the bundle":                        {statement, "/app/design/project/ui/index.html", false},
		"nested project folder":                     {statement, "/app/design/project/project/index.html", false},
		"app built beside the bundle's pages":       {statement, "/app/design/index.html", true},
		"README that only tells where it came from": {"The look started as a handoff bundle from claude.ai/design.\n", "/app/design/project/index.html", true},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"/app/.git/HEAD": "ref: refs/heads/main", "/app/design/README.md": sample.readme, sample.page: `<!DOCTYPE html><html><body><p>Green</p></body></html>`}
			shown, all := shownFor(files, sample.page, lang)
			if all != 1 || (shown == 1) != sample.shown {
				t.Errorf("%d findings, %d shown", all, shown)
			}
		})
	}
}

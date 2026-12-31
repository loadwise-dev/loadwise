package source_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// markupEdit scans a markup file and returns it after the reviewed edit of its first finding of the rule, or "" when
// no edit is offered.
func markupEdit(t *testing.T, ruleID, name, text string) (fixed string, found bool) {
	t.Helper()
	project := sourcetest.NewProject(t, nil, map[string]string{name: text, "package.json": "{}"})
	loader := sourcetest.NewDiskLoader(project.Folder)
	absolute := filepath.ToSlash(filepath.Join(project.Folder, name))
	findings, _ := coreautofocustemplate.AnalyzeTemplateFile(osvfs.FS(), absolute, text, nil)
	build := source.BuildersWith(source.Options{Cwd: project.Folder, FS: osvfs.FS()})[ruleID]
	for _, finding := range findings {
		if finding.RuleID() != ruleID {
			continue
		}
		encoded, err := json.Marshal(finding)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := jsv.Parse(string(encoded))
		if err != nil {
			t.Fatal(err)
		}
		result := build(sitefix.Input{Finding: parsed.(*jsv.Object), File: loader.Load(absolute), Load: loader})
		if result == nil {
			return "", true
		}
		if !result.RequiresReview {
			t.Errorf("%s: the edit of %q needs no review", ruleID, text)
		}
		edits := []builderEdit{}
		for _, edit := range result.Edits {
			edits = append(edits, builderEdit{edit.Start, edit.End, edit.NewText})
		}
		return applied(text, edits), true
	}
	return "", false
}

func TestReviewedMarkupEdits(t *testing.T) {
	const (
		missingLanguage = "a11y-html-missing-lang"
		invalidLanguage = "a11y-html-invalid-lang"
		tabindex        = "a11y-positive-tabindex"
		viewport        = "a11y-viewport-zoom-disabled"
	)
	meta := func(content string) string {
		return "<head><meta data-copy=\"content='other'\" NAME=viewport CONTENT = '" + content + "'></head>\n"
	}
	cases := []struct{ rule, text, want string }{
		{missingLanguage, "<HTML XML:LANG='fr-CA'><body>Bonjour</body></HTML>",
			"<HTML lang='fr-CA' XML:LANG='fr-CA'><body>Bonjour</body></HTML>"},
		{missingLanguage, "<!doctype html>\r\n<html xml:lang=\"x-private\"><body></body></html>",
			"<!doctype html>\r\n<html lang=\"x-private\" xml:lang=\"x-private\"><body></body></html>"},
		{missingLanguage, "<html xml:lang=fr-CA><body></body></html>", "<html lang=fr-CA xml:lang=fr-CA><body></body></html>"},
		{invalidLanguage, "<!doctype html>\r\n<HTML DIR='ltr' LANG = 'en_US'></HTML>",
			"<!doctype html>\r\n<HTML DIR='ltr' LANG = 'en-US'></HTML>"},
		{invalidLanguage, "<html lang=es_419></html>", "<html lang=es-419></html>"},
		{invalidLanguage, "<html lang=\"pt_BR\" class=\"main\"></html>", "<html lang=\"pt-BR\" class=\"main\"></html>"},
		{tabindex, "<input TABINDEX = \" +4 \" aria-label=\"Search\" />\n<button tabindex=5>Continue</button>\n",
			"<input TABINDEX = \" 0 \" aria-label=\"Search\" />\n<button tabindex=5>Continue</button>\n"},
		{tabindex, "<button tabindex=5>Continue</button>", "<button tabindex=0>Continue</button>"},
		{viewport, meta("  USER-SCALABLE = NO, width=device-width"), meta("  width=device-width")},
		{viewport, meta("width=device-width, user-scalable=0,  viewport-fit=cover"),
			meta("width=device-width,  viewport-fit=cover")},
		{viewport, meta("WIDTH=device-width, initial-scale=1, user-scalable=no  "),
			meta("WIDTH=device-width, initial-scale=1  ")},
	}
	for _, test := range cases {
		if got, found := markupEdit(t, test.rule, "page.html", test.text); !found || got != test.want {
			t.Errorf("%s %q: found %v, edit %q, want %q", test.rule, test.text, found, got, test.want)
		}
	}
}

func TestAmbiguousMarkupGetsNoEdit(t *testing.T) {
	refused := func(rule, name string, texts ...string) {
		for _, text := range texts {
			if got, _ := markupEdit(t, rule, name, text); got != "" {
				t.Errorf("%s %s %q: offered %q", rule, name, text, got)
			}
		}
	}
	refused("a11y-html-invalid-lang", "index.html",
		`<html lang="en us"></html>`, `<html lang="zh_Hant_TW"></html>`, `<html lang="en_US "></html>`,
		`<html lang="en_US" xml:lang="en-GB"></html>`, `<html lang="en_US" LANG="en-GB"></html>`,
		`<html lang="en_US" v-cloak></html>`, `<html lang="en_US" *ngIf="visible"></html>`,
		`<html lang="en_US" x-data="options"></html>`, `<html lang="en_US"><body>{{ content }}</body></html>`,
		`<html lang="en_US"></html><html lang="fr"></html>`)
	refused("a11y-html-invalid-lang", "app.component.html", `<html lang="en_US"></html>`)
	refused("a11y-html-invalid-lang", "App.vue", `<template><html lang="en_US"></html></template>`)
	refused("a11y-html-invalid-lang", "App.svelte", `<html lang="en_US"></html>`)
	refused("a11y-html-missing-lang", "page.html",
		`<html><body>Bonjour</body></html>`, `<html xml:lang=""><body></body></html>`,
		`<html xml:lang="fr_CA"><body></body></html>`, `<html xml:lang="fr en"><body></body></html>`,
		`<html xml:lang="fr" xml:lang="en"><body></body></html>`, `<html xml:lang="{{ locale }}"><body></body></html>`,
		`<html xml:lang="fr" {...props}><body></body></html>`, `<html v-bind="attrs" xml:lang="fr"><body></body></html>`,
		`<html lang="" xml:lang="fr"><body></body></html>`, `<html lang="fr" xml:lang="fr"><body></body></html>`)
	refused("a11y-html-missing-lang", "app.component.html", `<html xml:lang="fr"><body></body></html>`)

	input := `<input tabindex="4" aria-label="Search">`
	refused("a11y-positive-tabindex", "page.html",
		`<input tabindex="0">`, `<input tabindex="-1">`, `<input tabindex="{{ order }}">`,
		`<input tabindex="4" tabindex="5">`, `<input type="h&#105;dden" tabindex="4">`, `<input disabled tabindex="4">`,
		`<input type="radio" tabindex="4">`, `<input tabindex=4/>`, `<div tabindex="4"></div>`, `<div inert>`+input+`</div>`,
		`<div hidden/>`+input, `<fieldset disabled>`+input+`</fieldset>`, `<div role="listbox">`+input+`</div>`,
		`<custom-widget>`+input+`</custom-widget>`, `<template>`+input+`</template>`,
		`<input tabindex="4" onkeydown="move()">`, input+`<script src="focus.js"></script>`,
		`<link rel="stylesheet" href="focus.css">`+input)

	meta := `<meta name="viewport" content="width=device-width, user-scalable=no">`
	content := func(old, replacement string) string { return strings.Replace(meta, old, replacement, 1) }
	zoom := func(added string) string { return content("user-scalable=no", added) }
	width := func(replacement string) string { return content("width=device-width, ", replacement) }
	refused("a11y-viewport-zoom-disabled", "index.html",
		zoom("user-scalable=no, maximum-scale=5"), zoom("user-scalable=no, width=320"),
		zoom("user-scalable=no, user-scalable=no"), zoom("user-scalable=no,"), zoom("user-scalable=false"),
		width(""), width("width=device-width; "), width("width=device-width, initial-scale, "),
		width("width=device-width, initial-scale={{ scale }}, "), width("width=device-width, initial-scale=&#49;, "),
		content(`name="viewport"`, `name="viewport" name="description"`),
		content("content=", `content="user-scalable=no" content=`), meta[:len(meta)-1], `<template>`+meta+`</template>`,
		meta+`<meta name="viewport" content="width=device-width">`,
		meta+`<meta name="viewp&#111;rt" content="width=device-width">`,
		meta+`<meta name="{{ metaName }}" content="width=device-width">`,
		`<meta name=viewport content=width=device-width,user-scalable=no>`)
	refused("a11y-viewport-zoom-disabled", "page.component.html", meta)

	refused("a11y-button-missing-type", "page.html", `<form action="/save"><button type="buton" onclick="validate()">Continue</button></form>`)
	refused("a11y-button-missing-type", "page.htm.j2", `<form><button onclick="validate()">Continue</button></form>`)
}

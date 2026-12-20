package coreautofocustemplate

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestOpeningTagEnd(t *testing.T) {
	cases := []struct {
		text     string
		tagStart int
		want     int
	}{
		{`<a href="x>y">z`, 0, 14},
		{`<a title='>' >`, 0, 14},
		{`<a href="x`, 0, -1},
		{`<a`, 0, -1},
		{`xx<b>`, 2, 5},
	}
	for _, testCase := range cases {
		if got := OpeningTagEnd(testCase.text, testCase.tagStart); got != testCase.want {
			t.Errorf("OpeningTagEnd(%q, %d) = %d, want %d", testCase.text, testCase.tagStart, got, testCase.want)
		}
	}
}

func TestLangAttribute(t *testing.T) {
	cases := []struct {
		openingTag string
		want       string
	}{
		{`<template lang="pug">`, "pug"},
		{`<template LANG='Pug'>`, "Pug"},
		{`<template lang=pug>`, "pug"},
		{`<template data-lang="pug">`, ""},
		{`<template title="lang=pug">`, ""},
		{`<template lang>`, ""},
		{`<template lang="" lang="pug">`, ""},
	}
	for _, testCase := range cases {
		if got := langAttribute(testCase.openingTag); got != testCase.want {
			t.Errorf("langAttribute(%q) = %q, want %q", testCase.openingTag, got, testCase.want)
		}
	}
}

func TestHasMinifiedLine(t *testing.T) {
	long := strings.Repeat("a", minifiedLineLength)
	if hasMinifiedLine(long + "\nshort") {
		t.Error("a line of exactly the limit is not minified")
	}
	if !hasMinifiedLine("short\n" + long + "a") {
		t.Error("a line over the limit is minified")
	}
	// 2500 two-byte characters are 5000 bytes but 2500 UTF-16 units.
	if hasMinifiedLine(strings.Repeat("é", 3000)) {
		t.Error("length counts UTF-16 units, not bytes")
	}
	if !hasMinifiedLine(strings.Repeat("é", 5001)) {
		t.Error("5001 UTF-16 units are minified")
	}
}

func TestExtname(t *testing.T) {
	cases := map[string]string{
		"/a/b/page.Vue": ".Vue",
		"/a/b/.vue":     "",
		"/a/b/page.":    "",
		"/a/b.c/page":   "",
		"/a/page.x.htm": ".htm",
	}
	for file, want := range cases {
		if got := extname(file); got != want {
			t.Errorf("extname(%q) = %q, want %q", file, got, want)
		}
	}
}

func TestHasRawHtmlToken(t *testing.T) {
	if !HasRawHtmlToken("/a/B.SVELTE", "{ @html x}") {
		t.Error("svelte raw html token")
	}
	if HasRawHtmlToken("/a/b.svelte", "<div v-html=x>") {
		t.Error("v-html is not a svelte token")
	}
	if !HasRawHtmlToken("/a/b.vue", "<div v-html=x>") {
		t.Error("vue v-html token")
	}
}

func TestVueTemplateStart(t *testing.T) {
	text := "<script>x</script>\n<!-- c -->\n<template lang=\"html\"><div/></template>"
	start, ok := vueTemplateStart(text, true)
	if !ok || !strings.HasPrefix(text[start:], "<template") {
		t.Fatalf("start = %d, ok = %v", start, ok)
	}
	if _, ok := vueTemplateStart("<script>x", false); ok {
		t.Error("an unterminated block is not a template")
	}
	assertPanicMessage(t, func() { vueTemplateStart("<script>x", true) },
		"Vue template discovery stopped at an unterminated top-level block.")
	assertPanicMessage(t, func() { vueTemplateStart("<!-- x", true) },
		"Vue template discovery stopped at an unterminated comment.")
	assertPanicMessage(t, func() { vueTemplateStart("<template lang=\"pug\"></template>", false) },
		`Vue template uses unsupported preprocessor lang="pug"`)
	if _, ok := vueTemplateStart("<br/><template></template>", false); !ok {
		t.Error("a self-closing block is skipped")
	}
}

func assertPanicMessage(t *testing.T, run func(), want string) {
	t.Helper()
	defer func() {
		thrown := recover()
		err, isError := thrown.(error)
		if !isError || err.Error() != want {
			t.Errorf("panic = %v, want %q", thrown, want)
		}
	}()
	run()
}

func finding(line int, ruleID string) *rule.Finding {
	return rule.NewFinding("a.html", line, 1, ruleID, "message")
}

func TestWithReviewedReasons(t *testing.T) {
	text := "<!-- loadwise-reviewed a11y-invalid-id-reference -- uses a runtime id -->\r\n<div aria-labelledby=x></div>\n<p></p> <!-- loadwise-reviewed other-rule -- why -->\n"
	findings := []*rule.Finding{
		finding(2, "a11y-invalid-id-reference"),
		finding(2, "a11y-invalid-id-reference"),
		finding(3, "other-rule"),
		finding(3, "a11y-invalid-id-reference"),
	}
	findings[0].Set("extra", 1)
	got := WithReviewedReasons(text, findings)
	wants := []string{
		"Reviewed in source: uses a runtime id",
		"Reviewed in source at line 1.",
		"Reviewed in source: why",
		"",
	}
	for index, want := range wants {
		reason, _ := got[index].Get("contextualReason")
		if want == "" {
			if reason != nil {
				t.Errorf("finding %d reason = %v, want none", index, reason)
			}
			continue
		}
		if reason != want {
			t.Errorf("finding %d reason = %v, want %q", index, reason, want)
		}
	}
	keys := strings.Join(got[0].Keys(), ",")
	if keys != "file,line,column,ruleId,message,extra,contextualReason" {
		t.Errorf("key order = %s", keys)
	}
	if _, has := findings[0].Get("contextualReason"); has {
		t.Error("the input finding must stay unchanged")
	}
	unmarked := WithReviewedReasons("<div></div>", findings)
	if &unmarked[0] != &findings[0] {
		t.Error("without a marker the findings come back as they are")
	}
}

func TestReadComponentBindings(t *testing.T) {
	svelte := ReadComponentBindings("/p/Page.svelte", "<script>let a</script>\n<script context=\"module\">let b</script>\n<div>{@html raw}</div>")
	if svelte.SkipReason != "" || len(svelte.Bindings) != 1 {
		t.Fatalf("svelte = %+v", svelte)
	}
	if svelte.Bindings[0].Expression == nil || *svelte.Bindings[0].Expression != "raw" {
		t.Errorf("expression = %v", svelte.Bindings[0].Expression)
	}
	if len(svelte.Scripts) != 1 || svelte.Scripts[0] != "let a" {
		t.Errorf("scripts = %v", svelte.Scripts)
	}

	vue := ReadComponentBindings("/p/Page.vue", "<script setup>let a</script>\n<template><div v-html=\"raw\"></div></template>")
	if vue.SkipReason != "" || len(vue.Bindings) != 1 || len(vue.Scripts) != 1 {
		t.Errorf("vue = %+v", vue)
	}

	none := ReadComponentBindings("/p/Page.vue", "<template><div>plain</div></template>")
	if none.SkipReason != "" || len(none.Bindings) != 0 {
		t.Errorf("no token = %+v", none)
	}

	unterminated := ReadComponentBindings("/p/Page.vue", "<script>x")
	if unterminated.SkipReason != "Vue template discovery stopped at an unterminated top-level block." {
		t.Errorf("unterminated = %+v", unterminated)
	}
	preprocessor := ReadComponentBindings("/p/Page.vue", "<template lang=\"pug\">p v-html</template>")
	if preprocessor.SkipReason != `Vue template uses unsupported preprocessor lang="pug"` {
		t.Errorf("preprocessor = %+v", preprocessor)
	}
	skipped := ReadComponentBindings("/p/Page.vue", "<!-- generated by tool -->\n<template><div v-html=\"raw\"></div></template>")
	if skipped.SkipReason != "" || len(skipped.Bindings) != 0 {
		t.Errorf("generated file = %+v", skipped)
	}
}

func TestMarkupDocumentAngularStyles(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/app/a.component.ts": "@Component({ templateUrl: 'a.html', styles: ['x{}'] }) class A {}",
		"/app/b.component.ts": "@Component({ templateUrl: 'b.html' }) class B {}",
		"/app/a.html":         "<div></div>",
		"/app/b.html":         "<div></div>",
		"/app/c.html":         "<div></div>",
	}, true)
	cases := map[string]bool{"/app/a.html": true, "/app/b.html": false, "/app/c.html": false}
	for file, wantStyles := range cases {
		document := MarkupDocument(fileSystem, file, "<div></div>", nil)
		if document == nil || document.ComponentStyles != wantStyles {
			t.Errorf("%s: document = %+v, want componentStyles %v", file, document, wantStyles)
		}
	}
	if !isAngularTemplate(fileSystem, "/app/b.html") || isAngularTemplate(fileSystem, "/app/c.html") {
		t.Error("isAngularTemplate follows the sibling templateUrl")
	}
	if !isAngularTemplate(fileSystem, "/app/x.component.html") {
		t.Error("a .component.html file is an Angular template")
	}
	if MarkupDocument(fileSystem, "/app/a.txt", "x", nil) != nil {
		t.Error("an unsupported extension has no document")
	}
}

// The expected findings were compared by hand with `loadwise a11y` on the same page (line, column, rule, reason).
func TestAnalyzeTemplateFileHtml(t *testing.T) {
	page := "<!doctype html>\n<html lang=\"en\">\n<head><title>t</title></head>\n<body>\n" +
		"<label for=\"missing\">Name</label>\n" +
		"<input id=\"name\" aria-labelledby=\"nothing\">\n" +
		"<!-- loadwise-reviewed a11y-invalid-id-reference -- checked by hand -->\n" +
		"<input id=\"other\" aria-describedby=\"gone\">\n" +
		"<input autofocus><input autofocus>\n</body>\n</html>\n"
	fileSystem := vfstest.FromMap(map[string]string{"/site/page.html": page}, true)
	result := analyzeTemplateFile(fileSystem, "/site/page.html", page, nil)
	if result.skipReason != "" {
		t.Fatalf("skipReason = %q", result.skipReason)
	}
	type summary struct {
		line   int
		column int
		ruleID string
		reason string
	}
	got := map[summary]bool{}
	for _, finding := range result.findings {
		got[summary{finding.Line(), finding.Column(), finding.RuleID(), finding.String("contextualReason")}] = true
	}
	wanted := []summary{
		{6, 18, "a11y-invalid-id-reference", ""},
		{8, 19, "a11y-invalid-id-reference", "Reviewed in source: checked by hand"},
		{9, 18, "a11y-competing-autofocus", "Verify the intended initial focus and whether the controls are available together."},
	}
	for _, want := range wanted {
		if !got[want] {
			t.Errorf("missing finding %+v in %+v", want, got)
		}
	}
}

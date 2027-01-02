package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestFirstRecognizedRole(t *testing.T) {
	const html, jsx, vue = "/app/page.html", "/app/Page.tsx", "/app/Page.vue"
	const imageAlt = "a11y-img-missing-alt"
	const svgName = "a11y-svg-image-missing-name"
	const click = "a11y-clickable-non-interactive"
	const placeholder = "a11y-placeholder-link-action"
	const checked = "a11y-aria-role-missing-checked"
	const heading = "a11y-heading-level-skipped"
	const invalid = "a11y-invalid-aria"
	for _, example := range []struct {
		page, source, ruleID string
		want                 int
	}{
		{html, `<img src="face.png" role="custom NoNe img">`, imageAlt, 0},
		{html, `<img src="face.png" role="custom&#x20;none">`, imageAlt, 0},
		{html, `<img src="face.png" role="img none">`, imageAlt, 1},
		{html, `<img src="face.png" tabindex="0" role="presentation img">`, imageAlt, 1},
		{jsx, `const Icon = () => <svg role="future IMG none" />`, svgName, 1},
		{jsx, `const Icon = () => <svg role="future&#32;img" />`, svgName, 1},
		{jsx, `const Icon = () => <svg role={"future&#32;img"} />`, svgName, 0},
		{html, `<svg role="image img"><title>Zoom</title></svg>`, svgName, 0},
		{html, `<svg role="presentation img"></svg>`, svgName, 0},
		{vue, `<template><svg role="unknown image" /></template>`, svgName, 1},
		{jsx, `const Icon = () => <svg role={role} />`, svgName, 0},
		{jsx, `const Icon = () => <svg {...props} role="future img" />`, svgName, 0},
		{jsx, `const Icon = () => <CustomIcon role="future img" />`, svgName, 0},
		{jsx, `const Open = () => <span role="widget BUTTON" onClick={open}>Open</span>`, click, 1},
		{jsx, `const Open = () => <span role={role} onClick={open}>Open</span>`, click, 0},
		{html, `<span role="tab button" onclick="open()">Open</span>`, click, 0},
		{html, `<span role="button tab" tabindex="0" onclick="open()" onkeydown="open()">Open</span>`, click, 0},
		{html, `<a href="#" role="future button" onclick="open()">Open</a>`, placeholder, 1},
		{html, `<a href="#" role="link button" onclick="open()">Open</a>`, placeholder, 0},
		{html, "<div role=\"widget\tSWITCH\r\ncheckbox\"></div>", checked, 1},
		{html, `<div role="button checkbox"></div>`, checked, 0},
		{html, `<div role="unknown switch" aria-checked="true"></div>`, checked, 0},
		{html, `<main><h1>Title</h1><div role="unknown heading" aria-level="3">Section</div></main>`, heading, 1},
		{html, `<main><h1>Title</h1><div role="heading" aria-level="&#51;">Section</div></main>`, heading, 1},
		{html, `<main><h1>Title</h1><div role="heading" aria-level="&#50;">Section</div></main>`, heading, 0},
		{html, `<main><h1>Title</h1><div role="heading" aria-level="&amp;#51;">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&#x33;">Section</div></main>`, heading, 1},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&nbsp;&#51;">Section</div></main>`, heading, 1},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&#51">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&#x33">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&#X33;">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&#4294967347;">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&#51&nbsp;">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level="&amp;#51;">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level={"&#51;"}>Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="heading" aria-level={level}>Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="headin&#103;" aria-level="&#51;">Section</div></main>`, heading, 1},
		{jsx, `const Page = () => <main><h1>Title</h1><div role="headin&#103" aria-level="&#51;">Section</div></main>`, heading, 0},
		{jsx, `const Page = () => <div role="headin&#103" />`, invalid, 1},
		{jsx, `const Page = () => <div role="headin&#X67;" />`, invalid, 1},
		{jsx, `const Page = () => <div role="headin&#x67;" />`, invalid, 0},
		{jsx, `const Page = () => <div role="headin&amp;#103;" />`, invalid, 1},
		{jsx, `const Page = () => <div role={"headin&#103;"} />`, invalid, 1},
		{jsx, `const Page = () => <div role="future&#32;button" />`, invalid, 0},
		{jsx, `const Page = () => <div role="future&Tab;button" />`, invalid, 1},
		{vue, `<template><main><h1>Title</h1><div role="heading" aria-level="&#51;">Section</div></main></template>`, heading, 1},
		{vue, `<template><main><h1>Title</h1><div role="heading" aria-level="&#51">Section</div></main></template>`, heading, 1},
		{vue, `<template><main><h1>Title</h1><div role="heading" aria-level="&#x32;">Section</div></main></template>`, heading, 0},
		{vue, `<template><main><h1>Title</h1><div role="heading" aria-level="&amp;#51;">Section</div></main></template>`, heading, 0},
		{vue, `<template><main><h1>Title</h1><div role="heading" :aria-level="level">Section</div></main></template>`, heading, 0},
		{html, `<main><h1>Title</h1><div role="image"><h3>Section</h3></div></main>`, heading, 0},
		{html, `<span role="widget BUTTON"></span>`, invalid, 0},
		{html, `<span role="widget&#32;button"></span>`, invalid, 0},
		{html, `<span role="widget&amp;#32;button"></span>`, invalid, 1},
		{html, "<span role=\"foo\u00a0button\"></span>", invalid, 1},
		{html, `<span role="widget unknown"></span>`, invalid, 1},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, example.ruleID); got != example.want {
			t.Errorf("%q: got %d %s findings, want %d", example.source, got, example.ruleID, example.want)
		}
	}
}

func TestRoleFallbackContext(t *testing.T) {
	const imagePage, anchorPage = "/app/Icon.tsx", "/app/tabs.component.html"
	const image = `const Open = () => <div role="future button" aria-label="Open"><img src={file} /></div>`
	const tab = `<div role="tablist"><a role="future TAB" tabindex="0" (click)="pick()" (keydown.enter)="pick()">One</a></div>`
	expectContext(t, map[string]string{imagePage: image}, imagePage, "a11y-img-missing-alt", true)
	expectContext(t, map[string]string{imagePage: strings.Replace(image, "future", "menuitem", 1)}, imagePage, "a11y-img-missing-alt", false)
	expectContext(t, map[string]string{anchorPage: tab}, anchorPage, "a11y-placeholder-link-action", true)
	expectContext(t, map[string]string{anchorPage: strings.Replace(tab, "future", "link", 1)}, anchorPage, "a11y-placeholder-link-action", false)
}

func BenchmarkRoleMarkup(b *testing.B) {
	const row = `<section role="group"><div role="custom checkbox" aria-checked="true"></div><h2 role="heading">News</h2><span role="button">Open</span></section>`
	document := template.TemplateDocument("page.html", strings.Repeat(row, 100), template.DialectHTML, nil)
	b.ReportAllocs()
	for b.Loop() {
		if findings := corerules.CheckMarkupInFileSystem(nil, document); len(findings) != 0 {
			b.Fatalf("unexpected findings: %d", len(findings))
		}
	}
}

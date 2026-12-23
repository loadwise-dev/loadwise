package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestNextImageResponseMarkup(t *testing.T) {
	const file = "app/posts/opengraph-image.tsx"
	const imports = `import { ImageResponse } from "next/og";`
	const image = `<div><img src="/hero.png" /></div>`
	const response = `export default async function Card() { return new ImageResponse((` + image + `), { width: 600 }); }`
	const page = `export function Page() { return <img src="/photo.png" />; }`
	for _, example := range []struct {
		file, source string
		contextual   bool
	}{
		{file, imports + response, true},
		{"app/twitter-image.jsx", imports + response, true},
		{"app/page.tsx", imports + response, false},
		{file, imports + page, false},
		{file, imports + response + page, false},
		{file, "/*" + imports + "*/" + response, false},
		{file, strings.Replace(imports, "next/og", "./components", 1) + response, false},
		{file, strings.Replace(imports, "import", "import type", 1) + response, false},
		{file, imports + strings.Replace(response, "Card()", "Card(ImageResponse)", 1), false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + example.file}, example.source, core.ScriptKindTSX)
		document := a11ycore.JSXDocument(source, example.file)
		found := false
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() != "a11y-img-missing-alt" {
				continue
			}
			found = true
			if (finding.String("contextualReason") != "") != example.contextual {
				t.Errorf("wrong context for %s %s", example.file, example.source)
			}
		}
		if !found {
			t.Errorf("lost image finding for %s", example.source)
		}
	}
}

func shownFindings(fileSystem map[string]string, file string, source string) int {
	document := template.TemplateDocument(file, source, template.DialectVue, nil)
	shown := 0
	for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(fileSystem, true), document) {
		if finding.String("contextualReason") == "" {
			shown++
		}
	}
	return shown
}

func TestImageTemplatesAreNotPages(t *testing.T) {
	const source = `<template><div><img src="/a.png"></div></template>`
	nuxt := map[string]string{"/app/package.json": `{"dependencies":{"nuxt-og-image":"7"}}`}
	plain := map[string]string{"/app/package.json": `{"dependencies":{"vue":"3"}}`}
	for _, testCase := range []struct {
		files map[string]string
		file  string
		want  int
	}{
		{nuxt, "/app/components/OgImage/Card.vue", 0},
		{plain, "/app/components/OgImage/Card.vue", 1},
		{plain, "/app/components/Card.takumi.vue", 0},
		{nuxt, "/app/components/Card.vue", 1},
	} {
		if got := shownFindings(testCase.files, testCase.file, source); got != testCase.want {
			t.Errorf("%s: %d shown, want %d", testCase.file, got, testCase.want)
		}
	}
}

func TestAFileInputHiddenByAPrefixedClassNeedsNoLabel(t *testing.T) {
	for source, want := range map[string]int{
		`<template><input type="file" class="uno-hidden"></template>`:              0,
		`<template><input type="file" class="tw-hidden"></template>`:               0,
		`<template><input type="file" class="uno-hidden md:uno-block"></template>`: 1,
		`<template><input type="file" class="uno-border"></template>`:              1,
	} {
		if got := shownFindings(map[string]string{}, "/app/Upload.vue", source); got != want {
			t.Errorf("%s: %d shown, want %d", source, got, want)
		}
	}
}

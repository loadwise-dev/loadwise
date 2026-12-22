package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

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

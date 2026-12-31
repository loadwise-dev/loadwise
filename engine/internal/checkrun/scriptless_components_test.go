package checkrun

import (
	"strings"
	"testing"
)

// Components without a script leave nothing for the program scan, and security still reads their templates.
func TestSecurityChecksComponentsWithoutScripts(t *testing.T) {
	const template = `<template><div v-html="preview" /></template>`
	for name, files := range map[string]map[string]string{
		"package":  {"package.json": `{"private":true}`, "Preview.vue": template},
		"packages": {"one/package.json": `{"name":"one"}`, "one/Preview.vue": template, "two/package.json": `{"name":"two"}`, "two/Plain.svelte": "<p>Preview</p>"},
	} {
		t.Run(name, func(t *testing.T) {
			run := runLayout(t, files, "sec")
			if run.code == 2 || run.report.ScannedFiles == 0 || strings.Contains(run.stderr, "No JavaScript or TypeScript") {
				t.Errorf("exit %d, %d files, %s", run.code, run.report.ScannedFiles, run.stderr)
			}
		})
	}
}

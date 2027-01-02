package a11y

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestMarkupGuards(t *testing.T) {
	for source, want := range map[string]bool{
		"const html = '</div>'; // />":  false,
		"const image = <img />":         true,
		"const image = <img / >":        true,
		"const image = <img /\n>":       true,
		"const smaller = a < b":         false,
		"const view = <><p>text</p></>": true,
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/view.js", Path: "/view.js"}, source, core.ScriptKindJS)
		if HasJsx(rule.NewContext(nil, nil, file, pillar)) != want {
			t.Errorf("unexpected JSX guard for %s", source)
		}
	}
	const angular = "import { Component as View } from '@angular/core'; "
	for source, want := range map[string]bool{
		"@View({templateUrl: 'view.html'}) class App {}":         false,
		"@View({'template' /* inline */: '<img>'}) class App {}": true,
	} {
		if HasAngularComponent(&rule.Context{Text: angular + source}) != want {
			t.Errorf("unexpected Angular guard for %s", source)
		}
	}
}

func TestRelatedLocationsClonesDocumentReferences(t *testing.T) {
	location := rule.NewObject().Set("file", "inline.tsx").Set("line", 7)
	finding := rule.NewFinding("inline.tsx", 1, 2, "reference", "message")
	finding.Set("related", []*rule.Object{location})
	relatedLocations(finding, "component.tsx")
	value, _ := finding.Get("related")
	mapped := value.([]*rule.Object)[0]
	file, _ := mapped.Get("file")
	line, _ := mapped.Get("line")
	original, _ := location.Get("file")
	if file != "component.tsx" || line != 7 || original != "inline.tsx" {
		t.Fatalf("mapped file = %v, line = %v, original = %v", file, line, original)
	}
}

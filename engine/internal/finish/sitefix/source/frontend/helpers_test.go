package frontend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestVueTrackingFixPreservesComponent(t *testing.T) {
	const name = "List.vue"
	const before = `<script setup lang="ts">const items: { id: number }[] = []</script>
<template><span v-for="item of items" v-bind:id="item.id" /></template>`
	loops := func(text string) []vueLoopEntry {
		t.Helper()
		document := coreautofocustemplate.ReadVueTemplate(name, text, nil)
		if document == nil || len(document.Roots) != 1 || document.Roots[0].TagName != "span" {
			t.Fatalf("expected a template with one span in %q", text)
		}
		return collectVueLoops(document, document.Roots, trackingLineStarts(text), map[*template.MarkupElement][]markupAttr{})
	}
	candidates := loops(before)
	if len(candidates) != 1 {
		t.Fatalf("expected one unkeyed loop, got %d", len(candidates))
	}
	finding := jsv.NewObject()
	finding.Set("file", name)
	finding.Set("line", float64(candidates[0].line))
	finding.Set("column", float64(candidates[0].column))
	result := vueTrackingFix(sitefix.Input{Finding: finding, File: sitefix.NewFile(name, "/project/"+name, before, nil)})
	if result == nil || !result.RequiresReview {
		t.Fatal("expected a review-only tracking edit")
	}
	after := sitefix.ApplyEdits(before, result.Edits)
	sourcetest.CheckSyntax(t, name, before, after)
	if after != strings.Replace(before, " v-bind:id", ` :key="item.id" v-bind:id`, 1) || len(loops(after)) != 0 {
		t.Fatalf("expected only a tracking key and no unkeyed loops, got %q", after)
	}
	atLimit := before + strings.Repeat(" ", system.MaxComponentSourceBytes-len(before))
	for _, text := range []string{atLimit, atLimit + " "} {
		file := sitefix.NewFile(name, "/project/"+name, text, nil)
		fix := vueTrackingFix(sitefix.Input{Finding: finding, File: file})
		if (fix != nil) != (len(text) == system.MaxComponentSourceBytes) {
			t.Errorf("unexpected tracking preview at %d bytes", len(text))
		}
	}
}

// The candidates are what the TypeScript angularTrackingCandidate returned.
func TestAngularTrackingCandidateMatchesTypeScript(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("testdata", "helpers", "angular-candidates.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded []struct {
		Template, Expression string
		Candidate            *struct {
			List, Property, Separator string
			End                       int
		}
	}
	if err := json.Unmarshal(text, &recorded); err != nil {
		t.Fatal(err)
	}
	for _, recording := range recorded {
		got := angularTrackingCandidateOf(recording.Template, recording.Expression)
		want := recording.Candidate
		if (got == nil) != (want == nil) {
			t.Errorf("%q: candidate %v, want %v", recording.Template, got, want)
			continue
		}
		if got != nil && (got.list != want.List || got.property != want.Property || got.separator != want.Separator ||
			got.end != want.End) {
			t.Errorf("%q: candidate %+v, want %+v", recording.Template, *got, *want)
		}
	}
}

func TestAngularTrackingFixUnterminatedLiteral(t *testing.T) {
	const text = "@Component({ template: \""
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/view.ts", Path: "/view.ts"}, text, core.ScriptKindTS)
	var literal *ast.Node
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsStringLiteralLike(node) {
			literal = node
		}
		return node.ForEachChild(visit)
	}
	visit(source.AsNode())
	if literal == nil {
		t.Fatal("expected unterminated string literal node")
	}
	finding := jsv.NewObject()
	finding.Set("file", "view.ts")
	evidence := jsv.NewObject()
	evidence.Set("expression", "item of items")
	finding.Set("angularTracking", evidence)
	input := sitefix.Input{
		Node:    literal,
		File:    &sitefix.File{Source: source, Text: text},
		Finding: finding,
	}
	if got := angularTrackingFix(input); got != nil {
		t.Fatalf("expected nil for unterminated 1-char literal, got %v", got)
	}
}

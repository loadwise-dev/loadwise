package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestMarkupFilesThatCannotBeReadKeepTheOthersAndAreReported(t *testing.T) {
	root := t.TempDir()
	written := map[string]string{
		"Card.vue":        `<template><img src="x" /></template>`,
		"Icon.svelte":     `<img src="x" />`,
		"Pug.vue":         `<template lang="pug">img(src="x")</template>`,
		"Large.html":      strings.Repeat("<p>text</p>", 1<<17),
		"page.html.jinja": `{% if show %}<img>`,
	}
	for name, content := range written {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	input := markupInput{Mode: markupA11y}
	for _, name := range []string{"Missing.vue", "Card.vue", "Missing.svelte", "Pug.vue", "Large.html", "page.html.jinja", "Icon.svelte"} {
		input.Files = append(input.Files, filepath.ToSlash(filepath.Join(root, name)))
	}
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	replies := runReplies(t, &protocol.Request{
		Version:          protocol.Version,
		CurrentDirectory: filepath.ToSlash(root),
		Scans:            []protocol.ScanRequest{{Kind: "markup", Payload: payload}},
	})
	encoded, err := json.Marshal(replies)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		ScannedFiles int                             `json:"scannedFiles"`
		Findings     []struct{ File, RuleID string } `json:"findings"`
		SkippedFiles []protocol.SkippedFile          `json:"skippedFiles"`
	}
	var notes []string
	for _, reply := range replies {
		if reply.Kind != "scan" {
			continue
		}
		if err := json.Unmarshal(reply.Result, &result); err != nil {
			t.Fatalf("%v: %s", err, encoded)
		}
		for _, note := range reply.Notes {
			notes = append(notes, note.Line)
		}
	}
	found := []string{}
	for _, finding := range result.Findings {
		found = append(found, finding.File+" "+finding.RuleID)
	}
	if want := []string{"Card.vue a11y-img-missing-alt", "Icon.svelte a11y-img-missing-alt"}; !slices.Equal(found, want) || result.ScannedFiles != 2 {
		t.Errorf("findings = %v of %d files", found, result.ScannedFiles)
	}
	skipped := map[string]string{}
	for _, skip := range result.SkippedFiles {
		skipped[skip.File] = skip.Reason
	}
	for file, reason := range map[string]string{
		"Missing.vue":     "Missing.vue",
		"Missing.svelte":  "Missing.svelte",
		"Pug.vue":         `unsupported preprocessor lang="pug"`,
		"Large.html":      "HTML source exceeds the 1 MiB size limit",
		"page.html.jinja": "unsupported or unclosed Jinja directive",
	} {
		if !strings.Contains(skipped[file], reason) {
			t.Errorf("%s skipped with %q, want %q", file, skipped[file], reason)
		}
	}
	if len(notes) != len(result.SkippedFiles) || len(notes) != 5 {
		t.Errorf("notes = %q", notes)
	}
}

package coreautofocus_test

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// ownedRules are the rules whose functions live in this package. The .expected files are the output of
// `node dist/bin/loadwise.js a11y -p <folder> --json --all-findings` for the same HTML, reduced to these rules and
// formatted as `ruleId | line | column | message | contextualReason | related[line,column]`, sorted.
var ownedRules = map[string]bool{
	"a11y-aria-role-missing-checked": true,
	"a11y-button-missing-name":       true,
	"a11y-clickable-non-interactive": true,
	"a11y-competing-autofocus":       true,
	"a11y-heading-level-skipped":     true,
	"a11y-invalid-id-reference":      true,
	"a11y-media-autoplay":            true,
	"a11y-nested-interactive":        true,
	"a11y-placeholder-link-action":   true,
	"a11y-svg-image-missing-name":    true,
	"a11y-video-captions-review":     true,
}

func describe(finding *rule.Finding) string {
	reason, _ := finding.Get("contextualReason")
	if reason == nil {
		reason = ""
	}
	related := []string{}
	if value, found := finding.Get("related"); found {
		for _, object := range value.([]*rule.Object) {
			line, _ := object.Get("line")
			column, _ := object.Get("column")
			related = append(related, fmt.Sprintf("[%d,%d]", line, column))
		}
	}
	return fmt.Sprintf("%s | %d | %d | %s | %v | [%s]", finding.RuleID(), finding.Line(), finding.Column(),
		finding.String("message"), reason, strings.Join(related, ","))
}

func TestMarkupRulesMatchNode(t *testing.T) {
	for _, name := range []string{"markup_rules_a", "markup_rules_b"} {
		source, err := os.ReadFile(filepath.Join("testdata", name+".html"))
		if err != nil {
			t.Fatal(err)
		}
		expected, err := os.ReadFile(filepath.Join("testdata", name+".expected"))
		if err != nil {
			t.Fatal(err)
		}
		document := template.TemplateDocument("index.html", string(source), template.DialectHTML, nil)
		findings := append(corerules.CheckMarkupInFileSystem(nil, document), coreautofocus.CompetingAutofocusFindings(document)...)
		actual := []string{}
		for _, finding := range findings {
			if ownedRules[finding.RuleID()] {
				actual = append(actual, describe(finding))
			}
		}
		sort.Strings(actual)
		want := strings.Join(strings.Split(strings.TrimSpace(strings.ReplaceAll(string(expected), "\r\n", "\n")), "\n"), "\n")
		if got := strings.Join(actual, "\n"); got != want {
			t.Errorf("%s differs from node.\ngot:\n%s\nwant:\n%s", name, got, want)
		}
	}
}

func TestVueCaptureClickWrappersStayContextual(t *testing.T) {
	vueClickable := func(markup string) []*rule.Finding {
		document := template.TemplateDocument("Panel.vue", markup, template.DialectVue, nil)
		findings := []*rule.Finding{}
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-clickable-non-interactive" {
				findings = append(findings, finding)
			}
		}
		return findings
	}
	for _, markup := range []string{
		`<div @click.capture="track"><a href="/x">x</a></div>`,
		`<div v-on:click.capture="track"><a href="/x">x</a></div>`,
	} {
		findings := vueClickable(markup)
		if len(findings) != 1 {
			t.Fatalf("%s: findings %d", markup, len(findings))
		}
		reason, _ := findings[0].Get("contextualReason")
		if reason == nil || !strings.Contains(fmt.Sprint(reason), "capture phase") {
			t.Errorf("%s: contextualReason = %v", markup, reason)
		}
	}
	bubbling := vueClickable(`<div @click="track"><a href="/x">x</a></div>`)
	if len(bubbling) != 1 {
		t.Fatalf("bubbling findings %d", len(bubbling))
	}
	if reason, found := bubbling[0].Get("contextualReason"); found && reason != nil && fmt.Sprint(reason) != "" {
		t.Errorf("bubbling contextualReason = %v", reason)
	}
	mixed := vueClickable(`<div @click.capture="track" @click="open"><a href="/x">x</a></div>`)
	if len(mixed) != 1 {
		t.Fatalf("mixed findings %d", len(mixed))
	}
	if reason, found := mixed[0].Get("contextualReason"); found && reason != nil && fmt.Sprint(reason) != "" {
		t.Errorf("mixed contextualReason = %v", reason)
	}
	custom := vueClickable(`<div role="button" tabindex="0" @click.capture="open">Open</div>`)
	if len(custom) != 1 {
		t.Fatalf("custom findings %d", len(custom))
	}
	if reason, found := custom[0].Get("contextualReason"); found && reason != nil && fmt.Sprint(reason) != "" {
		t.Errorf("custom contextualReason = %v", reason)
	}
	if !strings.Contains(custom[0].String("message"), "custom button") {
		t.Errorf("custom message = %q", custom[0].String("message"))
	}
	missingType := func(markup string) int {
		document := template.TemplateDocument("Rows.vue", markup, template.DialectVue, nil)
		count := 0
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-button-missing-type" {
				count++
			}
		}
		return count
	}
	if missingType(`<form><button @click.ctrl.capture.prevent="addRow">Add</button></form>`) != 1 {
		t.Error("a guard before .prevent must still leave form submission")
	}
	if missingType(`<form><button @click.capture.prevent="addRow">Add</button></form>`) != 0 {
		t.Error(".capture.prevent must still cancel the default action")
	}
}

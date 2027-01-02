package markupscan

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestSvelteEachFindings(t *testing.T) {
	for _, test := range []struct {
		source, rule string
	}{
		{"{#each items as item}<input />{/each}", "svelte-each-missing-key"},
		{"{#each items.filter(x => x !== ' as ') as { name }, i (i)}<Row bind:data={name} />{/each}", "svelte-index-as-key"},
		{"{#each items as item}<div class={item} transition:fade />{/each}", "svelte-each-missing-key"},
		{"{#each items as item}{#if ready}<label />{:else}<input />{/if}{/each}", "svelte-each-missing-key"},
		{"{#each items as item}<span />{:else}<input />{/each}", ""},
		{"{#each items as item, i (item.id)}<textarea />{/each}", ""},
		{"{#each items as item, i ( ( (i) ) )}<input />{/each}", "svelte-index-as-key"},
		{"{#each items as item, i ((i + item.id))}<input />{/each}", ""},
		{"{#each items as item, i ((item.id))}<input />{/each}", ""},
		{"{#each items as item, i ((i)}<input />{/each}", ""},
		{"{#each items as item}<Row bind:this={ref} title='bind:value' />{/each}", ""},
		{"{#each items as _}<input />{/each}", ""},
		{"{#each [1, 2] as item}<input />{/each}", ""},
		{"{#each rows[')\\'é}'] as { a, b: [c] }}<input />{/each}", "svelte-each-missing-key"},
		{"{#each items as item}<p class={(}>x</p>{/each}", ""},
		{"{#each items as item}<p>é😀</p><p>é</p><input />{/each}", "svelte-each-missing-key"},
	} {
		t.Run(test.source, func(t *testing.T) {
			var tags []template.SvelteTag
			document := template.TemplateDocument("view.svelte", "\n😀"+test.source, template.DialectSvelte, &template.TemplateDocumentOptions{Observers: &template.TemplateObservers{SvelteTag: func(tag template.SvelteTag) { tags = append(tags, tag) }}})
			got := SvelteEachFindings(document, tags)
			if test.rule == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected %s", got[0].RuleID())
				}
				return
			}
			if len(got) != 1 || got[0].RuleID() != test.rule || got[0].Line() != 2 || got[0].Column() != 3 {
				t.Fatalf("want %s at 2:3, got %v", test.rule, got)
			}
		})
	}
}

func TestSvelteEachColumnsAcrossBlocks(t *testing.T) {
	const row = "{#each rows as row}<input />{/each}"
	const skipped = "{#each items as item}<span />{/each}"
	source := "😀" + row + skipped + "é" + row + "\r\n" + row + "😀" + row
	var tags []template.SvelteTag
	document := template.TemplateDocument("view.svelte", source, template.DialectSvelte, &template.TemplateDocumentOptions{Observers: &template.TemplateObservers{SvelteTag: func(tag template.SvelteTag) { tags = append(tags, tag) }}})
	findings := SvelteEachFindings(document, tags)
	want := [][2]int{{1, 3}, {1, len(row) + len(skipped) + 4}, {2, 1}, {2, len(row) + 3}}
	if len(findings) != len(want) {
		t.Fatalf("got %d findings, want %d", len(findings), len(want))
	}
	for index, finding := range findings {
		if position := [2]int{finding.Line(), finding.Column()}; position != want[index] {
			t.Errorf("block %d at %v, want %v", index, position, want[index])
		}
	}
}

// Every element of a minified component sits on one line.
func TestSvelteEachStaysLinearOnOneLine(t *testing.T) {
	source := "{#each items as item}" + strings.Repeat("<p class={a}>e</p>", 40_000) + "<input />{/each}"
	var tags []template.SvelteTag
	document := template.TemplateDocument("view.svelte", source, template.DialectSvelte, &template.TemplateDocumentOptions{Observers: &template.TemplateObservers{SvelteTag: func(tag template.SvelteTag) { tags = append(tags, tag) }}})
	start := time.Now()
	if got := SvelteEachFindings(document, tags); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("took %v", elapsed)
	}
}

// Brackets that never pair up end the expression at once instead of at the end of the file.
func TestExpressionEndStopsAtAMismatch(t *testing.T) {
	source := "{(}" + strings.Repeat("é", 1<<20)
	start := time.Now()
	for range 1000 {
		if end := expressionEnd(source, 0); end != -1 {
			t.Fatalf("got %d", end)
		}
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("took %v", elapsed)
	}
}

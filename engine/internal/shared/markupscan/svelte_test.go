package markupscan

import (
	"testing"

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
		{"{#each items as item}<Row bind:this={ref} title='bind:value' />{/each}", ""},
		{"{#each items as _}<input />{/each}", ""},
		{"{#each [1, 2] as item}<input />{/each}", ""},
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

package frontendseo

import "testing"

func TestMarkupReadsKeepSourceReadsApartFromLocalBindings(t *testing.T) {
	const svelte = "{#each rows    as   {title: label} (key)}{label}{:else}{empty}{/each}"
	const vue = `<li v-for="entry    of   entries">{{entry}}</li>`
	for _, test := range []struct {
		markup, dialect, name string
		reads                 bool
	}{
		{svelte, "svelte", "rows", true},
		{svelte, "svelte", "key", true},
		{svelte, "svelte", "empty", true},
		{svelte, "svelte", "label", false},
		{svelte, "svelte", "title", false},
		{"{#each rows}{items}{#each others as items}{items}{/each}", "svelte", "items", true},
		{vue, "vue", "entries", true},
		{vue, "vue", "entry", false},
		{vue, "vue", "absent", false},
		{"{$posts}", "svelte", "$posts", true},
	} {
		if got := markupReads(test.markup, test.dialect, test.name); got != test.reads {
			t.Errorf("%s reads %s: %v", test.markup, test.name, got)
		}
	}
}

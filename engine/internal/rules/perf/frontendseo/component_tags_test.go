package frontendseo

import (
	"strings"
	"testing"
	"time"
)

// Markup that lacks the `>`, closing tag or `{/each}` a pattern looks for must not be read again from every tag.
func TestUnclosedMarkupIsReadInTime(t *testing.T) {
	const size = 64 << 10
	for unit, dialect := range map[string]string{
		`<a v-for="x in xs" `: "vue", `<li v-for="n in xs">`: "vue", `{#each xs as x}{x}{/each}`: "svelte", `{#each xs as n}{:else}`: "svelte",
	} {
		start := time.Now()
		unshadowedMarkup(strings.Repeat(unit, size/len(unit)), dialect, "n")
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("%q took %v", unit, elapsed)
		}
	}
}

func TestManyTomlSurrogatePairsAreDecodedInTime(t *testing.T) {
	const pairs = 20_000
	start := time.Now()
	if decoded := decodeTomlBasicString(strings.Repeat(`\ud83d\ude00`, pairs), false); decoded != strings.Repeat("😀", pairs) {
		t.Errorf("decoded %d bytes", len(decoded))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %v", elapsed)
	}
}

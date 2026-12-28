package coreautofocus

import (
	"maps"
	"slices"
	"testing"
)

func TestIdsNamedInOneSearch(t *testing.T) {
	for source, want := range map[string][]string{
		`$("a").title=$("b").title = "x"`:                                    {"a", "b"},
		`const play = document.getElementById("a"); play.innerText = "x"`:    {"a"},
		`refs = { play: find('#a') }; refs.play?.ariaLabel = "x"`:            {"#a"},
		`const play = find("a"), stop = find("b"); stop.title=play.title=""`: {"a", "b"},
		`const play = find("a"); if (play.title == "x") start()`:             nil,
		`const play = find("a"); display.title = "x"`:                        nil,
	} {
		got := slices.Sorted(maps.Keys(IdsChanged(source, idLookup, namedVariable, givesName)))
		if !slices.Equal(got, want) {
			t.Errorf("got %v, want %v for %s", got, want, source)
		}
	}
}

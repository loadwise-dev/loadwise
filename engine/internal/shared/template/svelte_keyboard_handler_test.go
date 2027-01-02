package template

import "testing"

func TestSvelteKeyboardActivationHandlers(t *testing.T) {
	for handler, want := range map[string]bool{
		`event => event.stopPropagation()`:                              false,
		`(event) => { event.stopImmediatePropagation(); }`:              false,
		`event => { event.preventDefault(); event.stopPropagation(); }`: false,
		`event => { event.stopImmediatePropagation(); pick(); }`:        true,
		`pick`: true,
	} {
		source := `<div onclick={pick} onkeydown={` + handler + `}>Pick</div>`
		elements := WalkElements(TemplateDocument("row.svelte", source, DialectSvelte, nil).Roots)
		if len(elements) != 1 || AttributeNamed(elements[0], "onclick") == nil {
			t.Fatalf("missing clickable element for %s", source)
		}
		if got := AttributeNamed(elements[0], "onkeydown") != nil; got != want {
			t.Errorf("keyboard handler retained for %s = %v, want %v", handler, got, want)
		}
	}
}

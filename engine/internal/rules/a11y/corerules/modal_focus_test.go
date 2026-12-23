package corerules

import (
	"strings"
	"testing"
)

func TestClosedMicroModalFocus(t *testing.T) {
	const dialog = `<div id="settings" class="micromodal" aria-hidden="true">
      <div class="modal__overlay" tabindex="-1">
        <div role="dialog" aria-modal="true">
          <header><button data-micromodal-close>Close</button></header>
          <footer><button>Save</button></footer>
        </div>
      </div>
    </div>`
	const ruleID = "a11y-aria-hidden-focus"
	change := func(old, replacement string) string {
		return strings.Replace(dialog, old, replacement, 1)
	}
	for name, source := range map[string]string{
		"close":  dialog,
		"submit": change("<button data-", `<button tabindex="-1" data-`),
	} {
		if got := outcomeOf("page.html", source, ruleID); got == "shown" || got == "none" {
			t.Errorf("%s: got %q, want a contextual finding", name, got)
		}
	}
	for name, source := range map[string]string{
		"plain dialog":     change("micromodal", "modal"),
		"open":             change("micromodal", "micromodal is-open"),
		"opening":          change("micromodal", "micromodal modal--opening"),
		"state":            change(`id="settings"`, `id="settings" data-state="open"`),
		"explicit display": change(`id="settings"`, `id="settings" style="display: block"`),
		"stylesheet":       `<style>.micromodal {display:block}</style>` + dialog,
		"focusable root":   change(`id="settings"`, `id="settings" tabindex="0"`),
		"no hook":          change("data-micromodal-close", ""),
		"no overlay":       change("modal__overlay", "panel"),
		"not modal":        change(`aria-modal="true"`, ""),
		"hidden button":    change("<button data-", `<button aria-hidden="true" data-`),
		"hidden parent":    `<main aria-hidden="true">` + dialog + "</main>",
		"hidden child":     change("<header>", `<header aria-hidden="true">`),
	} {
		if got := outcomeOf("page.html", source, ruleID); got != "shown" {
			t.Errorf("%s: got %q, want a visible warning", name, got)
		}
	}
	if got := outcomeOf("page.html", change(`id="settings"`, `id="settings" style="display:none"`), ruleID); got != "none" {
		t.Errorf("display:none: got %q, want no finding", got)
	}
}

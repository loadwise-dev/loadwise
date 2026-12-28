package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestBootstrapModalFocus(t *testing.T) {
	const header = `<div class="modal-header"><button type="button" class="btn-close" data-bs-dismiss="modal">Close</button></div>`
	const controls = header + `<div class="modal-body"><input type="text"><textarea></textarea></div>` +
		`<div class="modal-footer"><button type="button" data-bs-dismiss="modal">Cancel</button></div>`
	const dialog = `<div class="modal fade" id="settings" tabindex="-1" aria-labelledby="caption" aria-hidden="true"><div class="modal-dialog"><div class="modal-content">` +
		controls + "</div></div></div>"
	change := func(old, replacement string) string {
		return strings.Replace(dialog, old, replacement, 1)
	}
	for _, example := range []struct {
		name, source string
		contextual   int
	}{
		{"closed", dialog, 4},
		{"form", change(controls, `<form><input type="hidden">`+controls+"</form>"), 4},
		{"visible", change("modal fade", "modal fade show"), 0},
		{"opening", change("modal fade", "modal fade is-open"), 0},
		{"inline display", change(`id="settings"`, `id="settings" style="display:block"`), 0},
		{"stylesheet", "<style>.modal{display:block}</style>" + dialog, 0},
		{"aria-modal alone", change(`id="settings"`, `id="settings" aria-modal="true"`), 4},
		{"missing id", change(`id="settings"`, ""), 4},
		{"missing tabindex", change(`tabindex="-1"`, ""), 4},
		{"different target", change("btn-close", `btn-close" data-bs-target="#other`), 4},
		{"legacy dismissal", strings.ReplaceAll(dialog, "data-bs-dismiss", "data-dismiss"), 4},
		{"legacy close", change(header, `<div class="modal-header"><button class="close" data-dismiss="modal" aria-hidden="true">Close</button></div>`), 3},
		{"unmanaged", strings.ReplaceAll(dialog, "data-bs-dismiss", "data-close"), 4},
		{"unrelated wrapper", change("modal-content", "content"), 4},
		{"hidden control", change("<input", `<input aria-hidden="true"`), 3},
		{"hidden close", change("btn-close", `btn-close" aria-hidden="true`), 3},
		{"hidden body", change(`class="modal-body"`, `class="modal-body" aria-hidden="true"`), 4},
		{"hidden ancestor", `<section aria-hidden="true">` + dialog + "</section>", 0},
	} {
		t.Run(example.name, func(t *testing.T) {
			document := template.TemplateDocument("page.html", example.source, template.DialectHTML, nil)
			var total, contextual int
			for _, finding := range CheckMarkupInFileSystem(nil, document) {
				if finding.RuleID() != "a11y-aria-hidden-focus" {
					continue
				}
				total++
				if finding.String("contextualReason") != "" {
					contextual++
				}
			}
			if total != 4 || contextual != example.contextual {
				t.Errorf("got %d findings (%d contextual), want 4 (%d contextual)", total, contextual, example.contextual)
			}
		})
	}
	if got := outcomeOf("page.html", change(`tabindex="-1"`, `tabindex="0"`), "a11y-aria-hidden-focus"); got == "shown" || got == "none" {
		t.Errorf("focusable wrapper: got %q, want a contextual finding", got)
	}
}

func TestBootstrapModalVariants(t *testing.T) {
	const dialog = `<div class="modal fade text-dark" id="settings" tabindex="-1" role="dialog" aria-hidden="true" data-bs-backdrop="true">
	<div class="modal-dialog modal-lg modal-dialog-centered modal-dialog-scrollable" role="document"><div class="modal-content">
	<div class="modal-header"><button type="button" class="btn-close" data-bs-dismiss="modal" aria-label="Close"></button></div>
	<div class="modal-footer"><button type="button" data-bs-dismiss="modal" @click="clear">Clear</button></div>
	</div></div></div>`
	for _, sample := range []struct {
		before, after string
		contextual    int
	}{
		{"text-dark", "text-dark", 2},
		{"text-dark", "text-dark show", 0},
		{"text-dark", "d-block", 0},
		{"modal-lg", "visible", 2},
		{`role="dialog"`, `role="alert"`, 2},
		{"data-bs-backdrop", "data-bs-show", 0},
		{"@click", `aria-hidden="true" @click`, 1},
	} {
		source := strings.Replace(dialog, sample.before, sample.after, 1)
		document := template.TemplateDocument("Settings.vue", source, template.DialectVue, nil)
		var total, contextual int
		for _, finding := range CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-aria-hidden-focus" {
				total++
				if finding.String("contextualReason") != "" {
					contextual++
				}
			}
		}
		if total != 2 || contextual != sample.contextual {
			t.Errorf("with %q: got %d warnings (%d contextual), want 2 (%d contextual)", sample.after, total, contextual, sample.contextual)
		}
	}
}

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
		"close":          dialog,
		"submit":         change("<button data-", `<button tabindex="-1" data-`),
		"plain dialog":   change("micromodal", "modal"),
		"opening":        change("micromodal", "micromodal modal--opening"),
		"focusable root": change(`id="settings"`, `id="settings" tabindex="0"`),
		"no hook":        change("data-micromodal-close", ""),
		"no overlay":     change("modal__overlay", "panel"),
		"not modal":      change(`aria-modal="true"`, ""),
	} {
		if got := outcomeOf("page.html", source, ruleID); got == "shown" || got == "none" {
			t.Errorf("%s: got %q, want a contextual finding", name, got)
		}
	}
	for name, source := range map[string]string{
		"open":             change("micromodal", "micromodal is-open"),
		"state":            change(`id="settings"`, `id="settings" data-state="open"`),
		"explicit display": change(`id="settings"`, `id="settings" style="display: block"`),
		"stylesheet":       `<style>.micromodal {display:block}</style>` + dialog,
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

func TestModalFocusByClassTokens(t *testing.T) {
	const dialog = `<div id="prefs" aria-hidden="true" class="prefs-box fade modal" data-backdrop="static"><div class="wide modal-dialog">` +
		`<section class="modal-content shadow"><a data-dismiss="modal" href="#">Leave</a></section></div></div>`
	const ruleID = "a11y-aria-hidden-focus"
	if got := outcomeOf("page.html", `<style>p{margin:0}</style>`+dialog, ruleID); got == "shown" || got == "none" {
		t.Errorf("closed dialog: got %q, want a contextual finding", got)
	}
	for name, source := range map[string]string{
		"not a modal":   strings.Replace(dialog, "fade modal", "fade panel", 1),
		"no dismiss":    strings.Replace(dialog, "data-dismiss", "data-close", 1),
		"bound classes": strings.Replace(dialog, `id="prefs"`, `id="prefs" :class="state"`, 1),
	} {
		if got := outcomeOf("page.html", source, ruleID); got == "shown" || got == "none" {
			t.Errorf("%s: got %q, want a contextual finding", name, got)
		}
	}
	for name, source := range map[string]string{
		"own styles": `<style>.modal { display: block }</style>` + dialog,
	} {
		if got := outcomeOf("page.html", source, ruleID); got != "shown" {
			t.Errorf("%s: got %q, want a visible warning", name, got)
		}
	}
}

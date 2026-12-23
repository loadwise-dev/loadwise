package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestScriptExposedContainerFocus(t *testing.T) {
	const page = `<aside id="drawer" class="away" aria-hidden="true"><button>Dismiss</button></aside>
<script>
  const panel = document.getElementById("drawer")
  function reveal() { panel.setAttribute("aria-hidden", "false") }
</script>`
	change := func(old, replacement string) string { return strings.Replace(page, old, replacement, 1) }
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"set false":      {page, true},
		"removed":        {change(`setAttribute("aria-hidden", "false")`, `removeAttribute("aria-hidden")`), true},
		"direct":         {change(`panel.setAttribute`, `document.querySelector("#drawer").setAttribute`), true},
		"only hides":     {change(`"false"`, `"true"`), false},
		"other element":  {change(`getElementById("drawer")`, `getElementById("toast")`), false},
		"other variable": {change(`panel.setAttribute`, `toast.setAttribute`), false},
		"no id":          {change(`id="drawer" `, ""), false},
		"hidden control": {change(`<button`, `<button aria-hidden="true"`), false},
		"hidden wrapper": {`<div aria-hidden="true">` + page + `</div>`, false},
	} {
		got := outcomeOf("page.html", sample.source, "a11y-aria-hidden-focus")
		if got == "none" || (got != "shown") != sample.contextual {
			t.Errorf("%s: got %q, want contextual=%v", name, got, sample.contextual)
		}
	}
}

func TestUndisplayedStyleObjectFocus(t *testing.T) {
	for source, want := range map[string]int{
		`<input type="file" aria-hidden="true" css={{ display: "none" }} />`:                    0,
		`<div aria-hidden="true" sx={{ margin: 1, display: 'none' }}><button>Go</button></div>`: 0,
		`<input type="file" aria-hidden="true" css={{ display: "block" }} />`:                   1,
		`<input type="file" aria-hidden="true" css={{ "& > p": { display: "none" } }} />`:       1,
		`<input type="file" aria-hidden="true" css={{ display: open ? "block" : "none" }} />`:   1,
		`<div aria-hidden="true"><button css={{ color: "red" }}>Go</button></div>`:              1,
	} {
		document := template.TemplateDocument("Panel.astro", source, template.DialectSvelte, nil)
		var got int
		for _, finding := range CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == "a11y-aria-hidden-focus" {
				got++
			}
		}
		if got != want {
			t.Errorf("%s: got %d findings, want %d", source, got, want)
		}
	}
}

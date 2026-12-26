package corerules

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Searching the whole page once per element takes minutes on these pages; one search takes well under a second.
const largePageLimit = 30 * time.Second

func TestLargePagesFinishQuickly(t *testing.T) {
	const elements, filler = 500, 30000
	repeat := func(format string) string {
		var written strings.Builder
		for index := range elements {
			written.WriteString(strings.ReplaceAll(format, "%", fmt.Sprint(index)) + "\n")
		}
		return written.String()
	}
	for name, page := range map[string]struct{ markup, script, ruleID string }{
		"buttons without a name":  {`<button id="play-%"></button>`, `var play% = document.getElementById("play-%"); other.title = "x";`, "a11y-button-missing-name"},
		"links in hidden panels":  {`<div id="panel-%" aria-hidden="true"><a href="/%">Order</a></div>`, `var panel% = document.getElementById("panel-%"); other.removeAttribute("aria-hidden");`, "a11y-aria-hidden-focus"},
		"clickable rows":          {`<div onclick="showOrder%()"><p>Order %</p></div>`, "", "a11y-clickable-non-interactive"},
		"clickable rows, layered": {`<div class="mask" onclick="if (event.target.closest('p')) closeOrder(%)"><p>Order</p></div>`, `on("keydown", "Escape", leave);`, "a11y-clickable-non-interactive"},
	} {
		t.Run(name, func(t *testing.T) {
			source := repeat(page.markup) + strings.Repeat("<p>Orders leave the warehouse on the next working day.</p>\n", filler) + "<script>\n" + repeat(page.script) + "</script>"
			start := time.Now()
			found := 0
			for _, finding := range CheckMarkupInFileSystem(nil, template.TemplateDocument("page.html", source, template.DialectHTML, nil)) {
				if finding.RuleID() == page.ruleID {
					found++
				}
			}
			taken := time.Since(start)
			t.Logf("%d findings in %s", found, taken)
			if found != elements {
				t.Errorf("got %d findings, want %d", found, elements)
			}
			if taken > largePageLimit {
				t.Errorf("took %s, limit %s", taken, largePageLimit)
			}
		})
	}
}

package corerules_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// Reading the component again for each of its elements takes minutes here; reading it once takes about a second.
const longComponentLimit = 15 * time.Second

func TestLongComponentsFinishQuickly(t *testing.T) {
	for name, component := range map[string]struct {
		branches       int
		branch, ruleID string
	}{
		"fields without a label": {1200, `<form>
      <label htmlFor="email-%">Email</label>
      <input id="email-%" type="email" autoComplete="email" />
      <span>Coupon</span>
      <input type="text" placeholder="Coupon code" />
      <label>Name <input type="text" autoComplete="name" /></label>
      <input type="hidden" name="cart" value="c-%" />
    </form>`, "a11y-missing-form-label"},
		"choices without a state": {4000, `<div className="choice">
      <span role="checkbox" tabIndex={0} onKeyDown={pick} onClick={pick}>Choice %</span>
    </div>`, "a11y-aria-role-missing-checked"},
		"document roots without a language": {4000, `<html>
      <body>{children}</body>
    </html>`, "a11y-html-missing-lang"},
	} {
		t.Run(name, func(t *testing.T) {
			var source strings.Builder
			source.WriteString("export function Step({ step, children }) {\n")
			for index := range component.branches {
				fmt.Fprintf(&source, "  if (step === %d) {\n    return (\n    %s\n    );\n  }\n", index, strings.ReplaceAll(component.branch, "%", fmt.Sprint(index)))
			}
			source.WriteString("  return null;\n}\n")
			file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/step.tsx", Path: "/app/step.tsx"}, source.String(), core.ScriptKindTSX)
			start := time.Now()
			found := 0
			for _, finding := range corerules.CheckMarkupInFileSystem(nil, a11ycore.JSXDocument(file, "step.tsx")) {
				if finding.RuleID() == component.ruleID {
					found++
				}
			}
			taken := time.Since(start)
			t.Logf("%d findings in %s", found, taken)
			if found != component.branches {
				t.Errorf("got %d findings, want %d", found, component.branches)
			}
			if taken > longComponentLimit {
				t.Errorf("took %s, limit %s", taken, longComponentLimit)
			}
		})
	}
}

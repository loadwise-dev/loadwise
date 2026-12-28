package checkrun

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func (c *Context) startDismissals(directory string) {
	c.Env.Dismissals = finish.NewDismissals(c.Env, directory)
	c.Env.Dismissals.Editor = c.Getenv("LOADWISE_EDITOR_SCAN") == "1"
	c.Env.Dismissals.IsProjectRule = c.isProjectRule
}

// Standalone checks load their settings after starting the dismissal store.
func (c *Context) isProjectRule(ruleID string) bool {
	if c.check.Settings == nil {
		return false
	}
	for _, rule := range c.check.Settings.DeclarativeRules {
		if rule.RuleID == ruleID {
			return true
		}
	}
	return false
}

// A baseline write can run the checkers separately. Print the total once,
// including each warning only once even if the unused check runs them again.
type dismissalNotices struct {
	count    int
	warnings []string
}

func (notices *dismissalNotices) add(dismissals *finish.Dismissals) {
	notices.count += dismissals.Count()
	notices.warnings = append(notices.warnings, dismissals.Warnings()...)
}

func (notices dismissalNotices) String() string {
	var output strings.Builder
	slices.Sort(notices.warnings)
	for _, warning := range slices.Compact(notices.warnings) {
		output.WriteString(text.TerminalSafe(warning))
		output.WriteByte('\n')
	}
	if notices.count > 0 {
		noun := "findings"
		if notices.count == 1 {
			noun = "finding"
		}
		fmt.Fprintf(&output, "Dismissed %d %s via .loadwise/dismissed.json.\n", notices.count, noun)
	}
	return output.String()
}

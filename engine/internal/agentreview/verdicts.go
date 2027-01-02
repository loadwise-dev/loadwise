package agentreview

// `agent verdicts list | revoke | stats`: the saved false-positive and intentional decisions that keep findings out of
// later reports, made visible and reversible.

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const verdictsUsage = "Usage: loadwise agent verdicts list [--rule <rule-id>] [--json]\n" +
	"       loadwise agent verdicts revoke <finding-id> | --rule <rule-id>\n" +
	"       loadwise agent verdicts stats [--json]\n" +
	"Verdicts are saved by `loadwise agent verify --save`. Revoking one brings its finding back on the next scan.\n" +
	"Stats are computed from local review history only; nothing is sent anywhere."

func verdictValue(saved checkrun.SavedOutcome) *jsv.Object {
	value := jsv.NewObject(
		jsv.Member{Key: "id", Value: saved.ID},
		jsv.Member{Key: "checker", Value: saved.Checker},
		jsv.Member{Key: "ruleId", Value: saved.RuleID},
		jsv.Member{Key: "file", Value: saved.RootFile},
	)
	if saved.Line != nil {
		value.Set("line", float64(*saved.Line))
	}
	value.Set("status", saved.Status)
	value.Set("evidence", saved.Evidence)
	return value
}

func formatVerdicts(verdicts []checkrun.SavedOutcome) string {
	if len(verdicts) == 0 {
		return "No remembered verdicts."
	}
	var lines []string
	for _, saved := range verdicts {
		line := ""
		if saved.Line != nil && *saved.Line != 0 {
			line = ":" + strconv.Itoa(*saved.Line)
		}
		lines = append(lines, saved.ID+" "+saved.RuleID+" "+saved.RootFile+line+" ("+saved.Status+")", "  "+saved.Evidence)
	}
	lines = append(lines, strconv.Itoa(len(verdicts))+" verdict(s). Revoke one with: loadwise agent verdicts revoke <id>")
	// Saved evidence and file names come from reports and the project.
	return system.TerminalSafe(strings.Join(lines, "\n"))
}

// ruleStats is the local share of a rule's reviewed findings that turned out to need no change.
type ruleStats struct {
	ruleID                                                   string
	reviewed, falsePositive, intentional, fixedCount, proven int
}

func (stats ruleStats) falsePositiveRate() float64 {
	return float64(stats.falsePositive) / float64(stats.reviewed)
}

func (stats ruleStats) value() *jsv.Object {
	count := func(key string, value int) jsv.Member { return jsv.Member{Key: key, Value: float64(value)} }
	return jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: stats.ruleID},
		count("reviewed", stats.reviewed),
		count("falsePositive", stats.falsePositive),
		count("intentional", stats.intentional),
		count("fixed", stats.fixedCount),
		count("verified", stats.proven),
		jsv.Member{Key: "falsePositiveRate", Value: stats.falsePositiveRate()},
	)
}

func verdictStats(recorded []checkrun.SavedOutcome) []ruleStats {
	recorded = slices.DeleteFunc(recorded, func(outcome checkrun.SavedOutcome) bool { return outcome.RuleID == "" })
	latest := fixhistory.LatestByReviewKey(recorded, func(outcome checkrun.SavedOutcome) fixhistory.ReviewKey {
		return fixhistory.ReviewKey{Checker: outcome.Checker, ID: outcome.ID, RootFile: outcome.RootFile}
	})
	byRule := map[string]*ruleStats{}
	for _, outcome := range latest {
		if outcome.Status == "deferred" {
			continue
		}
		stats := byRule[outcome.RuleID]
		if stats == nil {
			stats = &ruleStats{ruleID: outcome.RuleID}
			byRule[outcome.RuleID] = stats
		}
		stats.reviewed++
		switch outcome.Status {
		case "false-positive":
			stats.falsePositive++
		case "intentional":
			stats.intentional++
		case "fixed":
			stats.fixedCount++
		case "verified":
			stats.proven++
		}
	}
	listed := []ruleStats{}
	for _, stats := range byRule {
		listed = append(listed, *stats)
	}
	slices.SortFunc(listed, func(left, right ruleStats) int {
		if left.reviewed != right.reviewed {
			return right.reviewed - left.reviewed
		}
		return jskit.LocaleCompare(left.ruleID, right.ruleID)
	})
	return listed
}

func formatStats(stats []ruleStats) string {
	if len(stats) == 0 {
		return "No reviewed findings in local history."
	}
	lines := make([]string, len(stats))
	for index, rule := range stats {
		// Number.toFixed(0) rounds a half up.
		lines[index] = fmt.Sprintf("%s  n=%d  false-positive %.0f%% (%d fp, %d intentional, %d fixed, %d verified)",
			rule.ruleID, rule.reviewed, math.Floor(rule.falsePositiveRate()*100+0.5),
			rule.falsePositive, rule.intentional, rule.fixedCount, rule.proven)
	}
	return strings.Join(lines, "\n")
}

func runList(cwd string, args []string, stdout io.Writer) error {
	parsed, err := parseArgs(args, false, stringOption("rule"), boolean("json", ""))
	if err != nil {
		return err
	}
	var rule *string
	if value, given := parsed.Strings["rule"]; given {
		rule = &value
	}
	verdicts := listVerdicts(cwd, rule)
	if !parsed.Booleans["json"] {
		fmt.Fprintln(stdout, formatVerdicts(verdicts))
		return nil
	}
	listed := []any{}
	for _, saved := range verdicts {
		listed = append(listed, verdictValue(saved))
	}
	fmt.Fprintln(stdout, jsv.MustStringify(jsv.NewObject(jsv.Member{Key: "verdicts", Value: listed}), 0))
	return nil
}

func runRevoke(cwd string, args []string, stdout io.Writer) error {
	parsed, err := parseArgs(args, true, stringOption("rule"))
	if err != nil {
		return err
	}
	var selection fixhistory.Selection
	if len(parsed.Positionals) > 0 {
		selection.ID = &parsed.Positionals[0]
	}
	if value, given := parsed.Strings["rule"]; given {
		selection.Rule = &value
	}
	if len(parsed.Positionals) > 1 || (selection.ID == nil) == (selection.Rule == nil) {
		return failf(verdictsUsage)
	}
	revoked, err := fixhistory.Forget(cwd, selection)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "{\"revoked\":%d}\n", revoked)
	return nil
}

func runStats(cwd string, args []string, stdout io.Writer) error {
	parsed, err := parseArgs(args, false, boolean("json", ""))
	if err != nil {
		return err
	}
	stats := verdictStats(checkrun.RecordedVerdicts(cwd))
	suggestions, err := suggestModels(savedFalsePositives(cwd, nil), fixhistory.FindProjectRoot(cwd))
	if err != nil {
		return err
	}
	if !parsed.Booleans["json"] {
		lines := append([]string{formatStats(stats)}, formatSuggestions(suggestions)...)
		fmt.Fprintln(stdout, system.TerminalSafe(strings.Join(lines, "\n")))
		return nil
	}
	rules, models := []any{}, []any{}
	for _, rule := range stats {
		rules = append(rules, rule.value())
	}
	for _, suggestion := range suggestions {
		models = append(models, suggestion.value())
	}
	fmt.Fprintln(stdout, jsv.MustStringify(jsv.NewObject(
		jsv.Member{Key: "rules", Value: rules}, jsv.Member{Key: "modelSuggestions", Value: models}), 0))
	return nil
}

func runVerdicts(cwd string, args []string, stdout io.Writer) (int, error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(stdout, verdictsUsage)
		if len(args) == 0 {
			return 2, nil
		}
		return 0, nil
	}
	command, rest := args[0], args[1:]
	if slices.Contains(rest, "--help") || slices.Contains(rest, "-h") {
		fmt.Fprintln(stdout, verdictsUsage)
		return 0, nil
	}
	run := map[string]func(string, []string, io.Writer) error{"list": runList, "revoke": runRevoke, "stats": runStats}[command]
	if run == nil {
		return 0, failf(verdictsUsage)
	}
	return 0, run(cwd, rest, stdout)
}

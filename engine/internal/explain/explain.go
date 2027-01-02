// Package explain is `loadwise explain`: the description of a rule, read from the rule data.
package explain

import (
	"errors"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/clihelp"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Checker is one checker's names: the word the command line takes and the key of its report.
type Checker struct {
	Name, JSONKey, Title string
}

// Checkers are the pillars of lib/shared/reporting/pillars.ts, in report order.
var Checkers = []Checker{
	{"perf", "performance", "Performance"},
	{"rel", "reliability", "Reliability"},
	{"maint", "maintainability", "Maintainability"},
	{"sec", "security", "Security"},
	{"a11y", "accessibility", "Accessibility"},
}

var options = []lwconfig.Option{
	{Name: "help", Type: "boolean", Short: "h"},
	{Name: "list", Type: "boolean"},
	{Name: "checker", Type: "string"},
	{Name: "search", Type: "string"},
}

var languagePrefix = regexp.MustCompile(`^(python|csharp|java|kotlin|go|rust|php|ruby)-`)

// Run is runExplain: what the command prints, or the failure it ends with.
func Run(args []string) (string, error) {
	parsed, err := lwconfig.ParseArgs(args, options)
	if err != nil {
		return "", err
	}
	checker, hasChecker := parsed.Strings["checker"]
	search, hasSearch := parsed.Strings["search"]
	switch {
	case parsed.Booleans["help"]:
		return clihelp.Text("explain") + "\n", nil
	case parsed.Booleans["list"] && len(parsed.Positionals) == 0:
		return listRules(checker, hasChecker, search)
	case !parsed.Booleans["list"] && !hasChecker && !hasSearch && len(parsed.Positionals) == 1:
		return explainRule(parsed.Positionals[0])
	}
	return "", errors.New(clihelp.Text("explain"))
}

func explainRule(ruleID string) (string, error) {
	rules := &data.Get().Rules
	pillar := rules.PillarOf(ruleID)
	if pillar == "" {
		var all []string
		for _, candidate := range rules.PillarOrder {
			all = append(all, data.ImpactOrder(candidate)...)
		}
		return "", errors.New(`Unknown rule "` + ruleID + `".` + system.DidYouMean(ruleID, all) +
			" Use the rule name shown before the #finding-id, or run loadwise explain --list --search <keyword>.")
	}
	accessibility := pillar == "accessibility"
	language := "typescript"
	if accessibility {
		language = "html"
	} else if match := languagePrefix.FindStringSubmatch(ruleID); match != nil {
		language = match[1]
	}
	tables := rules.Pillars[pillar]
	title := pillar
	for _, checker := range Checkers {
		if checker.JSONKey == pillar {
			title = checker.Title
		}
	}
	lines := []string{ruleID + " (" + title + ", default impact " + tables.ImpactByRule[ruleID] + ")",
		tables.DescriptionByRule[ruleID]}
	if accessibility {
		if criteria := rules.WcagCriteriaByRule[ruleID]; len(criteria) > 0 {
			lines = append(lines, "WCAG 2.2: "+strings.Join(criteria, ", "))
		}
	}
	if url := rules.ByRule[ruleID].DocURL; url != nil && *url != "" {
		lines = append(lines, "Documentation: "+*url)
	}
	if example, found := exampleOf(pillar, ruleID, language); found {
		lines = append(lines, "", "Example change", example.Code)
		if example.Note != nil && *example.Note != "" {
			lines = append(lines, "", *example.Note)
		}
	}
	if slices.Contains(rules.ConfiguredRuleIDs, ruleID) && !slices.Contains(rules.SubcommandScanRules, ruleID) {
		if finish.CanDismiss(ruleID) && (language == "typescript" || language == "html") {
			lines = append(lines, "",
				`To accept one JS, TS, JSX or TSX finding, add "// loadwise-reviewed `+ruleID+` -- <reason>" on the line above.`,
				`Between JSX children, write "{/* loadwise-reviewed `+ruleID+` -- <reason> */}" instead.`)
		}
		lines = append(lines, `To turn this rule off, set "rules": {"`+ruleID+`": "off"} in loadwise.config.json.`)
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// exampleOf is the pillar's exampleFor with an empty message. The maintainability checker has its own examples.
func exampleOf(pillar, ruleID, language string) (data.Example, bool) {
	if pillar != "maintainability" {
		return finish.ExampleFor(ruleID, language, "")
	}
	found := ruledata.MaintainabilityExample(ruleID, language, "")
	if found == nil {
		return data.Example{}, false
	}
	return data.Example{Language: found.Language, Code: found.Code, Note: &found.Note}, true
}

func listRules(checker string, hasChecker bool, search string) (string, error) {
	var selected []Checker
	for _, candidate := range Checkers {
		if !hasChecker || candidate.JSONKey == checker || candidate.Name == checker {
			selected = append(selected, candidate)
		}
	}
	if len(selected) == 0 {
		return "", errors.New(`Invalid checker "` + checker + `". Use perf, rel, maint, sec, or a11y.`)
	}
	query := jskit.ToLowerCase(jskit.Trim(search))
	var matches []string
	for _, candidate := range selected {
		tables := data.Get().Rules.Pillars[candidate.JSONKey]
		ids := slices.Sorted(slices.Values(data.ImpactOrder(candidate.JSONKey)))
		for _, id := range ids {
			if strings.Contains(jskit.ToLowerCase(id+" "+tables.DescriptionByRule[id]), query) {
				matches = append(matches, id+" ("+candidate.Title+", default impact "+tables.ImpactByRule[id]+")")
			}
		}
	}
	if len(matches) == 0 {
		return "No matching rules.\n", nil
	}
	return strings.Join(matches, "\n") + "\n", nil
}

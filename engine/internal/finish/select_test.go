package finish

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestSettingsApplyMatchesRecordings(t *testing.T) {
	eachRecordedCall(t, "shared/config.js#settings.apply", func(t *testing.T, call recorded) {
		env := testEnv(call.Cwd)
		settings := call.settings(env)
		if settings == nil {
			t.Fatal("no recorded createSettings before the call")
		}
		findings := objects(cloned(call.Args[0]))
		fileBase, _ := call.Args[1].(string)
		sameJSON(t, "kept findings", settings.Apply(findings, fileBase), call.Returned)
	})
}

func TestExitCountAndWarningNoteMatchRecordings(t *testing.T) {
	eachRecordedCall(t, "shared/config.js#settings.warningNote", func(t *testing.T, call recorded) {
		settings := call.settings(testEnv(call.Cwd))
		if got := settings.WarningNote(objects(call.Args[0])); got != call.Returned {
			t.Errorf("warningNote = %q, recorded %v", got, call.Returned)
		}
	})
	eachRecordedCall(t, "shared/config.js#settings.exitCount", func(t *testing.T, call recorded) {
		settings := call.settings(testEnv(call.Cwd))
		isContract := contractPredicate(t, call)
		got := settings.ExitCount(objects(call.Args[0]), isContract, shownWithoutContextual(call))
		if want, _ := call.Returned.(float64); float64(got) != want {
			t.Errorf("exitCount = %d, recorded %v", got, call.Returned)
		}
	})
}

// contractPredicate rebuilds the isContract argument from the recorded function source: undefined, or the pillar's
// contract rules.
func contractPredicate(t *testing.T, call recorded) func(*jsv.Object) bool {
	if len(call.Args) < 2 || jsv.IsUndefined(call.Args[1]) {
		return nil
	}
	var contracts []string
	switch parent := call.parent(); {
	case parent != nil && parent.Name == "shared/reporting/source-report.js#printResult":
		contracts = rules().Pillars["security"].ContractRules
	case parent != nil && parent.Name == "performance/cli/cli-output.js#printResult":
		contracts = append(append(contracts, rules().Pillars["performance"].ContractRules...), rules().Pillars["reliability"].ContractRules...)
	default:
		contracts = rules().Pillars["maintainability"].ContractRules
	}
	return func(finding *jsv.Object) bool { return contains(contracts, finding.Str("ruleId")) }
}

func shownWithoutContextual(call recorded) func(*jsv.Object) bool {
	if len(call.Args) < 3 || jsv.IsUndefined(call.Args[2]) {
		return nil
	}
	contracts := rules().Pillars["maintainability"].ContractRules
	return func(finding *jsv.Object) bool { return contains(contracts, finding.Str("ruleId")) }
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func TestImpactStagesMatchRecordings(t *testing.T) {
	eachRecordedCall(t, "shared/reporting/impact-levels.js#annotateImpact", func(t *testing.T, call recorded) {
		table := map[string]string{}
		if object, ok := call.Args[1].(*jsv.Object); ok {
			for _, member := range object.Members() {
				table[member.Key], _ = member.Value.(string)
			}
		}
		sameJSON(t, "annotated", AnnotateImpact(objects(cloned(call.Args[0])), table), call.Returned)
	})
	eachRecordedCall(t, "shared/reporting/impact-levels.js#filterMinImpact", func(t *testing.T, call recorded) {
		minImpact := ""
		if len(call.Args) > 1 {
			minImpact, _ = call.Args[1].(string)
		}
		sameJSON(t, "filtered", FilterMinImpact(objects(cloned(call.Args[0])), minImpact), call.Returned)
	})
	eachRecordedCall(t, "shared/reporting/impact-levels.js#sortByImpactWithinFiles", func(t *testing.T, call recorded) {
		sameJSON(t, "sorted", SortByImpactWithinFiles(objects(cloned(call.Args[0]))), call.Returned)
	})
}

// selectOptions reads the PrintValues a selectFindings call received.
func selectOptions(env *Env, values *jsv.Object) SelectOptions {
	options := SelectOptions{
		Pillar:    values.Str("sourcePillar"),
		Ignore:    stringsOf(values.Get("ignore")),
		MinImpact: values.Str("min-impact"),
	}
	if recordedSettings, ok := values.Get("settings").(*golden.Settings); ok {
		options.Settings = NewSettings(env, settingsInput(recordedSettings))
	}
	if include, ok := values.Get("include-contextual").(bool); ok {
		options.IncludeContextual = &include
	}
	return options
}

func skippedFor(options SelectOptions, values *jsv.Object) SkippedRules {
	enabled, _ := values.Get("skip-hidden-rules").(bool)
	mayShow := func(string) bool { return false }
	if options.Settings != nil {
		mayShow = options.Settings.MayShowHiddenRule
	}
	return SelectSkippedRules(enabled, mayShow)
}

func TestSelectFindingsMatchesRecordings(t *testing.T) {
	for stage, security := range map[string]bool{
		"performance/cli/cli-output.js#selectFindings":     false,
		"shared/reporting/source-report.js#selectFindings": true,
	} {
		eachRecordedCall(t, stage, func(t *testing.T, call recorded) {
			env := testEnv(call.Cwd)
			report, _ := cloned(call.Args[0]).(*jsv.Object)
			values, _ := call.Args[1].(*jsv.Object)
			options := selectOptions(env, values)
			skipped := skippedFor(options, values)
			var findings []*jsv.Object
			if security {
				findings = env.SelectSecurityFindings(report, skipped, options)
			} else {
				findings = env.SelectSourceFindings(report, skipped, options)
			}
			sameJSON(t, "selected", findings, call.Returned)
			sameJSON(t, "report", report, call.After[0])
		})
	}
}

func TestDropSkippedRulesMatchesRecordings(t *testing.T) {
	eachRecordedCall(t, "shared/reporting/skipped-rules.js#dropSkippedRules", func(t *testing.T, call recorded) {
		parent := call.parent()
		if parent == nil {
			t.Skip("no recorded caller")
		}
		env := testEnv(call.Cwd)
		values, _ := parent.Args[1].(*jsv.Object)
		skipped := skippedFor(selectOptions(env, values), values)
		report, _ := cloned(call.Args[0]).(*jsv.Object)
		pillar, _ := call.Args[1].(string)
		skipped.Drop(report, pillar)
		sameJSON(t, "report", report, call.After[0])
	})
}

package finish

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/maint"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func optionalStringOf(object *jsv.Object, key string) *string {
	if value, ok := object.Get(key).(string); ok {
		return &value
	}
	return nil
}

func maintOutputOf(argument jsv.Value, cwd string) text.MaintOptions {
	options, _ := argument.(*jsv.Object)
	values := options.Object("values")
	policy := options.Object("policy")
	var boundaries []any
	if policy != nil {
		boundaries, _ = policy.Get("boundaries").([]any)
	}
	directory, _ := options.Get("directory").(string)
	engine, _ := values.Get("engine").(string)
	return text.MaintOptions{
		Format:    options.Str("format"),
		Root:      options.Str("root"),
		Cwd:       cwd,
		Directory: directory,
		Values: text.MaintValues{
			Config:            optionalStringOf(values, "config"),
			LoadwiseConfig:    optionalStringOf(values, "loadwise-config"),
			Workspace:         stringsOf(values.Get("workspace")),
			Ignore:            stringsOf(values.Get("ignore")),
			Engine:            engine,
			Staged:            jsv.Truthy(values.Get("staged")),
			ChangedSince:      optionalStringOf(values, "changed-since"),
			IncludeContextual: jsv.Truthy(values.Get("include-contextual")),
		},
		PolicyHasBoundaries: len(boundaries) > 0,
		Windows:             true,
		Render:              renderer(cwd),
	}
}

func firstCall(process *golden.Process, name string) *golden.Call {
	if calls := process.Find(name); len(calls) > 0 {
		return calls[0]
	}
	return nil
}

// TestFinishMaintMatchesRecordings finishes each recorded maintainability scan from the findings its id stage
// received, with JavaScript's site fixes, and compares the printed report and the report after printing.
func TestFinishMaintMatchesRecordings(t *testing.T) {
	compared := 0
	tally := &fallbackTally{reasons: map[string]int{}}
	registry := maint.Builders()
	needsJavaScript := PortedExcept(maint.AllJavaScriptRules(), func(ruleID string) bool { _, ok := registry[ruleID]; return ok })
	defer tally.log(t, "maintainability (fallbacks with the ported builders)")
	eachRecordedCall(t, "maintainability/cli.js#printScanReport", func(t *testing.T, call recorded) {
		ids := firstCall(call.process, "maintainability/cli/finding-ids.js#assignFindingIds")
		filter := firstCall(call.process, "maintainability/cli.js#filterAdvisories")
		if ids == nil || filter == nil {
			t.Skip("the scan's earlier stages were not recorded")
		}
		options, _ := call.Args[1].(*jsv.Object)
		if jsv.Truthy(options.Get("baseline")) || jsv.Truthy(options.Get("changes")) {
			t.Skip("baseline or changed lines fall back to JavaScript")
		}
		env := testEnv(call.Cwd)
		report := cloned(filter.Args[0]).(*jsv.Object)
		report.Set("findings", cloned(ids.Args[0]))
		minImpact, _ := filter.Args[1].(string)
		recordedFixes := map[string]jsv.Value{}
		if attach := firstCall(call.process, "maintainability/cli/site-fix.js#attachSiteFixes"); attach != nil {
			for _, finding := range objects(attach.After[0]) {
				if fix := finding.Get("fix"); !jsv.IsUndefined(fix) {
					recordedFixes[finding.Str("id")] = fix
				}
			}
		}
		mode := "default"
		if parts := strings.Split(t.Name(), "/"); len(parts) > 2 && strings.HasSuffix(parts[2], "-all") {
			mode = "all-findings"
		}
		pending := UnportedFixRules(objects(call.Args[0].(*jsv.Object).Get("findings")), needsJavaScript)
		tally.add(prefixed(mode+" fix ", pending)...)
		if len(pending) > 0 {
			tally.add(mode + " report falls back")
		} else {
			tally.add(mode + " report in Go")
		}
		outcome := env.FinishMaint(MaintRun{
			Report:            report,
			Root:              options.Str("root"),
			Settings:          recorded{Call: filter, process: call.process}.settings(env),
			MinImpact:         minImpact,
			IncludeContextual: jsv.Truthy(filter.Args[2]),
			AttachFixes: func(findings []*jsv.Object) []string {
				for _, finding := range findings {
					if fix, ok := recordedFixes[finding.Str("id")]; ok {
						finding.Set("fix", jsv.Clone(fix))
					}
				}
				return nil
			},
			Output: maintOutputOf(call.Args[1], call.Cwd),
		})
		if outcome.Stdout != call.Stdout {
			t.Errorf("stdout differs\n got: %s\nwant: %s", clip(outcome.Stdout), clip(call.Stdout))
		}
		sameJSON(t, "report", report, call.After[0])
		compared++
	})
	t.Logf("%d maintainability reports finished end to end", compared)
}

package coresuspicious

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

const unitID = "R-rel-core-suspicious"

func init() {
	register := func(name string, check func(*rule.Context, string) []*rule.Finding, rules ...string) {
		rule.Register(rule.Entry{
			Hook: rel.HookFile, Name: name, Unit: unitID, Rules: rules,
			File: func(context *rule.Context) {
				for _, finding := range check(context, rel.RelativeFile(context)) {
					context.Emit(finding)
				}
			},
		})
	}
	// standalone-sources.ts runs checkSwallowedErrors, without a checker, on files no program holds. It asks the guard
	// alone about a file that does not parse, to list the file only when the rule would have read it.
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "swallowed-errors#checkSwallowedErrors", Unit: unitID, Rules: []string{"swallowed-error"},
		Standalone: true,
		Guard: func(context *rule.Context) bool {
			return SwallowedErrorApplies(context, rel.RelativeFile(context), nil)
		},
		File: func(context *rule.Context) {
			for _, finding := range CheckSwallowedErrors(context, rel.RelativeFile(context), nil) {
				context.Emit(finding)
			}
		},
	})
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "suspicious-logic#checkSuspiciousLogic", Unit: unitID,
		Rules: []string{"assignment-in-condition", "loop-index-past-length", "nan-comparison", "invalid-typeof-comparison", "unreachable-code"},
		File: func(context *rule.Context) {
			for _, finding := range CheckSuspiciousLogic(context, rel.RelativeFile(context)) {
				context.Emit(finding)
			}
		},
		Direct: func(context *rule.Context, arguments map[string]json.RawMessage) {
			var options core.CompilerOptions
			_ = json.Unmarshal(arguments["options"], &options)
			file := rel.RelativeFile(context)
			for _, finding := range checkSuspiciousLogic(context, file, &options) {
				context.Emit(finding)
			}
		},
	})
	register("test-cleanup-after-await#checkTestCleanupAfterAwait", CheckTestCleanupAfterAwait, "test-cleanup-after-await")
	register("switch-exhaustive#checkSwitchExhaustive", CheckSwitchExhaustive, "switch-not-exhaustive")
}

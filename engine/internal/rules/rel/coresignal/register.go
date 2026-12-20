package coresignal

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const unitID = "R-rel-core-signal"

// The remaining checks run inside checkReactBugs, immediately after checkClientEnvironment.
func init() {
	rule.RegisterDirect(rule.Direct{
		Checker: "rel", Entry: "checkSignalMutations", Unit: unitID,
		Run: func(call *rule.DirectCall) ([]*rule.Finding, error) {
			if call.Context == nil || call.Context.Checker == nil {
				return nil, rule.Unsupported("checkSignalMutations requires a source file and type checker")
			}
			file := call.ReportedAs
			if file == "" {
				file = call.Target
			}
			return CheckSignalMutations(call.Context, file), nil
		},
	})
	emitTerminators := func(context *rule.Context) {
		for _, finding := range CheckInsertTerminators(context.File, rel.RelativeFile(context)) {
			context.Emit(finding)
		}
	}
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "sql-insert-terminator#checkInsertTerminators", Unit: unitID,
		Rules: []string{"sql-insert-truncated-at-semicolon"},
		File:  emitTerminators,
		// Direct callers pass a parsed file without a checker. Standalone scans skip this rule.
		Direct: func(context *rule.Context, _ map[string]json.RawMessage) {
			emitTerminators(context)
		},
	})
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "same-file-io#checkSameFileStreams", Unit: unitID,
		Rules: []string{"same-file-stream-truncation"},
		File: func(context *rule.Context) {
			for _, finding := range CheckSameFileStreams(context, rel.RelativeFile(context)) {
				context.Emit(finding)
			}
		},
	})
	emitWriteCounts := func(context *rule.Context, strictNullChecks bool) {
		for _, finding := range CheckDiscardedWriteCounts(context, rel.RelativeFile(context), strictNullChecks) {
			context.Emit(finding)
		}
	}
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "short-write#checkDiscardedWriteCounts", Unit: unitID,
		Rules: []string{"discarded-file-write-count"},
		File: func(context *rule.Context) {
			emitWriteCounts(context, context.StrictNullChecks())
		},
		Direct: func(context *rule.Context, arguments map[string]json.RawMessage) {
			var strictNullChecks bool
			_ = json.Unmarshal(arguments["strictNullChecks"], &strictNullChecks)
			emitWriteCounts(context, strictNullChecks)
		},
	})
}

//go:build lwonly && lwonly_R_rel_core_signal && !lwonly_R_rel_core_json_react

package coresignal

import (
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/rel"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
)

// In an isolated unit build the parent checkReactBugs is absent. Replay just its
// signal calls in its slot, with the same source guard and order (react-bugs.ts).
func init() {
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "react-bugs#checkReactBugs", Unit: unitID,
		Rules: []string{
			"angular-async-effect-callback", "solid-async-effect-callback",
			"solid-effect-writes-read-signal", "svelte-async-effect-callback", "vue-async-effect-callback",
			string(angularMutation), string(litMutation), string(solidMutation),
		},
		File: func(context *rule.Context) {
			file := rel.RelativeFile(context)
			if coreresource.IsIgnoredSource(context.FS(), context.File, file) {
				return
			}
			for _, finding := range CheckSignalEffects(context, file) {
				context.Emit(finding)
			}
			for _, finding := range CheckSignalMutations(context, file) {
				context.Emit(finding)
			}
		},
	})
}

package frontendjsx

import (
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

const unitID = "R-perf-frontend-jsx"

// The other entry functions of this unit (CheckJsxElement, the lifecycle and Vue mount checks) are called by
// checkFrontendNode and the framework dispatchers of R-perf-frontend-frontend and R-perf-frontend-frontend-2.
func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookFileEndFull,
		Name:  "frontend/next-fetch-waterfall#checkNextPageFetches",
		Unit:  unitID,
		Rules: []string{"next-server-fetch-waterfall"},
		File:  func(context *rule.Context) { CheckNextPageFetches(context.File, context) },
	})
}

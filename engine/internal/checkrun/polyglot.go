package checkrun

import (
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
)

// polyglotScan is the plan's Polyglot hook: the maintainability scan of non-JavaScript sources with the package's
// ast-grep binary.
func polyglotScan(packageRoot string) func(plan.PolyglotRequest) (plan.PolyglotResult, error) {
	return func(request plan.PolyglotRequest) (plan.PolyglotResult, error) {
		result, err := polyglot.Analyze(polyglot.Request{Root: request.Root, Files: request.Files,
			HeaderLanguages: request.HeaderLanguages,
			PackageRoot:     packageRoot, ParameterLimit: request.ParameterLimit, SkipHidden: request.SkipHidden})
		return plan.PolyglotResult{Analysis: result.Analysis, Notes: result.Notes, Unsupported: result.Unsupported}, err
	}
}

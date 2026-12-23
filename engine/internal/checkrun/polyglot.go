package checkrun

import (
	"context"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
)

type parserScan func(plan.PolyglotRequest) (plan.PolyglotResult, error)

// Planning and execution can outlive a timeout. Stop admissions, then give running parser
// calls time to reap their children and remove temporary inputs before the CLI exits.
func withParserLifetime(analyze func(context.Context, plan.PolyglotRequest) (plan.PolyglotResult, error)) (parserScan, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var running int
	cleaned := make(chan struct{})
	scan := func(request plan.PolyglotRequest) (plan.PolyglotResult, error) {
		mu.Lock()
		if err := ctx.Err(); err != nil {
			mu.Unlock()
			return plan.PolyglotResult{}, err
		}
		running++
		mu.Unlock()
		defer func() {
			mu.Lock()
			running--
			if running == 0 && ctx.Err() != nil {
				close(cleaned)
			}
			mu.Unlock()
		}()
		return analyze(ctx, request)
	}
	stop := func() {
		cancel()
		mu.Lock()
		wait := running > 0
		mu.Unlock()
		if wait {
			select {
			case <-cleaned:
			case <-time.After(time.Second):
			}
		}
	}
	return scan, stop
}

// polyglotScan is the plan's Polyglot hook: the maintainability scan of non-JavaScript sources with the package's
// ast-grep binary.
func polyglotScan(packageRoot string) func(plan.PolyglotRequest) (plan.PolyglotResult, error) {
	analyze := polyglotAnalyzer(packageRoot)
	return func(request plan.PolyglotRequest) (plan.PolyglotResult, error) {
		return analyze(context.Background(), request)
	}
}

func polyglotAnalyzer(packageRoot string) func(context.Context, plan.PolyglotRequest) (plan.PolyglotResult, error) {
	return func(ctx context.Context, request plan.PolyglotRequest) (plan.PolyglotResult, error) {
		result, err := polyglot.AnalyzeContext(ctx, polyglot.Request{Root: request.Root, Files: request.Files,
			HeaderLanguages: request.HeaderLanguages,
			PackageRoot:     packageRoot, ParameterLimit: request.ParameterLimit, SkipHidden: request.SkipHidden})
		return plan.PolyglotResult{Analysis: result.Analysis, Notes: result.Notes, Unsupported: result.Unsupported}, err
	}
}

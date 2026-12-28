package plan

import (
	"encoding/json"
	"strconv"
	"sync/atomic"
	"time"
)

// polyglotCall is a Polyglot call running beside the maint engine scan.
type polyglotCall struct {
	done     chan struct{}
	result   PolyglotResult
	err      error
	panicked any
	elapsed  time.Duration
}

var polyglotTokens atomic.Int64

func nextPolyglotToken() string {
	return "polyglot-" + strconv.FormatInt(polyglotTokens.Add(1), 10)
}

func startPolyglot(analyze func(PolyglotRequest) (PolyglotResult, error), request PolyglotRequest) *polyglotCall {
	call := &polyglotCall{done: make(chan struct{})}
	go func() {
		defer close(call.done)
		started := time.Now()
		defer func() {
			call.elapsed = time.Since(started)
			call.panicked = recover()
		}()
		call.result, call.err = analyze(request)
	}()
	return call
}

// await is the engine's wait for the analysis JSON; false leaves the failure to settlePolyglot.
func (call *polyglotCall) await() (json.RawMessage, bool) {
	<-call.done
	ok := call.panicked == nil && call.err == nil && call.result.Unsupported == ""
	return call.result.Analysis, ok
}

// settlePolyglot waits for a pending analysis. Its failure replaces whatever the plan found after starting it, as
// when Polyglot ran first; its panic is raised here, on the goroutine that called Polyglot then.
func (run *maintRun) settlePolyglot() {
	if run.pending == nil {
		return
	}
	call := run.pending
	<-call.done
	if call.panicked != nil {
		panic(call.panicked)
	}
	run.polyglot = call.elapsed
	run.takePolyglot(call.result, call.err)
}

// takePolyglot records what an analysis means for the run; false when the run cannot use it.
func (run *maintRun) takePolyglot(result PolyglotResult, err error) bool {
	switch {
	case err != nil:
		run.err, run.unsupported = &Error{Message: err.Error(), ExitCode: 1}, ""
	case result.Unsupported != "":
		run.err, run.unsupported = nil, result.Unsupported
	default:
		run.notes = append(run.notes, result.Notes...)
		return true
	}
	return false
}

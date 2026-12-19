// Port of lib/performance/parallel/program-pool.ts.
package parallel

import (
	"slices"
	"strings"
)

// V8's own stack limit on the main thread; a worker keeps Node's reserve below the size it is given.
const mainStackKilobytes = 984
const workerStackReserveKilobytes = 192

// How long the waiting main thread sleeps before it looks at the ports again without a wake-up.
const pollMilliseconds = 1000

// How long the supervisor may go without a heartbeat before the main thread scans the remaining jobs itself. It beats
// every second from an otherwise idle event loop, so only a supervisor that never started or has died stays silent.
const defaultSilenceLimitMilliseconds = 30_000

// mainScriptOptions apply only to the main entry script, each with a value. A worker that inherits them fails to
// start. (A function: no package-level state.)
func isMainScriptOption(name string) bool {
	switch name {
	case "--input-type", "-e", "--eval", "-p", "--print", "-pe":
		return true
	}
	return false
}

// refusedOptionsPrefix is the text Node names the options a worker refuses after, as the /invalid execArgv flags: (.+)$/
// pattern matches it.
const refusedOptionsPrefix = "invalid execArgv flags: "

const silentSupervisor = "the worker supervisor stopped responding"

// workerExecArgv is the main thread's Node options without the ones that only apply to its own entry script, such as
// `--input-type`, or nil when it has none and workers can inherit them. Inherited options that a worker cannot use
// are ignored, while the same options given explicitly make the worker refuse to start.
func workerExecArgv(execArgv []string) []string {
	kept := []string{}
	for index := 0; index < len(execArgv); index++ {
		option := execArgv[index]
		name, _, _ := strings.Cut(option, "=")
		if !isMainScriptOption(name) {
			kept = append(kept, option)
		} else if name == option {
			// Written as two arguments, the value follows the option.
			index++
		}
	}
	if len(kept) == len(execArgv) {
		return nil
	}
	return kept
}

// refusedOptions is the options Node named in an ERR_WORKER_INVALID_EXEC_ARGV error message, or nil when the error is
// another one (`code` is the error's code) or names none.
func refusedOptions(code string, message string) []string {
	if code != "ERR_WORKER_INVALID_EXEC_ARGV" {
		return nil
	}
	// /invalid execArgv flags: (.+)$/ without the `s` flag: the capture runs to the end of the last line.
	// exec takes the leftmost occurrence of the prefix whose rest of the message holds no line break.
	offset := 0
	for {
		found := strings.Index(message[offset:], refusedOptionsPrefix)
		if found < 0 {
			break
		}
		listed := message[offset+found+len(refusedOptionsPrefix):]
		if listed != "" && !strings.ContainsAny(listed, "\n\r\u2028\u2029") {
			return strings.Split(listed, ", ")
		}
		offset += found + 1
	}
	return nil
}

// withoutRefusedOptions is the options the retried supervisor starts with.
func withoutRefusedOptions(execArgv []string, refused []string) []string {
	return slices.DeleteFunc(slices.Clone(execArgv), func(option string) bool { return slices.Contains(refused, option) })
}

// workerResourceLimits, startSupervisor, lostReports, replyIndex and runInWorkers have no Go counterpart: the
// engine's pool (engine.Run) runs a goroutine per program under a slot channel sized by protocol.Request.Concurrency
// (workerCount of concurrency.go on the Node side), largest first, and streams replies as jobs finish; the heap and
// stack limits belong to the one process, and a silent supervisor cannot occur.

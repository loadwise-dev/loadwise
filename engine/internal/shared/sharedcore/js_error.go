package sharedcore

import "github.com/microsoft/typescript-go/loadwise/internal/rule"

// jsError is an `Error` the TypeScript throws. It travels as a panic, as a throw in a rule does (see the playbook),
// and `caught` is the `catch` of the functions that catch.
type jsError struct {
	message string
}

func (thrown *jsError) Error() string {
	return thrown.message
}

func throwError(message string) {
	panic(&jsError{message: message})
}

// caught runs `body` and reports whether it threw, like `try { body() } catch {}`. A function that is not ported yet
// is no throw of the TypeScript: its panic goes on to the engine, which reports the file as blocked.
func caught(body func()) (thrown bool) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		if notPorted, isNotPorted := recovered.(rule.NotPortedError); isNotPorted {
			panic(notPorted)
		}
		thrown = true
	}()
	body()
	return false
}

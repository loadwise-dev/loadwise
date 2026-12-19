package sharedcore

import (
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func TestCaughtSwallowsAThrownErrorOnly(t *testing.T) {
	if !caught(func() { throwError("boom") }) {
		t.Fatal("a thrown error must be caught")
	}
	if caught(func() {}) {
		t.Fatal("a body that returns has thrown nothing")
	}
	defer func() {
		if _, isNotPorted := recover().(rule.NotPortedError); !isNotPorted {
			t.Fatal("a function that is not ported must reach the engine")
		}
	}()
	caught(func() { panic(rule.NotPorted("H-system", "RunGit")) })
}

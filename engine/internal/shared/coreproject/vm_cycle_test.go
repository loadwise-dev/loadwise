package coreproject

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestACyclicReceiverCannotEstablishAVmMethodReplacement(t *testing.T) {
	project := testprogram.New(t, map[string]string{"case.ts": "var first = second, second = first; sink(first);"})
	receiver := testprogram.SinkArgument(t, project.File(t, "case.ts"), "sink")
	if HasVmMemberReplacement(receiver.Parent, receiver, "runInContext", project.Checker) {
		t.Error("a cycle proves a replacement")
	}
}

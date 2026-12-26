package rule

import "fmt"

// NotPortedError is the panic value of a skeleton function: one whose signature is published so that other units
// compile against it while its body is still to be ported.
type NotPortedError struct {
	// Unit is the porting unit that owns the function (go-port-inventory.json).
	Unit string
	// Function is the Go name of the function.
	Function string
}

func (e NotPortedError) Error() string {
	return fmt.Sprintf("%s.%s is not ported", e.Unit, e.Function)
}

// NotPorted is the whole body of a skeleton function: panic(rule.NotPorted("H-taint", "SummaryOf")). The engine
// reports the file as blocked by that unit instead of as a crash, so the parity harness can tell "waiting for a
// dependency" from "wrong".
func NotPorted(unit string, function string) NotPortedError {
	return NotPortedError{Unit: unit, Function: function}
}

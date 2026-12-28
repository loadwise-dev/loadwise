package system

import (
	"os"
	"testing"
)

func TestTheNullDeviceIsNoTerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if IsTerminal(null) || TerminalColumns(null) != 0 {
		t.Fatalf("%s counts as a terminal", os.DevNull)
	}
}

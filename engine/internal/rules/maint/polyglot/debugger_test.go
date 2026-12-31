package polyglot

import (
	"strings"
	"testing"
)

func TestDebuggerBehindASwitch(t *testing.T) {
	for code, want := range map[string]bool{
		"if rows:\n    if interactive:\n \tbreakpoint()":                                                   true,
		"if rows:\n \tif interactive:\n            pass\n        breakpoint()":                             false,
		"def load(interactive=False):\n    if interactive:\n        import pdb\n\n        pdb.set_trace()": true,
		"if self.debug_mode:\n    for row in rows:\n        breakpoint()":                                  true,
		"if self.debug_mode: breakpoint()":                                                                 true,
		"if rows: breakpoint()":                                                                            false,
		"if breakpoint(): return":                                                                          false,
		"if rows:\n    breakpoint()":                                                                       false,
		"if interactive:\n    pass\nbreakpoint()":                                                          false,
		"if not_interactive:\n    breakpoint()":                                                            false,
	} {
		lines := strings.Split(code, "\n")
		if got := isDebuggerSwitchedOn(lines, len(lines)-1); got != want {
			t.Errorf("%q: switched on = %v", code, got)
		}
	}
}

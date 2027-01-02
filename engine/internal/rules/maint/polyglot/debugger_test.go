package polyglot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDebuggerParameterScope(t *testing.T) {
	const file = "service.py"
	const source = "def simulate(breakpoint):\n    def nested():\n        breakpoint()\ndef serve():\n    breakpoint()\n"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, file), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := &match{RuleID: "python-debugger-parameter-breakpoint"}
	scope.Range.ByteOffset.Start = strings.Index(source, "def nested")
	scope.Range.ByteOffset.End = strings.Index(source, "def serve")
	call := func(offset int) *match {
		parsed := &match{RuleID: "python-debugger-call", Text: "breakpoint()"}
		parsed.Range.Start = &position{Line: strings.Count(source[:offset], "\n")}
		parsed.Range.ByteOffset.Start = offset
		parsed.Range.ByteOffset.End = offset + len(parsed.Text)
		compactDebuggerMatch(parsed)
		return parsed
	}
	scanned := &scan{request: Request{Root: root}}
	scanned.addPythonDebuggerFindings(file, []*match{
		call(strings.Index(source, "breakpoint()")), call(strings.LastIndex(source, "breakpoint()")), scope,
	})
	if len(scanned.findings) != 1 || scanned.findings[0].Line != 5 {
		t.Fatalf("expected only the sibling call, got %+v", scanned.findings)
	}
}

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

package edit

// The cases of the former TypeScript apply-fix tests that apply_test.go does not cover.

import (
	"slices"
	"testing"
)

func TestImportAdditionsToAStaleLine(t *testing.T) {
	read := func(names string) string { return "import { " + names + " } from 'pkg';" }
	added := func(before, name string) Change { return change(1, read(before), read(before+", "+name)) }

	var captured []Change
	changes := []Change{added("read", "write"), added("read", "close"), added("read", "write")}
	current, expected := read("read, flush"), read("read, flush, write, close")
	_, err := ApplyChanges("// header\r\n"+current, changes,
		Options{Capture: func(applied Change) { captured = append(captured, applied) }})
	if err != nil || !slices.Equal(captured, []Change{change(2, current, expected)}) {
		t.Errorf("one edit for the shared line: %+v %v", captured, err)
	}
	if _, err := ApplyChanges(current, changes, Options{ExactLocation: true}); err == nil ||
		err.Error() != "the code at line 1 changed since the scan" {
		t.Errorf("exact location: %v", err)
	}

	aliased := read("read as load, flush")
	text, err := ApplyChanges(aliased, []Change{added("read as load", "write as save"), added("read as load", "close")}, Options{})
	if err != nil || text != read("read as load, flush, write as save, close") {
		t.Errorf("existing aliases: %q %v", text, err)
	}
	_, err = ApplyChanges(aliased, []Change{added("read as load", "write as save"), added("read as load", "save")}, Options{})
	if err == nil || err.Error() != overlappingChanges {
		t.Errorf("two bindings of one local name: %v", err)
	}

	empty := change(1, "import {} from 'pkg';", read("name"))
	if text, err := ApplyChanges(read("other"), []Change{empty}, Options{}); err != nil || text != read("other, name") {
		t.Errorf("an addition from an empty import: %q %v", text, err)
	}
}

func TestMixedLineEndsSurviveAReplacedLine(t *testing.T) {
	before := "function f() {\n  const a = 1;\r\n\n  return a;\n}\n"
	text, err := ApplyChanges(before, []Change{change(4, "  return a;", "  return a + 1;")}, Options{})
	if expected := "function f() {\n  const a = 1;\r\n\n  return a + 1;\n}\n"; err != nil || text != expected {
		t.Errorf("%q %v", text, err)
	}
}

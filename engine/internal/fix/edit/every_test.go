package edit

import "testing"

func neverWritten(int) (string, bool) { return "", false }

func TestApplyEvery(t *testing.T) {
	const guard, guarded = "if (a) {\n  b();\n}", "if (!a) return;\nb();"
	for name, sample := range map[string]struct {
		text     string
		changes  []Change
		expected string
		refusal  string
	}{
		"keeps CRLF":              {text: "one();\r\ntwo();\r\n", changes: []Change{change(2, "two();", "await two();")}, expected: "one();\r\nawait two();\r\n"},
		"keeps LF":                {text: "one();\ntwo();\n", changes: []Change{change(2, "two();", "await two();")}, expected: "one();\nawait two();\n"},
		"mixed ends, an LF line":  {text: "one();\ntwo();\r\nthree();\n", changes: []Change{change(1, "one();", "first();")}, expected: "first();\ntwo();\r\nthree();\n"},
		"mixed ends, a CRLF line": {text: "one();\r\ntwo();\r\nthree();\nfour();\r\n", changes: []Change{change(2, "two();", "second();")}, expected: "one();\r\nsecond();\r\nthree();\nfour();\r\n"},
		"an added line ends as the one before it": {text: "one();\ntwo();\r\nthree();\n", changes: []Change{change(2, "two();", "two();\ninserted();")}, expected: "one();\ntwo();\r\ninserted();\r\nthree();\n"},
		"overlapping changes":                     {text: "one();\ntwo();\nthree();", changes: []Change{change(1, "one();\ntwo();", "both();"), change(2, "two();", "await two();")}, refusal: overlappingChanges},
		"an unterminated last line":               {text: "one();\ntwo();", changes: []Change{change(2, "two();", "await two();")}, expected: "one();\nawait two();"},
		"lines after the last line":               {text: "one();\ntwo();\n", changes: []Change{change(2, "two();", "two();\nthree();")}, expected: "one();\ntwo();\nthree();\n"},
		"one change is there already": {
			text: "async function ids() {}\nasync function idsMany() {}\nfor (const x of xs) await ids(x);",
			changes: []Change{change(1, "async function ids() {}", "async function ids() {}\nasync function idsMany() {}"),
				change(3, "for (const x of xs) await ids(x);", "await idsMany(xs);")},
			refusal: PartiallyApplied},
		"several lines for several":  {text: "function f(a) {\r\n" + "if (a) {\r\n  b();\r\n}\r\n}", changes: []Change{change(2, guard, guarded)}, expected: "function f(a) {\r\nif (!a) return;\r\nb();\r\n}"},
		"follows a line added above": {text: "x\nfunction f(a) {\nif (a) {\n  b();\n}\n}", changes: []Change{change(2, guard, guarded)}, expected: "x\nfunction f(a) {\nif (!a) return;\nb();\n}"},
		"code edited since the scan": {text: "function f(a) {\nif (a) {\n  c();\n}\n}", changes: []Change{change(2, guard, guarded)}, refusal: "the code at line 2 changed since the scan"},
		"an insertion is made once":  {text: "zero\none\ntwo", changes: []Change{change(1, "one", "zero\none")}, refusal: AlreadyApplied},
	} {
		t.Run(name, func(t *testing.T) {
			text, err := ApplyEvery(sample.text, sample.changes, nil, neverWritten)
			refusal := ""
			if err != nil {
				refusal = err.Error()
			}
			if text != sample.expected || refusal != sample.refusal {
				t.Errorf("%q, refusal %q", text, refusal)
			}
		})
	}
}

func TestApplyEveryRefusesPartlySharedFixInEitherOrder(t *testing.T) {
	shared := change(1, "one();", "begin();")
	pending := change(3, "three();", "end();")
	for _, changes := range [][]Change{{shared, pending}, {pending, shared}} {
		text, err := ApplyEvery("begin();\ntwo();\nthree();\n", changes, nil, func(index int) (string, bool) {
			return shared.After, changes[index].Line == shared.Line
		})
		if text != "" || err == nil || err.Error() != PartiallyApplied {
			t.Errorf("changes %v produced %q, %v", changes, text, err)
		}
	}
}

// Two findings can share a rewrite whose result does not show where it was made.
func TestApplyEveryKnowsWhatTheRunWrote(t *testing.T) {
	removal := change(1, "one();", "")
	for _, written := range []bool{true, false} {
		_, err := ApplyEvery("two();\n", []Change{removal}, nil, func(int) (string, bool) { return "", written })
		if err == nil || (err.Error() == AlreadyApplied) != written {
			t.Errorf("written %v: %v", written, err)
		}
	}
}

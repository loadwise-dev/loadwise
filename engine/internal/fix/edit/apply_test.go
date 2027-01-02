package edit

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func change(line int, before, after string) Change {
	return Change{File: "source.ts", Line: line, Before: before, After: after}
}

func TestApplyChanges(t *testing.T) {
	const query, queryFixed = "  const found = await repo.findOne(where);", "  const found = await repo.exists(where);"
	const eq = "import { eq, sql } from 'drizzle-orm';"
	read := func(names string) string { return "import { read" + names + " } from 'pkg';" }
	for name, sample := range map[string]struct {
		text     string
		changes  []Change
		expected string
		refusal  string
	}{
		"keeps CRLF":                       {text: "a\r\n" + query + "\r\n}\r\n", changes: []Change{change(2, query, queryFixed)}, expected: "a\r\n" + queryFixed + "\r\n}\r\n"},
		"follows lines added above":        {text: "// added\n// added\na\n" + query, changes: []Change{change(2, query, queryFixed)}, expected: "// added\n// added\na\n" + queryFixed},
		"refuses edited code":              {text: "a\nother", changes: []Change{change(2, query, queryFixed)}, refusal: "the code at line 2 changed since the scan"},
		"refuses two places":               {text: "read();\n// changed\nread();", changes: []Change{change(2, "read();", "await read();")}, refusal: "the code at line 2 changed since the scan"},
		"applies beside the same rewrite":  {text: "await read();\nread();", changes: []Change{change(2, "read();", "await read();")}, expected: "await read();\nawait read();"},
		"does not insert twice":            {text: "@Index()\n@Entity()\nclass A {}", changes: []Change{change(1, "@Entity()", "@Index()\n@Entity()")}, refusal: AlreadyApplied},
		"skips a shared change":            {text: "ids\nidsMany\nloop", changes: []Change{change(1, "ids", "ids\nidsMany"), change(3, "loop", "batch")}, expected: "ids\nidsMany\nbatch"},
		"refuses overlaps":                 {text: "one\ntwo\nthree", changes: []Change{change(1, "one\ntwo", "both"), change(2, "two", "2")}, refusal: overlappingChanges},
		"keeps an unterminated end":        {text: "one\r\ntwo", changes: []Change{change(2, "two", "2")}, expected: "one\r\n2"},
		"separates an appended line":       {text: "// header", changes: []Change{change(1, "// header", "// header\nrun();")}, expected: "// header\nrun();"},
		"retained line becomes last":       {text: "a\nkeep\nb", changes: []Change{change(1, "a\nkeep\nb", "c\nkeep")}, expected: "c\nkeep"},
		"mixed ends around an insertion":   {text: "a\nb\r\nc\n", changes: []Change{change(1, "a\nb\nc", "a\nx\nb\nc")}, expected: "a\nx\nb\r\nc\n"},
		"insertion takes the end above":    {text: "a\r\nb\nc\n", changes: []Change{change(1, "a\nb\nc", "a\nb\nx\nc")}, expected: "a\r\nb\nx\nc\n"},
		"edits a CRLF line of an LF file":  {text: "a\nb\r\nc\n", changes: []Change{change(2, "b", "B")}, expected: "a\nB\r\nc\n"},
		"import names compose":             {text: "import { eq, sql, ne } from 'drizzle-orm';", changes: []Change{change(1, eq, "import { eq, sql, or, ne } from 'drizzle-orm';")}, expected: "import { eq, sql, ne, or } from 'drizzle-orm';"},
		"import names already there":       {text: "import { eq, sql, or, ne } from 'drizzle-orm';", changes: []Change{change(1, eq, "import { eq, sql, ne } from 'drizzle-orm';")}, refusal: AlreadyApplied},
		"stale import refuses a removal":   {text: read(", write, flush"), changes: []Change{change(1, read(", write"), read(""))}, refusal: "the code at line 1 changed since the scan"},
		"merge at reported import":         {text: "/*\n" + read(", save") + "\n*/\n" + read(", flush"), changes: []Change{change(4, read(""), read(", write"))}, expected: "/*\n" + read(", save") + "\n*/\n" + read(", flush, write")},
		"ambiguous shifted imports":        {text: "/*\n" + read(", save") + "\n*/\n" + read(", flush"), changes: []Change{change(3, read(""), read(", write"))}, refusal: "the code at line 3 changed since the scan"},
		"distant shifted import":           {text: strings.Repeat("\n", maxLineDrift+1) + read(", flush"), changes: []Change{change(1, read(""), read(", write"))}, refusal: "the code at line 1 changed since the scan"},
		"stale import refuses a swap":      {text: read(", write, flush"), changes: []Change{change(1, read(", write"), read(", save, close"))}, refusal: "the code at line 1 changed since the scan"},
		"stale additions combine":          {text: "// x\r\n" + read(", flush"), changes: []Change{change(1, read(""), read(", write")), change(1, read(""), read(", close")), change(1, read(""), read(", write"))}, expected: "// x\r\n" + read(", flush, write, close")},
		"stale additions of one name":      {text: read(", flush"), changes: []Change{change(1, read(""), read(", write")), change(1, read(""), read(", save as write"))}, refusal: overlappingChanges},
		"alias conflict":                   {text: read(" as load, flush"), changes: []Change{change(1, read(" as load"), read(" as load, write as load"))}, refusal: "the code at line 1 changed since the scan"},
		"empty import gets no comma":       {text: "import {   } from 'pkg';", changes: []Change{change(1, "import {} from 'pkg';", "import { name } from 'pkg';")}, expected: "import { name } from 'pkg';"},
		"another module is not a target":   {text: "import { eq } from 'other';", changes: []Change{change(1, "import { eq } from 'drizzle-orm';", "import { eq, ne } from 'drizzle-orm';")}, refusal: "the code at line 1 changed since the scan"},
		"an import without the names":      {text: "import { sql } from 'drizzle-orm';", changes: []Change{change(1, "import { eq } from 'drizzle-orm';", "import { eq, ne } from 'drizzle-orm';")}, refusal: "the code at line 1 changed since the scan"},
		"a line outside the file is stale": {text: "a", changes: []Change{change(0, "b", "c"), change(900, "b", "c")}, refusal: "the code at line 0 changed since the scan"},
	} {
		t.Run(name, func(t *testing.T) {
			text, err := ApplyChanges(sample.text, sample.changes, Options{})
			var refused *Refused
			switch {
			case sample.refusal != "":
				if !errors.As(err, &refused) || refused.Reason != sample.refusal {
					t.Errorf("%q, %v; expected the refusal %q", text, err, sample.refusal)
				}
			case err != nil || text != sample.expected:
				t.Errorf("%q, %v; expected %q", text, err, sample.expected)
			}
		})
	}
}

func TestExactLocationRefusesAShiftedChange(t *testing.T) {
	for text, expected := range map[string]string{
		"x\nread();":       "the code at line 1 changed since the scan",
		"read();\nmore();": "the change at line 1 is already in the file",
	} {
		_, err := ApplyChanges(text, []Change{change(1, "read();", "read();\nmore();")}, Options{ExactLocation: true})
		if err == nil || err.Error() != expected {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestCaptureHoldsTheLinesReallyReplaced(t *testing.T) {
	var captured []Change
	current, merged := "import { read, flush } from 'pkg';", "import { read, flush, write } from 'pkg';"
	_, err := ApplyChanges("// header\r\n"+current, []Change{change(1, "import { read } from 'pkg';", "import { read, write } from 'pkg';")},
		Options{Capture: func(applied Change) { captured = append(captured, applied) }})
	if err != nil || !slices.Equal(captured, []Change{change(2, current, merged)}) {
		t.Errorf("%+v %v", captured, err)
	}
}

func TestApplyFixChecksEveryFileFirst(t *testing.T) {
	texts := map[string]string{"a.ts": "one", "b.ts": "two", "done.ts": "x\ny"}
	var written []string
	files := Files{
		Read: func(file string) (*string, error) {
			if text, found := texts[file]; found {
				return &text, nil
			}
			return nil, os.ErrNotExist
		},
		Write: func(file, _ string) error { written = append(written, file); return nil },
	}
	edit := func(file, before, after string) Change {
		return Change{File: file, Line: 1, Before: before, After: after}
	}
	create := func(file, after string) Change { return Change{File: file, Line: 1, After: after, Create: true} }
	for _, sample := range []struct {
		changes  []Change
		expected string
		overlap  string
		written  []string
	}{
		{changes: []Change{edit("a.ts", "one", "1"), edit("b.ts", "three", "3")}, expected: "b.ts: the code at line 1 changed since the scan"},
		{changes: []Change{edit("a.ts", "one", "1"), edit("gone.ts", "x", "y")}, expected: "gone.ts: the file no longer exists"},
		{changes: []Change{edit("a.ts", "one", "1"), edit("a.ts", "one", "2")}, expected: "a.ts: overlapping changes", overlap: "a.ts"},
		{changes: []Change{create("new.ts", "x"), create("new.ts", "y")}, expected: "new.ts: a new file cannot take other changes"},
		{changes: []Change{create("b.ts", "x")}, expected: "b.ts: the file already exists with different content"},
		{changes: []Change{create("done.ts", "x\r\ny")}, expected: AlreadyApplied},
		{changes: []Change{edit("done.ts", "x", "x\ny"), edit("a.ts", "one", "1"), create("new.ts", "x")}, written: []string{"a.ts", "new.ts"}},
	} {
		written = nil
		result, err := ApplyFix(sample.changes, files, Options{})
		if sample.expected == "" {
			if err != nil || !slices.Equal(result, sample.written) || !slices.Equal(written, sample.written) {
				t.Errorf("%+v: %v %v", sample, written, err)
			}
			continue
		}
		var refused *Refused
		if !errors.As(err, &refused) || refused.Reason != sample.expected || refused.OverlapFile != sample.overlap || written != nil {
			t.Errorf("%+v: %v, written %v", sample, err, written)
		}
	}
}

// TestReferenceCases compares with answers recorded from the TypeScript applier; the variable names their file.
func TestReferenceCases(t *testing.T) {
	file := os.Getenv("LOADWISE_EDIT_CASES")
	if file == "" {
		t.Skip("LOADWISE_EDIT_CASES is not set")
	}
	contents, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text    string
		Exact   bool
		Changes []Change
		Result  struct{ Text, Error string }
	}
	if err := json.Unmarshal(contents, &cases); err != nil {
		t.Fatal(err)
	}
	applied, different := 0, 0
	for index, sample := range cases {
		// Lines start at 1. TypeScript takes "not found" for the exact place of line 0, which this port refuses.
		if slices.ContainsFunc(sample.Changes, func(change Change) bool { return change.Line < 1 }) {
			continue
		}
		text, err := ApplyChanges(sample.Text, sample.Changes, Options{ExactLocation: sample.Exact})
		reason := ""
		if err != nil {
			reason = err.Error()
		} else {
			applied++
		}
		if (text != sample.Result.Text || reason != sample.Result.Error) && different < 5 {
			different++
			t.Errorf("case %d: %q %q\n%+v", index, text, reason, sample)
		}
	}
	t.Logf("%d cases, %d of them applied", len(cases), applied)
	if applied == 0 || !strings.Contains(string(contents), "import") {
		t.Error("the cases prove nothing")
	}
}

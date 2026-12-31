package fix

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
)

const tabsWithoutSemicolons = `import { load } from "./load"
const first = load("a")
const second = load("b")
function run(items) {
	const count = items.length
	if (count) {
		first.add(count)
	}
	const result = []
	for (const item of items) {
		result.push(item)
	}
	return result
}
`

func TestFileStyleOfWholeStatements(t *testing.T) {
	const spaces = "const first = load('a');\nfunction run(items) {\n    const result = [];\n    if (items) {\n        result.push(items);\n    }\n    return result;\n}\n"
	const doubleQuotes = "const first = \"a\"\nconst second = \"b\"\nconst other = \"e\"\nconst third = \"c\"\n"
	for name, sample := range map[string]struct {
		before            string
		row, removed      int
		written, expected string
	}{
		"nested rows, tabs, semicolons and quotes": {tabsWithoutSemicolons, 9, 3,
			"\tconst seen = new Set();\n\tfor (const item of items) {\n\t  if (seen.has(item)) continue;\n\t  seen.add(item);\n\t  result.push(item + 'x');\n\t}",
			"\tconst seen = new Set()\n\tfor (const item of items) {\n\t\tif (seen.has(item)) continue\n\t\tseen.add(item)\n\t\tresult.push(item + \"x\")\n\t}"},
		"a semicolon stays where the next row could continue the statement": {tabsWithoutSemicolons, 12, 1,
			"\tconst copy = result;\n\tcopy.push(1);\n\t[copy].pop()\n\treturn copy",
			"\tconst copy = result\n\tcopy.push(1);\n\t[copy].pop()\n\treturn copy"},
		"four spaces and the semicolons left out": {spaces, 6, 1,
			"    if (!result.length) {\n      return []\n    }\n    return result;",
			"    if (!result.length) {\n        return [];\n    }\n    return result;"},
		"quotes in strings, template text and comments": {doubleQuotes, 3, 1,
			"const third = 'it\"s' + `a 'x' ${'b'}` // 'c';\nconst fourth = 'd'",
			"const third = 'it\"s' + `a 'x' ${\"b\"}` // 'c';\nconst fourth = \"d\""},
		"no clear style": {"const first = \"a\";\nconst second = 'b'\n", 1, 1, "const second = 'b';", "const second = 'b';"},
	} {
		t.Run(name, func(t *testing.T) {
			rows := edit.SplitRows(sample.before)
			head, tail := strings.Join(rows[:sample.row], "\n")+"\n", "\n"+strings.Join(rows[sample.row+sample.removed:], "\n")
			region := edit.StyleRegion{Start: sample.row, End: sample.row + strings.Count(sample.written, "\n") + 1, BeforeRows: rows[sample.row : sample.row+sample.removed]}
			styled, err := inFileStyle(styledFile{"run.ts", head + sample.written + tail, []edit.StyleRegion{region}})
			if err != nil || styled != head+sample.expected+tail {
				t.Errorf("%q (%v)", styled, err)
			}
		})
	}
}

func TestTrackedChangeOverSeveralRowsTakesTheFileStyle(t *testing.T) {
	rows := edit.SplitRows(tabsWithoutSemicolons)
	loop := strings.Join(rows[9:12], "\n")
	head, tail := strings.Join(rows[:9], "\n")+"\n", "\n"+strings.Join(rows[12:], "\n")
	root := realFolder(t)
	put(t, head+"\tconst seen = new Set();\n"+loop+tail, root, "run.js")
	change := replace("run.js", 10, loop, "\tconst seen = new Set();\n"+loop)
	recorded, tracker := change.Object(), newWriteTracker(root)
	tracker.record([]writtenChange{{change, recorded}})
	tracker.format(root, "", func(note string) { t.Log(note) })
	expected := "\tconst seen = new Set()\n" + loop
	if after := recorded.Str("after"); after != expected {
		t.Errorf("recorded %q", after)
	}
	if text := textOf(t, root, "run.js"); text != head+expected+tail {
		t.Errorf("run.js %q", text)
	}
}

package finish

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestReviewDirectives(t *testing.T) {
	text := "// loadwise-reviewed stray-console -- whole file\n" +
		"// loadwise-reviewed stray-console -- kept for the CLI  \n" +
		"console.log(1);\n" +
		"const s = `\n// loadwise-reviewed stray-console -- in a template\n`; console.log(s);\n" +
		"/*\n// loadwise-reviewed stray-console -- in a block comment\n*/ console.log(2);\n" +
		"// loadwise-reviewed other-rule -- another rule\nconsole.log(3);\n"
	env := &Env{Cwd: `C:\repo`, Path: testEnv("").Path, Sources: memorySources{`C:\repo\a.ts`: "\uFEFF" + text}}
	cases := []struct {
		ruleID string
		line   float64
		want   string
	}{
		{"stray-console", 1, "Reviewed in source: whole file"},
		{"stray-console", 3, "Reviewed in source: kept for the CLI"},
		{"stray-console", 6, ""},
		{"stray-console", 9, ""},
		{"stray-console", 11, ""},
		{"folder-boundary", 1, ""},
	}
	var findings []*jsv.Object
	for _, item := range cases {
		finding := jsv.NewObject()
		finding.Set("file", "a.ts")
		finding.Set("line", item.line)
		finding.Set("ruleId", item.ruleID)
		findings = append(findings, finding)
	}
	lines := env.ApplyReviewDirectives(findings, `C:\repo`)
	for index, item := range cases {
		got, _ := findings[index].Get("contextualReason").(string)
		if got != item.want {
			t.Errorf("%s line %v: %q, want %q", item.ruleID, item.line, got, item.want)
		}
	}
	if got := len(lines[`C:\repo\a.ts`]); got != strings.Count(text, "\n")+1 {
		t.Errorf("source lines: %d", got)
	}
}

func TestReviewDirectivesInJSX(t *testing.T) {
	const text = "const card = (\n" +
		"  <div>\n" +
		"    {/* loadwise-reviewed stray-console -- kept in the demo */}\n" +
		"    <Demo run={() => console.log(1)} />\n" +
		"    // loadwise-reviewed stray-console -- only text\n" +
		"    <Demo run={() => console.log(2)} />\n" +
		"    <Demo\n" +
		"      // loadwise-reviewed stray-console -- on the tag\n" +
		"      run={() => console.log(3)}\n" +
		"    />\n" +
		"  </div>\n" +
		");\n"
	env := &Env{Cwd: `C:\repo`, Path: testEnv("").Path, Sources: memorySources{`C:\repo\a.tsx`: text}}
	for line, want := range map[float64]string{
		4: "Reviewed in source: kept in the demo", 6: "", 7: "Reviewed in source: on the tag", 9: "Reviewed in source: on the tag",
	} {
		finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: "stray-console"}, jsv.Member{Key: "file", Value: "a.tsx"}, jsv.Member{Key: "line", Value: line})
		env.ApplyReviewDirectives([]*jsv.Object{finding}, env.Cwd)
		if got := finding.Str("contextualReason"); got != want {
			t.Errorf("line %v: %q, want %q", line, got, want)
		}
	}
	if got := env.ListReviewDirectives("a.tsx", text); len(got) != 2 || got[0].Line != 3 || got[1].Line != 8 {
		t.Errorf("directives %+v", got)
	}
}

// The recorded maintainability ids run on findings that were already sorted and reviewed: sorting again keeps them,
// and reviewing them again restores every review reason.
func TestReviewDirectivesMatchRecordings(t *testing.T) {
	eachRecordedCall(t, "maintainability/cli/finding-ids.js#assignFindingIds", func(t *testing.T, call recorded) {
		findings := objects(cloned(call.Args[0]))
		root, _ := call.Args[1].(string)
		sorted := append([]*jsv.Object(nil), findings...)
		SortMaintFindings(sorted)
		sameJSON(t, "sorted findings", sorted, findings)
		for _, finding := range findings {
			if reason, _ := finding.Get("contextualReason").(string); strings.HasPrefix(reason, "Reviewed in source: ") {
				finding.Set("contextualReason", "stripped")
			}
		}
		lines := testEnv(call.Cwd).ApplyReviewDirectives(findings, root)
		sameJSON(t, "findings", findings, call.Args[0])
		if recordedLines, ok := call.Args[2].(*golden.Map); ok && recordedLines.Elided == 0 {
			for _, entry := range recordedLines.Entries {
				file, _ := entry[0].(string)
				got := make([]any, len(lines[file]))
				for index, line := range lines[file] {
					got[index] = line
				}
				sameJSON(t, "lines of "+file, got, entry[1])
			}
			if len(lines) != len(recordedLines.Entries) {
				t.Errorf("%d files of source lines, want %d", len(lines), len(recordedLines.Entries))
			}
		}
	})
}

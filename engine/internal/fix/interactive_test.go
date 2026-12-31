package fix

import (
	"bytes"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestInteractive(t *testing.T) {
	const source = "export const a = 1;\nexport const b = 1;\nexport const c = 1;\n"
	for name, sample := range map[string]struct{ answers, applied, pending string }{
		"yes and no":                {"y\nn\ny\n", "a,c", ""},
		"all does not cover review": {"a\nn\n", "a,b", "c"},
		"an empty answer is no":     {"\n\n\n", "", "c"},
		"quit keeps the approved":   {"y\nq\n", "a", "c"},
		"the end of the input":      {"y\n", "a", "c"},
		"a wrong answer asks again": {"x\ny\nn\na\ny\n", "a,c", ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"a.ts": source})
			fixes := map[string]*jsv.Object{}
			for line, id := range []string{"a", "b", "c"} {
				before := "export const " + id + " = 1;"
				fixes[id] = fixOf(id, replace("a.ts", line+1, before, strings.Replace(before, "1", "2", 1)))
			}
			var stdout bytes.Buffer
			session := &Session{Cwd: root, Stdout: &stdout, Stdin: strings.NewReader(sample.answers)}
			approved, pending, err := session.approveInteractively(&Classified{
				Automatic: []*jsv.Object{fixes["a"], fixes["b"]}, Review: []*jsv.Object{marked(fixes["c"], reviewMark)}}, false)
			if err != nil || ids(approved) != sample.applied || ids(pending) != sample.pending {
				t.Errorf("approved %q, pending %q, %v", ids(approved), ids(pending), err)
			}
			if !strings.Contains(stdout.String(), "    - export const a = 1;\n    + export const a = 2;\nApply this fix? [y/N/a/q] ") {
				t.Errorf("stdout %q", stdout.String())
			}
			if textOf(t, root, "a.ts") != source {
				t.Error("asking changed the file")
			}
		})
	}
}

func TestApprovedImportRemovalsAreCombined(t *testing.T) {
	const before = "import { one, two, used } from './m';"
	removals := []*jsv.Object{
		fixOf("1", replace("a.ts", 1, before, "import { two, used } from './m';")),
		fixOf("2", replace("a.ts", 1, before, "import { one, used } from './m';")),
	}
	for _, finding := range removals {
		finding.Set("ruleId", "unused-import")
	}
	if err := combineApproved(removals); err != nil {
		t.Fatal(err)
	}
	for _, finding := range removals {
		if after := CandidateOf(finding).Changes[0].After; after != "import { used } from './m';" {
			t.Errorf("after %q", after)
		}
	}
}

// editingAnswer answers a question after changing a file, as an editor can while the question waits.
type editingAnswer struct {
	edit   func()
	answer *strings.Reader
}

func (input *editingAnswer) Read(buffer []byte) (int, error) {
	if input.edit != nil {
		input.edit()
		input.edit = nil
	}
	return input.answer.Read(buffer)
}

func TestInteractiveRefusesAFileEditedDuringTheQuestion(t *testing.T) {
	historyHome(t)
	const edited = "export const mine = 1;\n"
	root := project(t, map[string]string{"a.ts": "export const a = 1;\n"})
	session := &Session{Cwd: root, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, StdinTTY: true,
		Stdin: &editingAnswer{func() { put(t, edited, root, "a.ts") }, strings.NewReader("y\nq\n")}}
	_, err := session.fix(&command{scope: Scope{Directory: root}, interactive: true}, Selection{Findings: []*jsv.Object{
		fixOf("a", replace("a.ts", 1, "export const a = 1;", "export const a = 2;"))}}, false)
	if err == nil || !strings.Contains(err.Error(), "changed since the scan. No fixes applied.") || textOf(t, root, "a.ts") != edited {
		t.Errorf("%v, a.ts %q", err, textOf(t, root, "a.ts"))
	}
}

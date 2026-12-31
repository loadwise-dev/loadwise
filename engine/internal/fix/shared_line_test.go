package fix

import (
	"bytes"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// Two removals from one import or export list are asked about one by one and written as one edit of that line.
func TestAnswersDecideWhichNamesLeaveASharedLine(t *testing.T) {
	for rule, line := range map[string]struct{ list, end string }{
		"unused-import": {"import { first, second, used }", " from './m';"},
		"unused-export": {"export { first, second, used }", ";"},
	} {
		without := func(name string) string { return strings.Replace(line.list, name+", ", "", 1) + line.end }
		for answers, expected := range map[string]string{
			"y\nn\n": without("first"),
			"n\ny\n": without("second"),
			"y\ny\n": strings.Replace(line.list, "first, second, ", "", 1) + line.end,
		} {
			findings := func() []*jsv.Object {
				removals := []*jsv.Object{}
				for _, name := range []string{"first", "second"} {
					finding := fixOf(name, replace("a.mjs", 1, line.list+line.end, without(name)))
					finding.Set("ruleId", rule)
					removals = append(removals, marked(finding, selectionMark))
				}
				return removals
			}
			t.Run(rule+" "+strings.ReplaceAll(answers, "\n", ""), func(t *testing.T) {
				root := project(t, map[string]string{"a.mjs": line.list + line.end + "\n"})
				if _, stdout, err := (checkerCase{checker: "maint", options: unformatted, answers: answers, terminal: true}).run(t, root,
					inFiles("a.mjs", findings()...)...); err != nil {
					t.Fatal(err, stdout)
				}
				if text := textOf(t, root, "a.mjs"); text != expected+"\n" {
					t.Errorf("maint --fix wrote %q", text)
				}

				root = project(t, map[string]string{"a.mjs": line.list + line.end + "\n"})
				session := &Session{Cwd: root, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, StdinTTY: true, Stdin: strings.NewReader(answers)}
				if _, err := session.fix(&command{scope: Scope{Directory: root}, interactive: true}, Selection{Findings: findings()}, false); err != nil {
					t.Fatal(err)
				}
				if text := textOf(t, root, "a.mjs"); text != expected+"\n" {
					t.Errorf("fix --interactive wrote %q", text)
				}
			})
		}
	}
}

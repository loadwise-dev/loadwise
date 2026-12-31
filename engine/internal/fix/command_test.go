package fix

import (
	"bytes"
	"errors"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestConfirmIsAskedBeforeAnyWrite(t *testing.T) {
	const before, after = "export const a = 1;\nexport const b = 1;\n", "export const a = 2;\nexport const b = 1;\n"
	refusal := errors.New("The selected safe fixes changed.")
	for name, sample := range map[string]struct {
		dryRun   bool
		answer   error
		asked    string
		expected string
	}{
		"confirmed": {asked: "safe", expected: after},
		"refused":   {answer: refusal, asked: "safe", expected: before},
		"a preview": {dryRun: true, answer: refusal, expected: before},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			for _, variable := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_STATE_HOME"} {
				t.Setenv(variable, home)
			}
			root := project(t, map[string]string{"a.ts": before})
			asked := ""
			var stdout, stderr bytes.Buffer
			session := &Session{Cwd: root, Stdout: &stdout, Stderr: &stderr, Confirm: func(findings []*jsv.Object) error {
				asked = ids(findings)
				if text := textOf(t, root, "a.ts"); text != before {
					t.Errorf("already written: %q", text)
				}
				return sample.answer
			}}
			_, err := session.fix(&command{scope: Scope{Directory: root}, dryRun: sample.dryRun}, Selection{Findings: []*jsv.Object{
				fixOf("safe", replace("a.ts", 1, "export const a = 1;", "export const a = 2;")),
				marked(fixOf("review", replace("a.ts", 2, "export const b = 1;", "export const b = 2;")), reviewMark),
			}}, false)
			if refused := sample.answer != nil && !sample.dryRun; refused != errors.Is(err, refusal) || !refused && err != nil {
				t.Errorf("error %v", err)
			}
			if text := textOf(t, root, "a.ts"); asked != sample.asked || text != sample.expected {
				t.Errorf("asked about %q, a.ts %q", asked, text)
			}
		})
	}
}

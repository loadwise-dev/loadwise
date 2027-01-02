package fix

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

func TestNamedRefusalReportsEveryBlockedFix(t *testing.T) {
	const source = "export const a = 1;\nexport const b = 1;\n"
	first := fixOf("first", replace("a.ts", 1, "export const a = 1;", "export const a = 2;"))
	other := fixOf("other", replace("a.ts", 1, "export const a = 1;", "export const a = 3;"))
	valid := fixOf("valid", replace("a.ts", 2, "export const b = 1;", "export const b = 2;"))
	const conflict = "#first changes a.ts:1 in this run; run the fix again after it"
	const blocked = "Another selected fix was refused. No files changed."
	for name, sample := range map[string]struct {
		selected, reserved []*jsv.Object
		expectedError      string
		reasons            map[string]string
	}{
		"conflicting selected IDs": {
			selected:      []*jsv.Object{first, other, valid},
			expectedError: "Selected fixes could not all be applied. No files changed. #other: " + conflict,
			reasons:       map[string]string{"first": blocked, "other": conflict, "valid": blocked},
		},
		"unselected review edit": {
			selected:      []*jsv.Object{first, valid},
			reserved:      []*jsv.Object{marked(fixOf("review", replace("a.ts", 1, "export const a = 1;", "export const a = 4;")), reviewMark)},
			expectedError: "#first: " + overlapsEdit,
			reasons:       map[string]string{"first": overlapsEdit, "valid": blocked},
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"a.ts": source})
			var stdout, stderr bytes.Buffer
			session := &Session{Cwd: root, Stdout: &stdout, Stderr: &stderr}
			request := &command{scope: Scope{Directory: root}, approval: ApprovedEach, json: true}
			for _, finding := range sample.selected {
				request.ids = append(request.ids, finding.Str("id"))
			}
			_, err := session.fix(request, Selection{Findings: sample.selected, ByID: true, Reservations: sample.reserved}, false)
			if err != fixwrite.UsageError(sample.expectedError) || stderr.Len() != 0 {
				t.Errorf("error %v, stderr %q", err, stderr.String())
			}
			var report struct {
				ChangedFiles int
				Applied      []any
				NotApplied   []struct{ ID, Reason string }
			}
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.ChangedFiles != 0 || len(report.Applied) != 0 || len(report.NotApplied) != len(sample.reasons) {
				t.Fatal(stdout.String())
			}
			for _, refused := range report.NotApplied {
				if expected, ok := sample.reasons[refused.ID]; !ok || expected != refused.Reason {
					t.Errorf("unexpected refusal %+v", refused)
				}
				delete(sample.reasons, refused.ID)
			}
			if text := textOf(t, root, "a.ts"); text != source {
				t.Errorf("changed text: %q", text)
			}
		})
	}
}

func TestStaleNamedSelectionReportsNoWrites(t *testing.T) {
	const source = "export const a = 1;\nexport const b = 1;\n"
	for _, sample := range []struct {
		name string
		ids  []string
		json bool
	}{
		{"named JSON", []string{"valid", "stale"}, true},
		{"named text", []string{"valid", "stale"}, false},
		{"bulk JSON", nil, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			root := project(t, map[string]string{"a.ts": source})
			var stdout, stderr bytes.Buffer
			session := &Session{Cwd: root, Stdout: &stdout, Stderr: &stderr}
			request := &command{scope: Scope{Directory: root}, ids: sample.ids, json: sample.json}
			if sample.ids != nil {
				request.approval = ApprovedEach
			}
			findings := []*jsv.Object{
				fixOf("valid", replace("a.ts", 1, "export const a = 1;", "export const a = 2;")),
				fixOf("stale", replace("a.ts", 2, "export const b = 0;", "export const b = 2;")),
			}
			_, err := session.fix(request, Selection{Findings: findings, ByID: sample.ids != nil}, false)
			reason := filepath.Join(root, "a.ts") + ": the code at line 2 changed since the scan"
			if err == nil || err.Error() != reason+". No fixes applied. Run loadwise check to choose individual fixes." || stderr.Len() != 0 {
				t.Fatalf("error %v, stderr %q", err, stderr.String())
			}
			if text := textOf(t, root, "a.ts"); text != source {
				t.Fatalf("changed text: %q", text)
			}
			if sample.ids == nil || !sample.json {
				if stdout.Len() != 0 {
					t.Errorf("unexpected stdout %q", stdout.String())
				}
				return
			}
			var report struct {
				ChangedFiles int
				Applied      []any
				NotApplied   []struct{ ID, Reason string }
			}
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.ChangedFiles != 0 || len(report.Applied) != 0 || len(report.NotApplied) != len(sample.ids) {
				t.Fatal(stdout.String())
			}
			for index, refusal := range report.NotApplied {
				if refusal.ID != sample.ids[index] || refusal.Reason != "Selected batch blocked by "+reason {
					t.Errorf("unexpected refusal %+v", refusal)
				}
			}
		})
	}
}

func TestMissingNamedIDStillStopsBeforeReporting(t *testing.T) {
	var stdout bytes.Buffer
	session := &Session{Stdout: &stdout}
	request := &command{ids: []string{"missing"}, json: true}
	_, err := session.selection(request, nil)
	if err == nil || err.Error() != "Invalid --id: #missing is absent from the selected scan. Run loadwise check to refresh the IDs." || stdout.Len() != 0 {
		t.Errorf("error %v, stdout %q", err, stdout.String())
	}
}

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

package fix

import (
	"bytes"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
)

func TestSyntaxGateComparesWithTheOriginal(t *testing.T) {
	for name, sample := range map[string]struct {
		file, before, after string
		refused             bool
	}{
		"an error that was there":  {"a.ts", "foo(;", "bar(;", false},
		"a new error":              {"a.ts", "foo();", "foo());", true},
		"markup in a .tsx file":    {"a.tsx", "const a = 1;", "const a = <div />;", false},
		"markup in a .ts file":     {"a.ts", "const a = 1;", "const a = <div />;", true},
		"a Prisma schema":          {"schema.prisma", "model A {}", "not ( valid", false},
		"a query that is not code": {"query.sql", "select 1;", "select ((;", false},
	} {
		reason, err := (diagnoser{}).introducedSyntaxError(sample.file, &sample.before, &sample.after)
		if err != nil || (reason != "") != sample.refused {
			t.Errorf("%s: %q, %v", name, reason, err)
		}
	}
}

func TestImportsOfOneFileMergeUnderEachSpelling(t *testing.T) {
	otherSpelling := "./App.ts"
	if runtime.GOOS == "windows" {
		otherSpelling = "app.ts"
	}
	r := newTestRun(t, realFolder(t))
	merged, err := r.mergedImports([]edit.Change{
		{File: "App.ts", Line: 1, After: "import { first } from 'pkg';"}, {File: otherSpelling, Line: 1, After: "import { second } from 'pkg';"},
	}, func(string, []edit.Change) (string, error) { return "import { existing } from 'pkg';", nil })
	if err != nil || len(merged) != 1 || merged[0].File != "App.ts" || merged[0].After != "import { existing, first, second } from 'pkg';" {
		t.Errorf("%+v, %v", merged, err)
	}
}

// Two findings can propose the same rewrite. The second counts as covered only when the first was really written.
func TestFailedWriteCoversNoOtherFinding(t *testing.T) {
	for _, checker := range []string{"perf", maintCommand} {
		root := project(t, map[string]string{"package.json": "{}", "a.ts": "start();\n"})
		failing := true
		interceptRenames(t, func(to string) error {
			if failing && to == filepath.Join(root, "a.ts") {
				failing = false
				return errors.New("write failure")
			}
			return nil
		})
		same := replace("a.ts", 1, "start();", "end();")
		code, stdout, err := checkerCase{checker: checker, options: named("first,second")}.run(t, root, inFiles("a.ts", fixOf("first", same), fixOf("second", same))...)
		if err != nil || code != 2 || outcomes(t, stdout) != "applied second; alreadyApplied ; failed first" || textOf(t, root, "a.ts") != "end();\n" {
			t.Errorf("%s: exit %d, %v\n%s", checker, code, err, stdout)
		}
	}
}

func TestWithoutCommentsKeepsNamedApprovals(t *testing.T) {
	const source, comment = "header\nbefore\n", "// reason"
	root := project(t, map[string]string{"a.txt": source})
	findings := func() []*jsv.Object {
		commented := func(id, rule string) *jsv.Object {
			finding := fixOf(id, replace("a.txt", 2, "before", comment+"\nafter"))
			finding.Set("ruleId", rule)
			finding.Object("fix").Set("comment", comment)
			return finding
		}
		return []*jsv.Object{commented("auto", "unused-import"), marked(commented("explicit", "unused-export"), selectionMark)}
	}
	for name, sample := range map[string]struct {
		ids, rules []string
		approval   Approval
		applied    int
	}{
		// The lines belong to an edit that was not named, so --all with one rule leaves them alone.
		"one rule": {rules: []string{"unused-import"}, approval: ApprovedReview, applied: 0},
		"both ids": {ids: []string{"auto", "explicit"}, approval: ApprovedEach, applied: 2},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			session := &Session{Cwd: root, Stdout: &stdout, Stderr: &stderr}
			c := &command{scope: Scope{Directory: root}, dryRun: true, json: true, approval: sample.approval, ids: sample.ids, rules: sample.rules}
			selection, err := session.selection(c, findings())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := session.fix(c, selection, false); err != nil {
				t.Fatal(err)
			}
			parsed, err := jsv.Parse(stdout.String())
			if err != nil {
				t.Fatal(err)
			}
			applied, _ := parsed.(*jsv.Object).Array("applied")
			if len(applied) != sample.applied || strings.Contains(stdout.String(), `"after":"`+comment) {
				t.Errorf("%d fixes applied: %s", len(applied), stdout.String())
			}
			if textOf(t, root, "a.txt") != source {
				t.Error("the preview wrote")
			}
		})
	}
}

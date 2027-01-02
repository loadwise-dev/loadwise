package fix

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	throwing      = "export function fail() { throw 'failure'; }\n"
	throwingError = "export function fail() { throw new Error('failure'); }\n"
	quietSetup    = "export const ready = true;\n"
	otherError    = "globalThis.Error = TypeError;\n"
)

// proofOf is the snapshot the scan reports for the named files, with the list of the project's files.
func proofOf(t *testing.T, root string, names ...string) *jsv.Object {
	t.Helper()
	files, texts := make([]any, len(names)), make([]string, len(names))
	for index, name := range names {
		files[index], texts[index] = name, textOf(t, root, name)
	}
	membership, ok := coreresource2.ProjectMembershipHash(engine.NewSession().FS(), root)
	if !ok {
		t.Fatal("the files of the project cannot be listed")
	}
	return jsv.NewObject(jsv.Member{Key: "hash", Value: coreresource2.SourceHash(texts)}, jsv.Member{Key: "files", Value: files},
		jsv.Member{Key: "membership", Value: jsv.NewObject(jsv.Member{Key: "root", Value: "."}, jsv.Member{Key: "hash", Value: membership})})
}

func proven(finding, proof *jsv.Object, rule string) *jsv.Object {
	finding.Set("ruleId", rule)
	finding.Object("fix").Set("sourceSnapshot", proof)
	return finding
}

func wrapThrow(id, file string, proof *jsv.Object) *jsv.Object {
	return proven(fixOf(id, replace(file, 1, strings.TrimSpace(throwing), strings.TrimSpace(throwingError))), proof, "throw-non-error")
}

// A fix that rests on what other files hold must not be written once they changed, though its own lines are the same.
func TestStaleProjectSources(t *testing.T) {
	const inherited = `{"files":["main.ts"]}`
	for name, sample := range map[string]struct {
		change  func(t *testing.T, root string)
		applies bool
	}{
		"nothing changed":        {func(*testing.T, string) {}, true},
		"another source changed": {func(t *testing.T, root string) { put(t, otherError, root, "setup.ts") }, false},
		"a source over the size limit": {func(t *testing.T, root string) {
			if err := os.Truncate(filepath.Join(root, "setup.ts"), snapshotByteLimit+1); err != nil {
				t.Fatal(err)
			}
		}, false},
		"a source is gone": {func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, "setup.ts")); err != nil {
				t.Fatal(err)
			}
		}, false},
		"the inherited configuration changed": {func(t *testing.T, root string) {
			put(t, `{"files":["main.ts","setup.ts"]}`, root, "base.json")
		}, false},
		"a source was added": {func(t *testing.T, root string) { put(t, otherError, root, "late.ts") }, false},
	} {
		start := func(t *testing.T) (string, *jsv.Object) {
			root := project(t, map[string]string{"package.json": "{}", "main.ts": throwing, "setup.ts": quietSetup, "base.json": inherited})
			finding := wrapThrow("a", "main.ts", proofOf(t, root, "main.ts", "setup.ts", "base.json"))
			sample.change(t, root)
			return root, inFiles("main.ts", finding)[0]
		}
		wantedText := throwing
		if sample.applies {
			wantedText = throwingError
		}
		t.Run("together, "+name, func(t *testing.T) {
			root, finding := start(t)
			for _, dryRun := range []bool{true, false} {
				_, err := Apply([]*jsv.Object{finding}, Options{Directory: root, DryRun: dryRun})
				if (err == nil) != sample.applies || err != nil && err.Error() != "#a: "+staleSourceSnapshot+". No files changed." {
					t.Errorf("dry run %v: %v", dryRun, err)
				}
			}
			if text := textOf(t, root, "main.ts"); text != wantedText {
				t.Errorf("main.ts %q", text)
			}
		})
		for _, checker := range []string{"rel", maintCommand} {
			t.Run(checker+", "+name, func(t *testing.T) {
				root, finding := start(t)
				_, stdout, err := checkerCase{checker: checker, options: named("a")}.run(t, root, finding)
				if err != nil || strings.Contains(stdout, staleSourceSnapshot) == sample.applies {
					t.Errorf("%v\n%s", err, stdout)
				}
				if text := textOf(t, root, "main.ts"); text != wantedText {
					t.Errorf("main.ts %q", text)
				}
			})
		}
	}
}

func TestProjectSourceChangedWhileFilesAreStaged(t *testing.T) {
	root := project(t, map[string]string{"main.ts": throwing, "other.ts": throwing, "setup.ts": quietSetup})
	proof := proofOf(t, root, "main.ts", "other.ts", "setup.ts")
	findings := []*jsv.Object{wrapThrow("a", "main.ts", proof), wrapThrow("b", "other.ts", proof)}
	commit := func(_ []*jsv.Object, updates []fixwrite.Edit, beforeWrite func() error) error {
		return fixwrite.WriteBatch(updates, fixwrite.BatchHooks{BeforeWrite: func() error {
			put(t, otherError, root, "setup.ts")
			return beforeWrite()
		}})
	}
	const expected = "#a: " + staleSourceSnapshot + ". No files changed."
	_, err := Apply(findings, Options{Directory: root, Commit: commit})
	if err != fixwrite.UsageError(expected) {
		t.Fatalf("error %v", err)
	}
	// Reuse the scan after the dependency changed. Both named fixes must be accounted for.
	for _, dryRun := range []bool{false, true} {
		var stdout, stderr bytes.Buffer
		session := &Session{Cwd: root, Stdout: &stdout, Stderr: &stderr}
		request := &command{scope: Scope{Directory: root}, approval: ApprovedEach, ids: []string{"a", "b"}, json: true, dryRun: dryRun}
		_, err := session.fix(request, Selection{Findings: findings, ByID: true}, false)
		if err != fixwrite.UsageError(expected) || stderr.Len() != 0 {
			t.Fatalf("dry run %v: error %v, stderr %q", dryRun, err, stderr.String())
		}
		var report struct {
			ChangedFiles int
			Applied      []any
			NotApplied   []struct{ ID, Reason string }
			Instructions string
			DryRun       bool
		}
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if report.DryRun != dryRun || report.Instructions != expected || report.ChangedFiles != 0 || len(report.Applied) != 0 || len(report.NotApplied) != 2 {
			t.Fatal(stdout.String())
		}
		for index, refusal := range report.NotApplied {
			if refusal.ID != request.ids[index] || refusal.Reason != "Selected batch blocked by "+expected {
				t.Errorf("unexpected refusal %+v", refusal)
			}
		}
	}
	for _, file := range []string{"main.ts", "other.ts"} {
		if text := textOf(t, root, file); text != throwing {
			t.Errorf("%s %q", file, text)
		}
	}
}

func TestMalformedProofIsRefused(t *testing.T) {
	root := project(t, map[string]string{"main.ts": throwing})
	for name, spoil := range map[string]func(proof *jsv.Object){
		// Its digest is that of no text, so only the empty list is wrong with it.
		"no files": func(proof *jsv.Object) {
			proof.Set("files", []any{})
			proof.Set("hash", coreresource2.SourceHash(nil))
		},
		"a NUL in a path":     func(proof *jsv.Object) { proof.Set("files", []any{"main.ts\x00"}) },
		"no digest":           func(proof *jsv.Object) { proof.Set("hash", "main") },
		"an empty membership": func(proof *jsv.Object) { proof.Set("membership", nil) },
		"a root outside":      func(proof *jsv.Object) { proof.Object("membership").Set("root", "..") },
	} {
		proof := proofOf(t, root, "main.ts")
		spoil(proof)
		if _, err := Apply([]*jsv.Object{wrapThrow("a", "main.ts", proof)}, Options{Directory: root}); err == nil || !strings.Contains(err.Error(), staleSourceSnapshot) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if text := textOf(t, root, "main.ts"); text != throwing {
		t.Errorf("main.ts %q", text)
	}
}

// Edits of one proof that cannot invalidate each other apply together. Any other edit of the sources ends the proof.
func TestEditsUnderOneProof(t *testing.T) {
	start := func(t *testing.T) (root string, both []*jsv.Object) {
		root = project(t, map[string]string{"package.json": "{}", "first.ts": throwing, "second.ts": throwing})
		proof := proofOf(t, root, "first.ts", "second.ts")
		return root, append(inFiles("first.ts", wrapThrow("a", "first.ts", proof)), inFiles("second.ts", wrapThrow("b", "second.ts", proof))...)
	}
	texts := func(t *testing.T, root string) string {
		return textOf(t, root, "first.ts") + textOf(t, root, "second.ts")
	}

	t.Run("together", func(t *testing.T) {
		root, both := start(t)
		written, err := Apply(both, Options{Directory: root})
		if err != nil || ids(written.Applied) != "a,b" || texts(t, root) != throwingError+throwingError {
			t.Errorf("%v, %q", err, texts(t, root))
		}
	})
	t.Run("by the checker", func(t *testing.T) {
		root, both := start(t)
		_, stdout, err := checkerCase{checker: "rel", options: named("a,b")}.run(t, root, both...)
		if err != nil || outcomes(t, stdout) != "applied a,b; alreadyApplied ; failed " || texts(t, root) != throwingError+throwingError {
			t.Errorf("%v, %q\n%s", err, texts(t, root), stdout)
		}
	})
	for name, change := range map[string]edit.Change{
		"adds a source":             {File: "setup.ts", Line: 1, After: otherError, Create: true},
		"changes a source":          replace("second.ts", 1, strings.TrimSpace(throwing), strings.TrimSpace(otherError)),
		"adds a configuration file": {File: "tsconfig.build.json", Line: 1, After: "{}", Create: true},
	} {
		t.Run("a peer that "+name, func(t *testing.T) {
			root, both := start(t)
			for _, dryRun := range []bool{true, false} {
				_, err := Apply([]*jsv.Object{both[0], fixOf("peer", change)}, Options{Directory: root, DryRun: dryRun})
				if err == nil || !strings.HasPrefix(err.Error(), "#a: another selected edit changes its project sources. No files changed.") {
					t.Errorf("dry run %v: %v", dryRun, err)
				}
			}
			if _, err := os.Stat(filepath.Join(root, change.File)); (err == nil) == change.Create || texts(t, root) != throwing+throwing {
				t.Errorf("written: %v, %q", err, texts(t, root))
			}
		})
	}
}

// maint reports several edits from one reading of a file.
func TestMaintEditsFromOneReadingOfAFile(t *testing.T) {
	const source = "one();\ntwo();\nthree();\n"
	for name, sample := range map[string]struct{ between, outcome, text string }{
		"follow each other":                 {"", "applied a,b; alreadyApplied ; failed ", "ONE();\ntwo();\nTHREE();\n"},
		"not after an edit without a proof": {"other", "applied a,other; alreadyApplied ; failed b", "ONE();\nTWO();\nthree();\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"package.json": "{}", "a.ts": source})
			proof := proofOf(t, root, "a.ts")
			findings, only := []*jsv.Object{proven(fixOf("a", replace("a.ts", 1, "one();", "ONE();")), proof, "rule")}, "a,b"
			if sample.between != "" {
				findings, only = append(findings, fixOf(sample.between, replace("a.ts", 2, "two();", "TWO();"))), "a,"+sample.between+",b"
			}
			findings = append(findings, proven(fixOf("b", replace("a.ts", 3, "three();", "THREE();")), proof, "rule"))
			_, stdout, err := checkerCase{checker: maintCommand, options: named(only)}.run(t, root, inFiles("a.ts", findings...)...)
			if err != nil || outcomes(t, stdout) != sample.outcome || textOf(t, root, "a.ts") != sample.text {
				t.Errorf("%v, %q\n%s", err, textOf(t, root, "a.ts"), stdout)
			}
		})
	}
}

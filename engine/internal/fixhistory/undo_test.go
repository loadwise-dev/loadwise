package fixhistory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

func undoProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := fixwrite.RealTarget(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// reread is the proof as a receipt on disk gives it back.
func reread(t *testing.T, proof *jsv.Object) *jsv.Object {
	t.Helper()
	parsed, err := jsv.Parse(jsv.MustStringify(proof, 0))
	if err != nil {
		t.Fatal(err)
	}
	return parsed.(*jsv.Object)
}

func requireUndoError(t *testing.T, root string, proof jsv.Value, part string) {
	t.Helper()
	edits, err := UndoEdits(root, proof, false)
	if err == nil || !strings.Contains(err.Error(), part) || edits != nil {
		t.Errorf("got %v, %v; want an error with %q", edits, err, part)
	}
}

func TestUndoRestoresEveryRecordedText(t *testing.T) {
	for name, texts := range map[string][2]string{
		"plain":          {"one\ntwo\n", "one\n2\n"},
		"after an emoji": {"😀 one", "😀 two"},
		"changed emoji":  {"a😀b", "a😁b"},
		"repeated emoji": {"😀", "😀😀"},
		"marked, CRLF":   {"\uFEFFa\r\nb\r\n", "\uFEFFa\r\nc\r\n"},
		"emptied":        {"text", ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := undoProject(t, map[string]string{"a.ts": texts[1], "new.ts": "made"})
			proof, err := reversalProof(root, []FileUpdate{
				{File: filepath.Join(root, "a.ts"), Before: &texts[0], After: texts[1]},
				{File: filepath.Join(root, "new.ts"), After: "made"},
			})
			if err != nil {
				t.Fatal(err)
			}
			edits, err := UndoEdits(root, reread(t, proof), false)
			if err != nil || len(edits) != 2 || *edits[0].After != texts[0] || edits[1].After != nil {
				t.Fatalf("%v %v", edits, err)
			}
		})
	}
}

// The TypeScript CLI counts UTF-16 units, so it can record an edit between the halves of one character.
func TestUndoRefusesAnEditInsideACharacter(t *testing.T) {
	manifest := func(files string) string {
		return `{"version":1,"files":` + files + `,"manifestHash":"` + digest(files) + `"}`
	}
	for name, sample := range map[string]struct{ before, after, edit string }{
		"half in the original": {"😀", "😁", `"start":1,"end":2,"original":"\ude00"`},
		"only the offsets":     {"😀", "😀😀", `"start":1,"end":3,"original":""`},
	} {
		t.Run(name, func(t *testing.T) {
			root := undoProject(t, map[string]string{"a.ts": sample.after})
			proof, err := jsv.Parse(manifest(`[{"file":"a.ts","afterHash":"` + digest(sample.after) + `","kind":"updated","edit":{` +
				sample.edit + `,"beforeHash":"` + digest(sample.before) + `"}}]`))
			if err != nil {
				t.Fatal(err)
			}
			requireUndoError(t, root, proof, "inside a character of a.ts")
			if text, _ := os.ReadFile(filepath.Join(root, "a.ts")); string(text) != sample.after {
				t.Errorf("the file changed to %q", text)
			}
		})
	}
}

func TestUndoRefusesWhatTheProofDoesNotCover(t *testing.T) {
	before := "one"
	root := undoProject(t, map[string]string{"a.ts": "two", "b.ts": "two"})
	updates := []FileUpdate{
		{File: filepath.Join(root, "a.ts"), Before: &before, After: "two"},
		{File: filepath.Join(root, "b.ts"), Before: &before, After: "two"},
	}
	proof, err := reversalProof(root, updates)
	if err != nil {
		t.Fatal(err)
	}
	requireUndoError(t, root, nil, "lacks supported reversal evidence")
	altered := reread(t, proof)
	altered.Set("manifestHash", digest("other"))
	requireUndoError(t, root, altered, "lacks supported reversal evidence")

	twice, err := reversalProof(root, []FileUpdate{updates[0], updates[0]})
	if err != nil {
		t.Fatal(err)
	}
	requireUndoError(t, root, reread(t, twice), "duplicated or linked: a.ts")

	outside := reread(t, proof)
	files, _ := outside.Array("files")
	files[0].(*jsv.Object).Set("file", "../a.ts")
	outside.Set("manifestHash", digest(jsv.MustStringify(files, 0)))
	requireUndoError(t, root, outside, "invalid reversal evidence")

	for _, name := range []string{"a.ts", "b.ts"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("edited"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	requireUndoError(t, root, reread(t, proof), "changed since the recorded fix: a.ts, b.ts")
}

func TestUndoResumesAnInterruptedReversal(t *testing.T) {
	before := "one"
	root := undoProject(t, map[string]string{"a.ts": "one", "b.ts": "two"})
	proof, err := reversalProof(root, []FileUpdate{
		{File: filepath.Join(root, "a.ts"), Before: &before, After: "two"},
		{File: filepath.Join(root, "b.ts"), Before: &before, After: "two"},
	})
	if err != nil {
		t.Fatal(err)
	}
	requireUndoError(t, root, reread(t, proof), "changed since the recorded fix: a.ts")
	edits, err := UndoEdits(root, reread(t, proof), true)
	if err != nil || len(edits) != 1 || filepath.Base(edits[0].File) != "b.ts" {
		t.Fatalf("%v %v", edits, err)
	}
}

package rule

import (
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestNoteOnceKeepsTheFirstLinePerKey(t *testing.T) {
	program := &Program{}
	program.Note("plain")
	program.NoteOnce("a", "first")
	program.NoteOnce("a", "second")
	program.NoteOnce("b", "other")
	program.Note("plain")
	if program.NoteCount() != 4 {
		t.Fatalf("expected 4 notes, got %d", program.NoteCount())
	}
	keyed := program.TakeKeyedNotes()
	want := []Note{{Line: "plain"}, {Key: "a", Line: "first"}, {Key: "b", Line: "other"}, {Line: "plain"}}
	for index := range want {
		if keyed[index] != want[index] {
			t.Fatalf("note %d: got %v, want %v", index, keyed[index], want[index])
		}
	}
	if program.NoteCount() != 0 || program.TakeNotes() != nil {
		t.Fatalf("taking the notes clears them")
	}
	program.NoteOnce("a", "again")
	if lines := program.TakeNotes(); len(lines) != 1 || lines[0] != "again" {
		t.Fatalf("a taken program may note a key again, got %v", lines)
	}
}

func TestFailureCode(t *testing.T) {
	if FailureCode(nil) != "" {
		t.Fatalf("no error has no code")
	}
	if code := FailureCode(&fs.PathError{Op: "open", Path: "x", Err: fs.ErrNotExist}); code != FailureNoEntry {
		t.Fatalf("not exist: %s", code)
	}
	if code := FailureCode(&fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}); code != FailureAccessDenied {
		t.Fatalf("permission: %s", code)
	}
	if code := FailureCode(errors.New("boom")); code != "errorString" {
		t.Fatalf("a plain error is named by its Go type, got %s", code)
	}
	_, failure := os.ReadFile("this/path/does/not/exist.txt")
	if code := FailureCode(failure); code != FailureNoEntry {
		t.Fatalf("a real missing file: %s", code)
	}
	directory := t.TempDir()
	_, failure = os.ReadFile(directory)
	if code := FailureCode(failure); code != FailureIsDirectory {
		t.Fatalf("reading a directory should report EISDIR as Node does, got %s (%v)", code, failure)
	}
}

// A file system without its own failure codes falls back to probes: a folder is EISDIR, an absent path ENOENT.
func TestReadFileOrFailureFallback(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{"/project/src/a.ts": "text"}, true)
	cases := []struct{ path, text, code string }{
		{"/project/src/a.ts", "text", ""},
		{"/project/src", "", FailureIsDirectory},
		{"/project/missing.ts", "", FailureNoEntry},
	}
	for _, testCase := range cases {
		text, code := ReadFileOrFailure(fileSystem, testCase.path)
		if text != testCase.text || code != testCase.code {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", testCase.path, text, code, testCase.text, testCase.code)
		}
	}
}

func TestRegisterDirect(t *testing.T) {
	called := false
	RegisterDirect(Direct{Entry: "checkTestOnly", Checker: "sec", Unit: "T-test", Run: func(call *DirectCall) ([]*Finding, error) {
		called = true
		return nil, Unsupported("no %s", "replay")
	}})
	found := DirectFor("sec", "checkTestOnly")
	if found == nil || DirectFor("rel", "checkTestOnly") != nil {
		t.Fatalf("the function is registered for its checker only")
	}
	_, failure := found.Run(&DirectCall{})
	var unsupported UnsupportedError
	if !called || !errors.As(failure, &unsupported) || unsupported.Reason != "no replay" {
		t.Fatalf("unexpected result: %v", failure)
	}
	defer func() {
		if recover() == nil {
			t.Fatalf("a second registration must panic")
		}
	}()
	RegisterDirect(Direct{Entry: "checkTestOnly", Checker: "sec", Unit: "T-test", Run: found.Run})
}

func TestAnalyzerContextSlot(t *testing.T) {
	context := &Context{}
	if AnalyzerContextOf[*Program](context) != nil {
		t.Fatalf("an empty slot gives the zero value")
	}
	program := &Program{Index: 7}
	context.SetAnalyzerContext(program)
	if AnalyzerContextOf[*Program](context) != program || AnalyzerContextOf[*Scan](context) != nil {
		t.Fatalf("the slot gives the stored value for its own type only")
	}
}

func TestGapsListTableNamesWithoutAnEntry(t *testing.T) {
	RegisterAnalyzer(Analyzer{Pillar: "test-gaps", Order: map[Hook][]string{"test-gaps.file": {"a#one", "a#two"}}})
	Register(fileEntry("test-gaps.file", "a#one", "R-owner"))
	var names []string
	for _, gap := range Gaps() {
		if gap.Hook == "test-gaps.file" {
			names = append(names, gap.Name)
		}
	}
	if len(names) != 1 || names[0] != "a#two" {
		t.Fatalf("expected only a#two to be a gap, got %v", names)
	}
}

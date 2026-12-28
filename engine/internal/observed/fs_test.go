package observed

import (
	"os"
	"path/filepath"
	"testing"
)

// A check lists node_modules/@types in every folder above a project. Recorded without an answer, each of those
// folders would have to stay untouched for the whole check, the user's home among them.
func TestListingAMissingFolderIsRecordedWithItsAnswer(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "file.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.ToSlash(filepath.Join(base, "node_modules", "@types"))
	Start()
	FS().GetAccessibleEntries(missing)
	FS().GetAccessibleEntries(filepath.ToSlash(base))
	record := Stop()
	if kind := record.Paths[missing]; kind&Missing == 0 || kind&Unanswered != 0 {
		t.Errorf("the missing folder is recorded as %b, want it missing and answered", kind)
	}
	if kind := record.Paths[filepath.ToSlash(base)]; kind&Content == 0 {
		t.Errorf("the listed folder is recorded as %b, want its listing", kind)
	}
}

func TestAQuestionIsHandedToTheFollowerBeforeItsAnswer(t *testing.T) {
	RegisterRunner("observed-test", func(string, []string, string) Answer { return Answer{} })
	var followed []Query
	Start()
	Follow(func(query Query) { followed = append(followed, query) })
	Asking("observed-test", "folder", []string{"status"}, "")
	Asked("observed-test", "folder", []string{"status"}, "", Answer{Stdout: "clean"})
	record := Stop()
	Asking("observed-test", "folder", []string{"late"}, "")
	if len(followed) != 1 || len(record.Queries) != 1 || followed[0].Args[0] != "status" {
		t.Errorf("the follower saw %v of the recorded %v, want the one question", followed, record.Queries)
	}
}

func TestALinePrintedPastTheResultIsAnEffect(t *testing.T) {
	Start()
	Stderr("Note: something")
	record := Stop()
	if want := (Effect{Name: StderrEffect, Argument: "Note: something"}); len(record.Effects) != 1 || record.Effects[0] != want {
		t.Errorf("recorded %+v, want %+v", record.Effects, want)
	}
}

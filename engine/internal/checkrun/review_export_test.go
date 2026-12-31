package checkrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestReviewFixSavesTheReport(t *testing.T) {
	project, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		switch name {
		case "LOCALAPPDATA", "XDG_STATE_HOME", "HOME", "USERPROFILE":
			return state
		}
		return ""
	}
	report := jsv.NewObject(jsv.Member{Key: "changedFiles", Value: 1.0})
	message := ReviewFix(Options{Cwd: project, Argv: []string{"--apply", "--review"}, Getenv: getenv}, project, report)
	if !strings.HasPrefix(message, "Saved for this project.") {
		t.Fatal(message)
	}
	saved := ""
	_ = filepath.WalkDir(state, func(file string, entry os.DirEntry, err error) error {
		if err == nil && entry.Name() == "report.json" {
			contents, _ := os.ReadFile(file)
			saved = string(contents)
		}
		return nil
	})
	if !strings.Contains(saved, `"command":"fix"`) || !strings.Contains(saved, `"changedFiles":1`) {
		t.Errorf("saved %q", saved)
	}
}

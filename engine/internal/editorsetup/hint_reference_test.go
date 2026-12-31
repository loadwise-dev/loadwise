package editorsetup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testdata/hints.json holds the expected editor setup hint of each case.
func TestSetupHintMatchesReference(t *testing.T) {
	var cases []struct {
		Task, Show   bool
		Env          map[string]string
		Folder, Hint string
	}
	recorded, err := os.ReadFile(filepath.Join("testdata", "hints.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(recorded, &cases); err != nil || len(cases) == 0 {
		t.Fatal(err)
	}
	box := newSandbox(t)
	box.projectInstall()
	if err := os.Mkdir(filepath.Join(box.project, "sub"), 0o777); err != nil {
		t.Fatal(err)
	}
	configured := false
	for _, test := range cases {
		if test.Task && !configured {
			configured = true
			if _, err := box.env.setupTask(box.project, box.env.cliEntry(), false); err != nil {
				t.Fatal(err)
			}
		}
		t.Run("", func(t *testing.T) {
			for name, value := range test.Env {
				t.Setenv(name, value)
			}
			if got := box.env.SetupHint(filepath.Join(box.project, test.Folder), time.Time{}, test.Show); got != test.Hint {
				t.Errorf("%+v: %q", test, got)
			}
		})
	}
}

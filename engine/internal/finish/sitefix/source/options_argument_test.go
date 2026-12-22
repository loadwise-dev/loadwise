package source

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// The edits are what the TypeScript addOptionsArgument returned (maint/testdata/helpers/record.mjs); both Go copies of
// it must give them. The sources are ASCII, so the offsets are byte offsets too.
func TestAddOptionsArgumentMatchesTypeScript(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "maint", "testdata", "helpers", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		OptionArguments []struct {
			Source string
			Edit   struct {
				Start, End int
				Text       string
			}
		}
	}
	if err := json.Unmarshal(text, &recorded); err != nil {
		t.Fatal(err)
	}
	for _, recording := range recorded.OptionArguments {
		file := sitefix.Parse("/helpers/sample.ts", recording.Source, core.ScriptKindTS)
		call := file.Statements.Nodes[0].Expression()
		want := sitefix.Edit{Start: recording.Edit.Start, End: recording.Edit.End, NewText: recording.Edit.Text}
		for name, got := range map[string]sitefix.Edit{
			"fixkit":        fixkit.AddOptionsArgument(file, call, "timeout: 500"),
			"http timeouts": addOptionsArgument(file, call, "timeout: 500", recording.Source),
		} {
			if got != want {
				t.Errorf("%s of %q: %+v, want %+v", name, recording.Source, got, want)
			}
		}
	}
}

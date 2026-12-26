package analysismodule

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestUnsupportedScriptsReportMissingCoverage(t *testing.T) {
	for _, scenario := range []struct {
		changed         []string
		onlyUnsupported bool
		skips, checked  int
	}{
		{nil, false, 2, 1},
		{nil, true, 2, 0},
		{[]string{"main.ts", "view.cjsx"}, false, 1, 1},
		{[]string{"main.ts"}, false, 0, 1},
		{[]string{"view.cjsx"}, false, 1, 0},
	} {
		changed := scenario.changed
		newFS := func() vfs.FS {
			sources := map[string]string{
				"/repo/view.cjsx":  "App = -> <button />",
				"/repo/other.mjsx": "Other = -> null",
			}
			if !scenario.onlyUnsupported {
				sources["/repo/main.ts"] = "export const f = (a: any) => a;"
			}
			return (&preparationFS{FS: vfstest.FromMap(sources, true)}).withProgram()
		}
		files := newFS()
		notes := []string{}
		host := ScanHost{WithoutGit: true, WorkerLimit: 2, NewWorkerFS: newFS, ChangedFiles: changed,
			NoteOnce: func(_, message string) { notes = append(notes, message) }, NoteFlowSkips: func([]model.SkippedFile) {},
			LanguageOf: func(string) (string, bool) { return "", false },
			CreateResolver: func(root string, sources, declarations []string) model.ModuleResolver {
				return maintinputs.CreateResolver(files, root, sources, declarations, nil)
			},
		}
		result, err := Scan(files, host, "/repo", model.MaintainabilityPolicy{}, model.ScanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.SkippedFiles) != scenario.skips || len(result.Defects) > 0 || result.ScannedFiles != scenario.checked || (len(result.Findings) > 0) != (scenario.checked > 0) {
			t.Fatalf("changed %v: checked %d, skips %v, defects %d, findings %d", changed, result.ScannedFiles, result.SkippedFiles, len(result.Defects), len(result.Findings))
		}
		if changed == nil && !slices.Contains(result.SkippedRules, "unused-export") {
			t.Error("cannot infer unused exports without all importers")
		}
		for _, entry := range result.SkippedFiles {
			if !strings.Contains(entry.Reason, "Unsupported") || !strings.Contains(strings.Join(notes, " "), entry.File) {
				t.Errorf("skipped %v, notes %v", entry, notes)
			}
		}
	}
}

package checkrun

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestUnreferencedGeneratedFilesStayInAllFindings(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json":      `{"private":true}`,
		"src/main.ts":       "import './used';",
		"src/used.ts":       "export const used = true;",
		"src/layout.ts":     "// Generated file, do not edit.\nexport const keyboardRows = { KeyA: 65 };",
		"src/manual.ts":     "export const keyboardRows = { KeyB: 66 };",
		"src/manual.gen.ts": "export const keyboardRows = { KeyC: 67 };",
		"src/example.ts":    "export const banner = '// Generated file, do not edit.';",
	})
	for _, mode := range []string{"default", "--all-findings"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"--only", "maint", "--json"}
			want := map[string]bool{"src/manual.ts": false, "src/manual.gen.ts": false, "src/example.ts": false}
			if mode == "--all-findings" {
				args = append(args, mode)
				want["src/layout.ts"] = true
			}
			result := runMode(t, project, args)
			var report struct {
				Maintainability struct {
					Findings []struct{ File, RuleID, ContextualReason string }
				}
			}
			if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
				t.Fatalf("%v: %s", err, result.Stderr)
			}
			got := map[string]bool{}
			for _, finding := range report.Maintainability.Findings {
				if finding.RuleID == "unreferenced-file" {
					got[finding.File] = finding.ContextualReason != ""
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("unreferenced files and contextual flags = %v, want %v", got, want)
			}
		})
	}
}

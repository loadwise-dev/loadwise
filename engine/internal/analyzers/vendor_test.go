package analyzers_test

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	_ "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	_ "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coresuspicious"
	_ "github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestVendorDirectoryAboveProject(t *testing.T) {
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	const root = "vendor/app/"
	const source = `export function Icon(value) {
		if (value = 1) return null;
		return <img src="icon.svg" />;
	}`
	project := testprogram.New(t, map[string]string{
		root + "src/icon.tsx":            source,
		root + "vendor/lib/package.json": "{}",
		root + "vendor/lib/icon.tsx":     source,
		root + "src/icon.min.js":         source,
	})
	scan := project.Engine.Scan
	scan.Policy = &rule.Policy{Data: map[string]json.RawMessage{"projectDirectory": json.RawMessage(`"/project/vendor/app"`)}}
	for pillar, expected := range map[string]string{"reliability": "assignment-in-condition", "accessibility": "a11y-img-missing-alt"} {
		for _, name := range []string{"src/icon.tsx", "vendor/lib/icon.tsx", "src/icon.min.js"} {
			file := project.File(t, root+name)
			context := rule.NewContext(scan, project.Engine, file, pillar)
			rule.AnalyzerFor(pillar).AnalyzeFile(context)
			findings := context.Findings()
			if name != "src/icon.tsx" {
				if len(findings) != 0 {
					t.Errorf("%s analyzed %s", pillar, name)
				}
				continue
			}
			if len(findings) != 1 || findings[0].RuleID() != expected || findings[0].File() != file.FileName() {
				t.Errorf("%s expected %s at %s, got %v", pillar, expected, file.FileName(), findings)
			}
		}
	}
}

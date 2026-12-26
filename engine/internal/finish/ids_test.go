package finish

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type memorySources map[string]string

func (m memorySources) Read(absolute string) (string, bool) {
	text, ok := m[absolute]
	return text, ok
}

func (memorySources) Tree(string) *ast.SourceFile { return nil }

func TestHashParts(t *testing.T) {
	// crypto.createHash('sha1').update('a\0b').digest('hex').slice(0, 12)
	if got := HashParts("a", "b"); got != "4a3dec2d1f82" {
		t.Errorf("HashParts = %s", got)
	}
}

func TestDuplicateLinesUseDeclarationNames(t *testing.T) {
	text := "function first() {\n  console.log(1);\n}\nclass Box {\n  run() {\n    console.log(1);\n  }\n}\nconst x = () => {\n  console.log(1);\n};\n"
	env := &Env{Cwd: `C:\repo`, Path: testEnv("").Path, Sources: memorySources{`C:\repo\a.ts`: text}}
	findings := []*jsv.Object{}
	for _, line := range []float64{2, 6, 10, 10} {
		finding := jsv.NewObject()
		finding.Set("file", "a.ts")
		finding.Set("line", line)
		finding.Set("ruleId", "stray-console")
		findings = append(findings, finding)
	}
	env.AssignSourceIDs(findings, `C:\repo`)
	base := HashParts("stray-console", "a.ts", "console.log(1);")
	want := []string{
		HashParts(base, "first"),
		HashParts(base, "Box", "run"),
		HashParts(base, "x"),
		HashParts(base, "x") + "-2",
	}
	for index, finding := range findings {
		if got := finding.Str("id"); got != want[index] {
			t.Errorf("finding %d: id %s, want %s", index, got, want[index])
		}
	}
}

func TestSourceIDsMatchRecordings(t *testing.T) {
	eachRecordedCall(t, "performance/cli/finding-ids.js#assignFindingIds", func(t *testing.T, call recorded) {
		findings := objects(call.Args[0])
		root, _ := call.Args[1].(string)
		testEnv(call.Cwd).AssignSourceIDs(findings, root)
		sameJSON(t, "findings", findings, call.After[0])
	})
}

func TestMaintIDsMatchRecordings(t *testing.T) {
	eachRecordedCall(t, "maintainability/cli/finding-ids.js#assignFindingIds", func(t *testing.T, call recorded) {
		findings := objects(call.Args[0])
		root, _ := call.Args[1].(string)
		lines := map[string][]string{}
		if sourceLines, ok := call.Args[2].(*golden.Map); ok && sourceLines.Elided == 0 {
			for _, entry := range sourceLines.Entries {
				file, _ := entry[0].(string)
				var texts []string
				for _, line := range entry[1].([]any) {
					text, _ := line.(string)
					texts = append(texts, text)
				}
				lines[file] = texts
			}
		}
		testEnv(call.Cwd).AssignMaintIDs(findings, root, lines)
		sameJSON(t, "findings", findings, call.After[0])
	})
}

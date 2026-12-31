package finish

import (
	"slices"
	"strings"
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

func TestBaselineBaseIDsKeepNormalizedAndRawLinesSeparate(t *testing.T) {
	env := testEnv(`C:\repo`)
	env.Sources = memorySources{`C:\repo\a.ts`: "first();\n  second();\n", `C:\repo\b.ts`: "third();\n"}
	makeFinding := func(file, rule string, line float64) *jsv.Object {
		return jsv.NewObject(jsv.Member{Key: "file", Value: file}, jsv.Member{Key: "line", Value: line}, jsv.Member{Key: "ruleId", Value: rule})
	}
	first := makeFinding("a.ts", "one", 1)
	findings := []*jsv.Object{first, makeFinding("a.ts", "two", 1), makeFinding("a.ts", "one", 2), makeFinding("b.ts", "one", 1), first}
	normalize := func(file string, line jsv.Value) (string, bool) {
		return "normalized", file == "a.ts" && line == float64(1)
	}
	got := env.FindingBaseIDs(findings, env.Cwd, normalize)
	want := []string{
		HashParts("one", "a.ts", "normalized"), HashParts("two", "a.ts", "normalized"),
		HashParts("one", "a.ts", "second();"), HashParts("one", "b.ts", "third();"),
		HashParts("one", "a.ts", "normalized"),
	}
	for index, expected := range want {
		if got[index] != expected {
			t.Errorf("finding %d: got %s, want %s", index, got[index], expected)
		}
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

func BenchmarkBaselineRepeatedLine(b *testing.B) {
	const findingCount = 256
	env := testEnv(`C:\repo`)
	source := strings.Repeat("use(value);", 4096)
	env.Sources = memorySources{`C:\repo\a.ts`: source}
	findings := make([]*jsv.Object, findingCount)
	for index := range findings {
		findings[index] = jsv.NewObject(
			jsv.Member{Key: "file", Value: `C:\repo\a.ts`},
			jsv.Member{Key: "line", Value: float64(1)},
			jsv.Member{Key: "ruleId", Value: "rule"},
		)
	}
	for _, mode := range []string{"raw", "normalized"} {
		b.Run(mode, func(b *testing.B) {
			var normalize func(string, jsv.Value) (string, bool)
			if mode == "normalized" {
				normalize = func(string, jsv.Value) (string, bool) { return source, true }
			}
			b.ReportAllocs()
			for b.Loop() {
				env.FindingBaseIDs(findings, env.Cwd, normalize)
			}
		})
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

func TestAFixSelectionKeyKeepsTheBaselineBaseID(t *testing.T) {
	env := testEnv(`C:\repo`)
	env.Sources = memorySources{`C:\repo\a.ts`: "first();\n"}
	finding := func(members ...jsv.Member) []*jsv.Object {
		base := []jsv.Member{{Key: "file", Value: "a.ts"}, {Key: "line", Value: 1.0}, {Key: "ruleId", Value: "one"}}
		return []*jsv.Object{jsv.NewObject(append(base, members...)...)}
	}
	plain := env.FindingBaseIDs(finding(), env.Cwd, nil)
	configured := env.FindingBaseIDs(finding(jsv.Member{Key: "fixSelectionKey", Value: "budget=100"}), env.Cwd, nil)
	if !slices.Equal(plain, configured) {
		t.Errorf("base ids %v and %v", plain, configured)
	}
}

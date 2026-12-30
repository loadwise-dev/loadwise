package syntaxops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"unicode/utf16"
)

// Each recorded result was compared with the TypeScript function the operation replaces.
func TestRecordedOperations(t *testing.T) {
	recorded, err := os.ReadFile("testdata/recorded.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Input  json.RawMessage `json:"input"`
		Result any             `json:"result"`
	}
	if err := json.Unmarshal(recorded, &cases); err != nil {
		t.Fatal(err)
	}
	for _, recordedCase := range cases {
		if got := decoded(t, runOperation(recordedCase.Input)); !reflect.DeepEqual(got["result"], recordedCase.Result) {
			t.Errorf("%s\n got %v\nwant %v", recordedCase.Input, got, recordedCase.Result)
		}
	}
}

func TestMergeImportsPreservesUTF16OffsetsInRequestOrder(t *testing.T) {
	const header = "// 🍎\r\n"
	const first = "import { one } from 'first';"
	const second = "import { two } from 'second';"
	const text = header + first + "\r\n" + second + "\r\nconst body = '中文';"
	firstStart := len(utf16.Encode([]rune(header)))
	secondStart := firstStart + len(first+"\r\n")
	for _, trial := range []struct {
		edits []importEdit
		want  []textEdit
	}{
		{
			[]importEdit{{ModuleSpecifier: "second", Named: []string{"blue"}}, {ModuleSpecifier: "first", Named: []string{"red"}}},
			[]textEdit{
				{secondStart, secondStart + len(second), "import { two, blue } from 'second';"},
				{firstStart, firstStart + len(first), "import { one, red } from 'first';"},
			},
		},
		{[]importEdit{{ModuleSpecifier: "first", Named: []string{"one"}}}, []textEdit{}},
	} {
		result, err := mergeImports(mergeImportsInput{File: "index.ts", Text: text, Edits: trial.edits})
		if err != nil {
			t.Fatal(err)
		}
		if got := result.(map[string]any)["textEdits"]; !reflect.DeepEqual(got, trial.want) {
			t.Errorf("import edits = %#v, want %#v", got, trial.want)
		}
	}
}

func decoded(t *testing.T, value any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// The refusals of lib/shared/fix/fix-typecheck.ts over the same trials, in one run: a new error, a lost export that
// breaks an importer, and a candidate that changes nothing after those.
func TestTypesAcrossOneRun(t *testing.T) {
	project := t.TempDir()
	write := func(name, text string) string {
		file := filepath.Join(project, name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	write("tsconfig.json", `{"compilerOptions":{"strict":true},"include":["*.ts"]}`)
	original := "export const count: number = 1;\n"
	library := write("library.ts", original)
	write("consumer.ts", "import { count } from './library.js';\nexport const copy = count;\n")
	trial := func(candidate string) []refusal {
		result, err := types(typesInput{
			Directory: project, Run: "test",
			Originals:  []textFile{{library, &original}},
			Candidates: []textFile{{library, &candidate}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.(typesResult).Refusals
	}
	expect := func(refusals []refusal, prefix string) {
		t.Helper()
		if len(refusals) != 1 || len(refusals[0].Diagnostic) < len(prefix) || refusals[0].Diagnostic[:len(prefix)] != prefix {
			t.Fatalf("refusals = %v, want one starting with %q", refusals, prefix)
		}
	}
	expect(trial("export const count: number = 'two';\n"), "TS2322: ")
	expect(trial("export const total: number = 1;\n"), "TS2305: ")
	if refusals := trial("export const count: number = 2;\n"); len(refusals) != 0 {
		t.Fatalf("refusals = %v, want none", refusals)
	}
}

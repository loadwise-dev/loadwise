package syntaxops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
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

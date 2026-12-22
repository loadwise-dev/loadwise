package securitybindings_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type wantedLibraryCall struct {
	Module   *string `json:"module"`
	Exported *string `json:"exported"`
	Method   *string `json:"method"`
	Tier     string  `json:"tier"`
}

// testdata/library_call_cases.json holds the calls the TypeScript binding tests asked context.libraryCall about, with
// its answers.
func TestLibraryCallsEqualTypescriptTests(t *testing.T) {
	content, err := os.ReadFile("testdata/library_call_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Programs []map[string]string `json:"programs"`
		Calls    []struct {
			Program int                `json:"program"`
			File    string             `json:"file"`
			Start   int                `json:"start"`
			End     int                `json:"end"`
			Want    *wantedLibraryCall `json:"want"`
		} `json:"calls"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for programIndex, files := range cases.Programs {
		project := testprogram.New(t, files)
		context := &rule.Context{Checker: project.Checker}
		for _, test := range cases.Calls {
			if test.Program != programIndex {
				continue
			}
			call := testprogram.NodeAt(project.File(t, test.File), test.Start, test.End, ast.IsCallExpression)
			got := wantedOf(securitybindings.LibraryCall(call, context))
			if !reflect.DeepEqual(got, test.Want) {
				gotText, _ := json.Marshal(got)
				wantText, _ := json.Marshal(test.Want)
				t.Errorf("%s: got %s, want %s", files[test.File], gotText, wantText)
			}
		}
	}
}

func wantedOf(call *model.LibraryCall) *wantedLibraryCall {
	if call == nil {
		return nil
	}
	return &wantedLibraryCall{call.Module, call.Exported, call.Method, string(call.Tier)}
}

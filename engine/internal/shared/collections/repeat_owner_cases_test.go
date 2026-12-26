package collections_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// testdata/repeat_owner_cases.json holds the programs of test/performance/collections/repeated.test.ts with the loop or
// callback the TypeScript findRepeatOwner gave each probe call.
func TestRepeatOwnersMatchTheTypeScriptOnes(t *testing.T) {
	data, err := os.ReadFile("testdata/repeat_owner_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		Programs []map[string]string
		Cases    []struct {
			Program    int
			File       string
			Start, End int
			Owner      *struct {
				Kind       string
				Start, End int
			}
		}
	}
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	projects := map[int]*testprogram.Project{}
	for _, testCase := range recorded.Cases {
		if projects[testCase.Program] == nil {
			projects[testCase.Program] = testprogram.New(t, recorded.Programs[testCase.Program])
		}
		project := projects[testCase.Program]
		sourceFile := project.File(t, testCase.File)
		call := testprogram.NodeAt(sourceFile, testCase.Start, testCase.End, ast.IsCallExpression)
		owner := collections.FindRepeatOwner(call, project.Checker)
		label := testprogram.Text(sourceFile, call)
		if testCase.Owner == nil {
			if owner != nil {
				t.Errorf("%s: owned by %s", label, owner.Kind)
			}
			continue
		}
		want := testprogram.NodeAt(sourceFile, testCase.Owner.Start, testCase.Owner.End, func(node *ast.Node) bool {
			return strings.TrimPrefix(node.Kind.String(), "Kind") == testCase.Owner.Kind
		})
		if want == nil || owner != want {
			t.Errorf("%s: owner %v, want %s", label, owner, testCase.Owner.Kind)
		}
	}
}

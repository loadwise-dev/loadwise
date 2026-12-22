package ormprisma

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// testdata/collection_size_cases.json holds the programs of test/performance/collection-provenance.test.ts with the
// size the TypeScript trace gave each probed expression.
func TestCollectionSizesMatchTheTypeScriptTrace(t *testing.T) {
	data, err := os.ReadFile("testdata/collection_size_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		Programs []map[string]string
		Cases    []struct {
			Program    int
			File       string
			Start, End int
			Repeat     bool
			Size       collectionanalysis.CollectionSize
		}
	}
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	for _, testCase := range recorded.Cases {
		source := recorded.Programs[testCase.Program]["main.ts"]
		project := testprogram.New(t, recorded.Programs[testCase.Program])
		sourceFile := project.File(t, testCase.File)
		node := testprogram.NodeAt(sourceFile, testCase.Start, testCase.End, func(node *ast.Node) bool { return !ast.IsStatement(node) })
		if node == nil {
			t.Fatalf("no node in %s", source)
		}
		context := rule.NewContext(project.Engine.Scan, project.Engine, sourceFile, "perf")
		provenance := CollectionProvenance
		if testCase.Repeat {
			provenance = RepeatProvenance
		}
		if got := provenance(node, context); got.Size != testCase.Size {
			t.Errorf("%s: %s (%s), want %s", source, got.Size, got.Reason, testCase.Size)
		}
	}
}

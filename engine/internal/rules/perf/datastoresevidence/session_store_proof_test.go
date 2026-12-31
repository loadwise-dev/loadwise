package datastoresevidence

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSessionStoreProof(t *testing.T) {
	const source = `import session from "express-session";
		declare const app: any;
		app.use(session({secret: "s"}));
		if (process.env.NODE_ENV !== "production") app.use(session({secret: "s"}));`
	for path, want := range map[string][]bool{"server.ts": {true, false}, "test/app.test.ts": {false, false}} {
		project := testprogram.New(t, map[string]string{path: source})
		file := project.File(t, path)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
		var got []bool
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			got = append(got, report.Details != nil && report.Details.String("confidenceReason") == evidence.ProcessSessionStore)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				SessionStoreCheck(context, node)
			}
		})
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
}

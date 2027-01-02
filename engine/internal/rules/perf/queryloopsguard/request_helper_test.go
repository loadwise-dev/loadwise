package queryloopsguard

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSyncHelperNeedsRequestReachability(t *testing.T) {
	const source = `declare function compute(value: string): string;
		function prepare(value: string) { return compute(value); }
	`
	const service = `async function run(value: string) { return prepare(value); }`
	for _, test := range []struct {
		file, entry string
		confirm     bool
	}{
		{"api.ts", `export async function handle(req, res) { return res.send(await run(req.body)); }`, true},
		{"startup.ts", `void run("startup");`, false},
		{"task.worker.ts", `export async function work(job) { await run(job.payload); }`, false},
		{"deferred.ts", `export function handle(req, res) { res.on("finish", async () => prepare(req.body)); }`, false},
		{"library.ts", `export { run };`, false},
	} {
		t.Run(test.file, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{test.file: source + test.entry + "\n" + service})
			file := project.File(t, test.file)
			context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
			reports := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				reports++
				if (report.Details != nil) != test.confirm {
					t.Errorf("confirmed = %v, want %v", report.Details != nil, test.confirm)
				}
				if report.Details != nil && (report.Details.String("confidence") != "confirmed" ||
					evidence.RequestSyncHelper == "" || report.Details.String("confidenceReason") != evidence.RequestSyncHelper) {
					t.Error("missing request reachability evidence")
				}
			}
			// Exercise scheduling independently of operation recognition.
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "compute" {
					reportThroughHelper(syncHashCall{node: node, name: node.Expression()}, "node-sync-crypto-in-async", syncHashAdvice{}, context)
				}
			}
			if reports != 1 {
				t.Errorf("got %d reports, want 1", reports)
			}
		})
	}
}

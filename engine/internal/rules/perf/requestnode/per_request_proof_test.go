package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The contextual reasons ask the file system which scan it belongs to.
type scannedFS struct {
	vfs.FS
	scan *rule.Scan
}

func (fileSystem scannedFS) LoadwiseScan() *rule.Scan { return fileSystem.scan }

func TestPerRequestBlockingProof(t *testing.T) {
	const source = `import {readFileSync, existsSync, readdirSync, rmSync} from "node:fs";
		const helper = async () => readFileSync("a");
		const deeper = () => helper();
		export const handler = async (req: any, res: any) => {
			readFileSync("page");
			existsSync("page");
			deeper();
			readdirSync("folder"); rmSync("old");
		};
		export async function boot() { readFileSync("config"); }`
	project := testprogram.New(t, map[string]string{"routes.ts": source})
	file := project.File(t, "routes.ts")
	project.Engine.FS = scannedFS{FS: project.FS, scan: project.Engine.Scan}
	project.Engine.Scan.FS = project.Engine.FS
	for _, example := range []struct {
		proofOnly bool
		want      []string
	}{
		// helper (two calls down), the direct read, the probe, two calls that move no contents, boot
		{false, []string{"", evidence.PerRequestFileContent, "", "", "", ""}},
		{true, []string{evidence.PerRequestFileContent}},
	} {
		scan := project.Engine.Scan
		scan.ProofOnlyRules = map[string]bool{syncFsRule: example.proofOnly}
		context := rule.NewContext(scan, project.Engine, file, "perf")
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reason := ""
			if report.Details != nil {
				reason = report.Details.String("confidenceReason")
			}
			got = append(got, reason)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckNodeBlockingCall(context, node, nil)
			}
		})
		if !slices.Equal(got, example.want) {
			t.Errorf("proofOnly=%v got %q, want %q", example.proofOnly, got, example.want)
		}
	}
}

package queryloopsrequest

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// scannedFiles is the test program's file system as a scan of the engine sees it.
type scannedFiles struct {
	vfs.FS
	scan *rule.Scan
}

func (files scannedFiles) LoadwiseScan() *rule.Scan { return files.scan }

func TestScriptEvidence(t *testing.T) {
	const call = "import url from 'node:url';\nfetch(url.format('https://example.com'));\n"
	files := map[string]string{
		"package.json":               `{"name":"app","private":true}`,
		"scripts/publish.ts":         call,
		"scripts/client.ts":          "import url from 'node:url';\nexport const load = () => fetch(url.format('https://example.com'));\n",
		"src/tools/api/fetch.ts":     call,
		"src/shebang.ts":             "#!/usr/bin/env node\n" + call,
		"src/server.ts":              "#!/usr/bin/env node\n" + call + "declare const app: any;\napp.listen(80);\n",
		"src/generate-report.ts":     call,
		"src/generatePdf.ts":         "import url from 'node:url';\nexport const make = () => fetch(url.format('https://example.com'));\n",
		"assets/scripts/survey.ts":   "fetch('https://example.com');\n",
		"packages/ida-auth-sdk/a.ts": call,
	}
	project := testprogram.New(t, files)
	project.Engine.FS = scannedFiles{project.FS, project.Engine.Scan}
	for name, want := range map[string]bool{
		"scripts/publish.ts": true, "scripts/client.ts": false, "src/tools/api/fetch.ts": false, "src/shebang.ts": true,
		"src/generate-report.ts": true, "src/generatePdf.ts": false, "src/server.ts": false, "assets/scripts/survey.ts": false, "packages/ida-auth-sdk/a.ts": false,
	} {
		file := project.File(t, name)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		fetch := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && tsx.Text(file, node.Expression()) == "fetch"
		})
		if got := runsAsScript(fetch, context); got != want {
			t.Errorf("%s runs as a script = %t, want %t", name, got, want)
		}
	}
}

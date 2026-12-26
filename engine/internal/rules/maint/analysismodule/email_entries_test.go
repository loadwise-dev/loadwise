package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestReactEmailPreviewEntries(t *testing.T) {
	const manifest = "packages/app/package.json"
	const folder = "packages/app/messages/"
	const script = "email dev --dir messages --port 3001"
	const preview = "import Template from '../_templates/Hello'; export default function Hello(){return (<Template/>)}"
	const config = `{"devDependencies":{"react-email":"6"},"scripts":{"preview":"dotenv -e .env.local -- email dev --dir messages --port 3001"}}`
	files := []string{folder + "account/Hello.tsx", folder + "Invoice.jsx", folder + "_templates/Hello.tsx",
		folder + "account/helper.tsx", folder + "account/util.tsx", folder + "nested/account/Hello.tsx",
		folder + "account/_partials/Body.tsx", folder + ".hidden/Hello.tsx",
		"packages/app/messages-old/Hello.tsx", "packages/peer/messages/Hello.tsx"}
	nested := folder + "nested/package.json"
	contents := map[string]string{manifest: config, nested: "{}"}
	for _, file := range files {
		contents[file] = preview
	}
	contents[files[1]] = "export default () => <div>Invoice</div>"
	contents[files[3]] = "export function Helper(){return <span/>}"
	contents[files[4]] = "export default function util(){return 'ok'}"
	inventory := append([]string{manifest, nested}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, files[:2], files[2:])
	for _, disabled := range []string{
		strings.Replace(config, "react-email", "other", 1),
		strings.Replace(config, script, "echo "+script, 1),
		strings.Replace(config, script, "email dev --dir $FOLDER", 1),
		strings.Replace(config, script, "email dev --dir ./other", 1),
	} {
		contents[manifest] = disabled
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
}

func TestReactEmailPreviewKeepsUnusedNamedExports(t *testing.T) {
	const file = "emails/Receipt.tsx"
	const source = "export default function Receipt(){return <div/>} export const unused = 1"
	project := vfstest.FromMap(map[string]string{
		"/project/package.json": `{"dependencies":{"react-email":"6"},"scripts":{"preview":"email dev --dir ./emails"}}`,
		"/project/" + file:      source,
	}, true)
	files := []string{file}
	entries := createEntryPoints(entryPointInput{fileSystem: project, root: "/project", inventory: []string{"package.json", file}, sourceFiles: files})
	usage := collectModuleUsage(createSourceFile("/project/"+file, source), file, model.ModuleResolver{})
	findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
		Files: files, Usages: []model.ModuleUsage{usage}, IsEntryPoint: entries.IsEntryPoint,
		IsToolingFile: entries.IsToolingFile, FrameworkExports: entries.FrameworkExports,
	})
	if len(findings) != 1 || findings[0].String("exportName") != "unused" {
		t.Errorf("expected only the unused named export, got %v", findings)
	}
}

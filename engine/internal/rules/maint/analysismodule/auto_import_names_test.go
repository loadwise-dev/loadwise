package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func autoImportReason(ruleID, file, exportName string, texts map[string]string) string {
	onDisk := map[string]string{"/repo/" + file: "export {}"}
	inventory := []string{file}
	for name, text := range texts {
		onDisk["/repo/"+name] = text
		inventory = append(inventory, name)
	}
	finding := rule.NewFinding(file, 1, 1, ruleID, "message")
	finding.Set("exportName", exportName)
	explainAutoImportedNames(scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true)}, inventory, []*rule.Finding{finding})
	return finding.String("contextualReason")
}

func TestNamesListedForAutoImport(t *testing.T) {
	unreadAlias := map[string]string{"web/vite.config.ts": `import AutoImport from "unplugin-auto-import/vite"
const r = (path: string) => path
export default { resolve: { alias: { "~/": ` + "`${r('src')}/`" + ` } }, plugins: [AutoImport({ imports: ["vue", { "~/common/dollar": ["$", ["default", "dom"]] }] })] }`}
	readAlias := map[string]string{"vite.config.ts": `import Unimport from "unimport/unplugin"
import path from "path"
export default { resolve: { alias: { "#lib": path.resolve(__dirname, "code/lib") } }, plugins: [Unimport.vite({ imports: [{ name: "useThing", from: "#lib/things" }, { from: "#lib/more", imports: ["*"] }] })] }`}
	required := map[string]string{
		"webpack.config.js": `const shared = require("./build/plugins")`,
		"webpack.base.js":   `const list = [{ "@/tools": ["pick"] }]; module.exports = { plugins: [require("unplugin-auto-import/webpack")({ imports: list })] }`,
	}
	otherPlugin := map[string]string{"vite.config.ts": `import Other from "other-plugin"
import "unplugin-auto-import/vite"
export default { plugins: [Other({ imports: [{ "@/tools": ["pick"] }] })] }`}
	for _, testCase := range []struct {
		rule, file, name string
		texts            map[string]string
		hidden           bool
	}{
		{"unused-export", "web/src/common/dollar.ts", "$", unreadAlias, true},
		{"unused-export", "web/src/common/dollar.ts", "default", unreadAlias, true},
		{"unreferenced-file", "web/src/common/dollar.ts", "", unreadAlias, true},
		{"unused-export", "web/src/common/dollar.ts", "other", unreadAlias, false},
		{"unused-export", "web/src/common/dollars.ts", "$", unreadAlias, false},
		{"unused-export", "admin/src/common/dollar.ts", "$", unreadAlias, false},
		{"unused-export", "code/lib/things.ts", "useThing", readAlias, true},
		{"unused-export", "code/lib/more/index.ts", "any", readAlias, true},
		{"unused-export", "old/lib/things.ts", "useThing", readAlias, false},
		{"unused-export", "src/tools.ts", "pick", required, true},
		{"unused-export", "src/tools.ts", "pick", otherPlugin, false},
	} {
		reason := autoImportReason(testCase.rule, testCase.file, testCase.name, testCase.texts)
		if hidden := strings.Contains(reason, "auto-import plugin"); hidden != testCase.hidden {
			t.Errorf("%s %s %q: reason = %q", testCase.rule, testCase.file, testCase.name, reason)
		}
	}
	if reason := autoImportReason("unused-export", "src/tools.ts", "pick", required); !strings.HasPrefix(reason, "webpack.base.js ") {
		t.Errorf("the reason names the file that holds the list: %q", reason)
	}
}

func TestAutoImportListsThatDoNotNameTheModule(t *testing.T) {
	config := func(list string) string {
		return `import AutoImport from "unplugin-auto-import/vite"
export default { resolve: { alias: [{ find: "@", replacement: root("app") }] }, plugins: [AutoImport({ imports: [` + list + `] })] }`
	}
	for _, testCase := range []struct {
		label, rule, file, list, sibling string
		hidden                           bool
	}{
		{"the only module of that path", "unreferenced-file", "app/tools.ts", `{ "@/tools": ["pick"] }`, "app/other.ts", true},
		{"a second module of that path", "unreferenced-file", "legacy/tools.ts", `{ "@/tools": ["pick"] }`, "app/tools.ts", false},
		{"a style sheet of that path", "unused-export", "app/tools.ts", `{ "@/tools": ["pick"] }`, "app/tools.scss", true},
		{"no names", "unreferenced-file", "app/tools.ts", `{ "@/tools": [] }`, "app/other.ts", false},
		{"a dotted name", "unused-export", "app/user.service.ts", `{ "@/user.service": ["pick"] }`, "app/user.ts", true},
		{"the sibling of a dotted name", "unused-export", "app/user.ts", `{ "@/user.service": ["pick"] }`, "app/user.service.ts", false},
		{"an explicit extension", "unused-export", "app/tools.ts", `{ "@/tools.ts": ["pick"] }`, "app/other.ts", true},
		{"a package", "unused-export", "app/tools.ts", `{ "tools": ["pick"] }`, "app/other.ts", false},
		{"a commented entry", "unused-export", "app/tools.ts", `/* { "@/tools": ["pick"] } */`, "app/other.ts", false},
	} {
		texts := map[string]string{"vite.config.ts": config(testCase.list), testCase.sibling: "export {}"}
		if reason := autoImportReason(testCase.rule, testCase.file, "pick", texts); (reason != "") != testCase.hidden {
			t.Errorf("%s: reason = %q", testCase.label, reason)
		}
	}
}

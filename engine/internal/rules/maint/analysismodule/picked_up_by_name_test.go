package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// unusedReasons returns the reason each unused file gets in a project with these texts.
func unusedReasons(texts map[string]string, unused ...string) map[string]string {
	onDisk := map[string]string{}
	var inventory []string
	for name, text := range texts {
		onDisk["/repo/"+name] = text
		inventory = append(inventory, name)
	}
	var findings []*rule.Finding
	for _, file := range unused {
		findings = append(findings, rule.NewFinding(file, 1, 1, "unreferenced-file", "message"))
	}
	project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true)}
	explainImplicitUse(project, inventory, findings)
	explainLoadedByPlace(project, inventory, findings)
	reasons := map[string]string{}
	for _, finding := range findings {
		reasons[finding.File()] = finding.String("contextualReason")
	}
	return reasons
}

func expectReasons(t *testing.T, texts map[string]string, want map[string]string) {
	t.Helper()
	var unused []string
	for file := range want {
		unused = append(unused, file)
		if _, written := texts[file]; !written {
			texts[file] = "export {}"
		}
	}
	for file, got := range unusedReasons(texts, unused...) {
		if got != want[file] {
			t.Errorf("%s: reason = %q", file, got)
		}
	}
}

func TestLocaleBundleFolders(t *testing.T) {
	expectReasons(t, map[string]string{"words/en.js": ""}, map[string]string{
		"words/fr.js": localeBundleReason, "words/de_AT.js": localeBundleReason, "words/pt-BR.js": localeBundleReason,
		"words/zh_Hant.js": localeBundleReason, "words/es_419.js": localeBundleReason,
		"words/helpers.js": "", "few/db.js": "", "few/ui.js": "",
	})
	used := map[string]string{}
	for _, file := range []string{"lang/aa.js", "lang/bb.js", "lang/cc.js"} {
		used[file] = ""
	}
	expectReasons(t, used, map[string]string{"lang/dd.js": "", "lang/ee.js": "", "lang/ff.js": "", "lang/gg.js": "", "lang/hh.js": ""})
}

func TestTestsNamedForARunner(t *testing.T) {
	suite := "import assert from 'assert'\n\ndescribe('cart', () => {})\n"
	expectReasons(t, map[string]string{
		"server/cart.tests.js": suite, "server/cart-tests.ts": "Tinytest.add('cart', () => {})\n", "server/cart.app-tests.js": suite,
		"lists/rows.tests.js": "export const list = describeAll(rows)\n",
	}, map[string]string{
		"server/cart.tests.js": namedTestReason, "server/cart-tests.ts": namedTestReason, "server/cart.app-tests.js": namedTestReason,
		"lists/rows.tests.js": "",
	})
}

func TestPatternsOfTestRunners(t *testing.T) {
	expectReasons(t, map[string]string{
		"kit/package.json": `{"scripts":{"types":"tsc -b && check-dts src/**/*","lint":"eslint 'lib/**/*.ts'","quick":"cross-env CI=1 ava './checks/*.js'"}}`,
	}, map[string]string{
		"kit/src/deep/list.types.ts": runnerGlobReason, "kit/src/deep/list.ts": "", "kit/lib/list.types.ts": "",
		"kit/checks/cart.js": "", "kit/checks/cart.smoke.js": runnerGlobReason, "src/list.types.ts": "",
	})
}

func TestConfigNamedByAScriptOutsideTheInventory(t *testing.T) {
	onDisk := map[string]string{
		"/repo/package.json":        `{"scripts":{"pack":"webpack --config build/web.config.js","up":"run -c=../outside.json"}}`,
		"/repo/build/web.config.js": "module.exports = { entry: { app: './views/start.js' } }",
		"/repo/views/start.js":      "export {}",
		"/repo/views/forgotten.js":  "export {}",
	}
	findings := []*rule.Finding{
		rule.NewFinding("views/start.js", 1, 1, "unreferenced-file", "message"),
		rule.NewFinding("views/forgotten.js", 1, 1, "unreferenced-file", "message"),
	}
	project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true)}
	explainMentionedFiles(project, []string{"package.json", "views/start.js", "views/forgotten.js"}, findings, nil)
	if findings[0].String("contextualReason") == "" || findings[1].String("contextualReason") != "" {
		t.Errorf("reasons = %q, %q", findings[0].String("contextualReason"), findings[1].String("contextualReason"))
	}
}

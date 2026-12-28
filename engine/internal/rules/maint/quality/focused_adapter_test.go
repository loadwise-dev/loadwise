package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFocusedRunnerAdapter(t *testing.T) {
	const only = "scenario.only = (name, run) => test.only('scenario: ' + name, () => invoke(run));\n"
	const skip = "scenario.skip = (name, run) => test.skip('scenario: ' + name, () => invoke(run));\n"
	const delegate = "run.only = (...args) => test.only(...args); run.skip = (...args) => test.skip(...args);\n"
	files := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	for _, testCase := range []struct {
		source string
		want   int
	}{
		{only + skip + "module.exports = { scenario };", 0},
		{"function scenario(name, fn) { test(name, fn); }\n" + only + skip + "module.exports = { scenario };", 0},
		{"listen(scenario => scenario.title);\n" + only + skip + "module.exports = { scenario };", 0},
		{delegate + "const alias = run; alias.only('focused', fn);", 1},
		{delegate + "const {only} = run; only('focused', fn);", 1},
		{delegate + "const {only: focus} = run; focus('focused', fn);", 1},
		{delegate + "register(run);", 1},
		{delegate + "const methods = {run}; methods.run.only('focused', fn);", 1},
		{delegate + "module.exports = {run}; module.exports.run.only('focused', fn);", 1},
		{delegate + "const alias = run; alias.only('focused', fn); module.exports = {run};", 1},
		{delegate + "run[mode]('focused', fn);", 1},
		{delegate + "(run).only('focused', fn);", 1},
		{skip + only + "test.only('focused', run);", 1},
		{only + skip + "scenario.only('focused', run);", 1},
		{only + skip + "const focus = scenario['only']; focus('focused', run);", 1},
		{only, 1},
		{"const check = (title) => it(title, run);\ncheck.only = function (title) { it.only(title, run); };\ncheck('adds');", 0},
		{"const check = (title) => it(title, run);\ncheck.only = function (title) { it.only(title, run); };\ncheck.only('adds');", 1},
		{"export const check = (title) => it(title, run);\ncheck.only = function (title) { it.only(title, run); };", 1},
		{only + "other.skip = (name, run) => test.skip(name, run);", 1},
		{only + "scenario.skip = (name, run) => it.skip(name, run);", 1},
		{only + "scenario.skip = (name, run) => test(name, run);", 1},
		{"scenario.only = (name, run) => setup(test.only(name, run));\n" + skip, 1},
		{"scenario = (name, run) => test.only(name, run);\n" + skip, 1},
		{"scenario.only = test.only('focused', run);\n" + skip, 1},
	} {
		source := parseTypeScript(testCase.source, "/project/test/helpers.ts")
		findings := CheckTypeSafetyHygiene(files, source, "test/helpers.ts")
		if len(findings) != testCase.want || len(findings) > 0 && findings[0].RuleID() != "focused-test-committed" {
			t.Errorf("%s: got %v, want %d focused tests", testCase.source, findings, testCase.want)
		}
	}
}

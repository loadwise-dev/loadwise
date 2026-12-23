package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestReactTestFlagSuppression(t *testing.T) {
	const setup = "tests/setup/jest.setup.ts"
	const note = "// Avoid React act() warnings in this test runner.\n"
	const directive = "// @ts-ignore\n"
	const flag = "globalThis.IS_REACT_ACT_ENVIRONMENT = true;"
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	for _, scenario := range []struct {
		file, source string
		contextual   bool
	}{
		{setup, note + directive + flag, true},
		{"src/app.ts", note + directive + flag, false},
		{setup, note + "\n" + directive + flag, false},
		{setup, note + directive + "globalThis.OTHER = true;", false},
		{setup, note + directive + "const example = '" + flag + "';", false},
		{setup, "// TODO\n" + directive + flag, false},
		{setup, note + "// @ts-nocheck\n" + flag, false},
	} {
		source := parseTypeScript(scenario.source, "/project/"+scenario.file)
		got := checkSuppressionReasons(files, source, scenario.file)
		if len(got) != 1 || (got[0].String("contextualReason") != "") != scenario.contextual {
			t.Errorf("%s: %s got %d, want one with contextual=%t", scenario.file, scenario.source, len(got), scenario.contextual)
		}
	}
}

func TestExpectedErrorDescribedAboveTestCall(t *testing.T) {
	const testFile = "src/create.test.ts"
	const reason = "// Errors when creating a shape with unknown props\n"
	const invalidProperty = "// @ts-expect-error\nextra: true,\n"
	const call = "create({\nkind: 'box',\nprops: {\n" + invalidProperty + "},\n});"
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	for _, scenario := range []struct {
		file, source string
		report       bool
	}{
		{testFile, reason + call, false},
		{testFile, reason + "// @ts-expect-error\ncreate({extra: true});", false},
		{testFile, "// Errors when creating a shape\n// with unknown props\n" + call, false},
		{testFile, "// Fails with the wrong generic\ncreate<Box>({\n" + invalidProperty + "});", false},
		{testFile, "// Create another shape\n" + call, true},
		{testFile, "// TODO: fix later\n" + call, true},
		{testFile, "// Error on network failure\n" + call, true},
		{testFile, reason + "\n" + call, true},
		{testFile, reason + "// TODO: fix later\n" + call, true},
		{testFile, reason + "create({});\n" + call, true},
		{testFile, reason + "create({});\n// @ts-expect-error\ncreate({extra:true});", true},
		{testFile, reason + "// @ts-expect-error missing field\n// @ts-expect-error\ncreate({other:1});", true},
		{testFile, "setup(); " + reason + call, true},
		{testFile, reason + "run(() => {\n" + call + "\n});", true},
		{testFile, reason + "create({\n// @ts-ignore\nextra: true,\n});", true},
		{"src/create.ts", reason + call, true},
	} {
		source := parseTypeScript(scenario.source, "/project/"+scenario.file)
		got := checkSuppressionReasons(files, source, scenario.file)
		if (len(got) != 0) != scenario.report {
			t.Errorf("%s: %s\nreported %d, want report %t", scenario.file, scenario.source, len(got), scenario.report)
		}
	}
}

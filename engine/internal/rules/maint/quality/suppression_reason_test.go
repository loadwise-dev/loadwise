package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestExpectedErrorsInDocumentedTypeCases(t *testing.T) {
	const fixture = "typetest/example/src/index.ts"
	const reason = "// This tests when undefined is a possible value of a Result.\n"
	const declaration = "const item = api.Result<{ name: string }>(\n  'item',\n);\n"
	const directive = "// @ts-expect-error\n"
	const write = "item.value.name = 'example';\n"
	const another = "const other = api.Result<{ name: string }>('other', {});\n" + directive + "other.value.name = 'example';\n"
	const first = reason + declaration + directive + write
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	for _, scenario := range []struct {
		file, source string
		count        int
	}{
		{fixture, first + another, 0},
		{"type-tests/example.ts", first, 0},
		{"type-tests/fetch.ts", "// Fetch may yield an undefined payload\nconst result = Fetch<Record<string, string>>();\n" + directive + "result.payload.id = '1';", 0},
		{"src/index.ts", first, 1},
		{fixture, declaration + directive + write, 1},
		{fixture, "// TODO: Result value undefined\n" + declaration + directive + write, 1},
		{fixture, "// Result payload can be undefined\n" + declaration + directive + write, 1},
		{fixture, "// Snapshot value can be undefined\n" + declaration + directive + write, 1},
		{fixture, reason + "const item = api.Result();\n" + directive + write, 1},
		{fixture, reason + declaration + "// unrelated @ts-expect-error\n" + write + another, 1},
		{fixture, "// Test Result initialization\n" + declaration + directive + write, 1},
		{fixture, "// Test when Snapshot can be undefined\n" + declaration + directive + write, 1},
		{fixture, reason + declaration + "// @ts-ignore\n" + write, 1},
		{fixture, reason + declaration + directive + "unrelated.value.name = 'example';", 1},
		{fixture, reason + declaration + directive + "item.value = 1;", 1},
		{fixture, first + "\n" + another, 1},
		{fixture, first + "setup();\n" + another, 1},
		{fixture, first + "const other = api.Other<string>();\n" + directive + "other.value.name = 1;", 1},
	} {
		source := parseTypeScript(scenario.source, "/project/"+scenario.file)
		if got := checkSuppressionReasons(files, source, scenario.file); len(got) != scenario.count {
			t.Errorf("%s: %s\nreported %d, want %d", scenario.file, scenario.source, len(got), scenario.count)
		}
	}
}

func TestRequiredFieldRejectionExplainsMissingInput(t *testing.T) {
	const file = "client.test.ts"
	const start = "await expect(client.create(schema,\n// @ts-expect-error\n"
	const input = "{ name: 'item' }, { validate: true }))"
	const rejection = ".rejects.toSatisfy((err) => { expect(err.message).toMatch('Missing required key \"id\"'); return true; });"
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	for _, scenario := range []struct {
		file, source string
		report       bool
	}{
		{file, start + input + rejection, false},
		{file, start + input + ".rejects.toThrow('Missing required field \"id\"')", false},
		{file, start + input + ".rejects.toThrow('Request failed')", true},
		{file, start + input + ".rejects.toThrow('Not missing required key \"id\"')", true},
		{file, start + input + ".rejects.toSatisfy(err => { expect(other.message).toMatch('Missing required key \"id\"'); return true; })", true},
		{file, start + input + ".rejects.toSatisfy(err => { expect(err.name).toMatch('Missing required key \"id\"'); return true; })", true},
		{file, start + input + ".rejects.toSatisfy(err => { expect(err.message).not.toMatch('Missing required key \"id\"'); return true; })", true},
		{file, start + "\n" + input + rejection, true},
		{file, start + "{ [field]: 1 }))" + rejection, true},
		{file, start + "{ ...{id: 1} }))" + rejection, true},
		{file, "await expect(client.create(schema,\n// @ts-ignore\n" + input + rejection, true},
		{file, start + input + ".resolves.toBeTruthy(); expect(other())" + rejection, true},
		{file, start + "{ id: 1 }))" + rejection, true},
		{file, start + "{ ...options }))" + rejection, true},
		{file, start + "options))" + rejection, true},
		{"client.ts", start + input + rejection, true},
	} {
		source := parseTypeScript(scenario.source, "/project/"+scenario.file)
		if got := checkSuppressionReasons(files, source, scenario.file); (len(got) != 0) != scenario.report {
			t.Errorf("%s: %s\nreported %d, want report %t", scenario.file, scenario.source, len(got), scenario.report)
		}
	}
}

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

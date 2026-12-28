package quality

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// onlyReason returns the contextual reason of the one finding of the rule; "" means that it is visible.
func onlyReason(t *testing.T, name, file, source, ruleID string, project map[string]string) string {
	t.Helper()
	files := map[string]string{"/repo/.git/HEAD": "", "/repo/package.json": "{}"}
	for path, contents := range project {
		files["/repo/"+path] = contents
	}
	path := "/repo/" + file
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: tspath.Path(path)}, source, core.ScriptKindTSX)
	reasons := []string{}
	for _, finding := range CheckTypeSafetyHygiene(vfstest.FromMap(files, true), parsed, file) {
		if finding.RuleID() == ruleID {
			reasons = append(reasons, finding.String("contextualReason"))
		}
	}
	if len(reasons) != 1 {
		t.Fatalf("%s: got %d findings of %s, want 1", name, len(reasons), ruleID)
	}
	return reasons[0]
}

// A nested package makes its own files look like production code.
var nestedPackages = map[string]string{"test/apps/shop/package.json": "{}", "libs/test/runner/package.json": "{}",
	"libs/render/package.json": `{"name":"render","peerDependencies":{"vitest":"4"}}`,
	"libs/kit/package.json":    `{"private":true,"peerDependencies":{"vitest":"4"}}`,
}

func TestCastsInTestSupportAreContextual(t *testing.T) {
	const cast = "export const api = { get: load } as unknown as Api;"
	for _, sample := range []struct{ name, file, source, want string }{
		{"story", "src/Card.stories.tsx", cast, storyReason},
		{"package in a test folder", "test/apps/shop/src/api.ts", cast, testFolderReason},
		{"test folder below the root", "libs/test/runner/src/api.ts", cast, ""},
		{"runner import", "src/renderer.ts", "import { vi } from 'vitest';\n" + cast, testLibraryReason},
		{"testing library", "src/renderer.tsx", "import { render } from '@testing-library/react';\n" + cast, testLibraryReason},
		{"published test library", "libs/render/src/api.ts", "import { vi } from 'vitest';\n" + cast, ""},
		{"private test kit", "libs/kit/src/api.ts", "import { vi } from 'vitest';\n" + cast, testLibraryReason},
		{"global mock", "src/apiHelpers.ts", "export const api = { get: jest.fn() } as unknown as Api;", testDoubleReason},
		{"test in the name only", "src/LoadTestUtils.ts", cast, ""},
		{"type import", "src/renderer.ts", "import type { Mock } from 'vitest';\n" + cast, ""},
		{"runner configuration", "src/plugin.ts", "import { defineConfig } from 'vitest/config';\n" + cast, ""},
		{"mock in another statement", "src/api.ts", "export const stub = () => vi.fn();\n" + cast, ""},
		{"runner probe", "src/api.ts", "export const api = (typeof jest === 'undefined' ? real : jest.fn()) as unknown as Api;", ""},
		{"own vi", "src/api.ts", "const vi = editor();\nexport const api = vi.fn() as unknown as Api;", ""},
	} {
		if got := onlyReason(t, sample.name, sample.file, sample.source, "double-type-assertion", nestedPackages); got != sample.want {
			t.Errorf("%s: reason = %q, want %q", sample.name, got, sample.want)
		}
	}
}

func TestExplainedCastsAreContextual(t *testing.T) {
	const imports = "import driver, { type RowReader } from 'row-driver';\nimport { SharedRow } from '@acme/rows';\nimport { get } from 'getter';\nimport { Readable } from 'node:stream';\n"
	const cast = "const row = value as unknown as Row;"
	project := map[string]string{"package.json": `{"dependencies":{"row-driver":"^2.0.0","getter":"1.0.0","@acme/rows":"workspace:*"}}`}
	for _, sample := range []struct {
		name, source string
		explained    bool
	}{
		{"package above", "// The typings of row-driver are wrong: it returns a plain row.\n" + cast, true},
		{"imported type", "// The declared type of RowReader differs from what it returns at runtime.\n" + cast, true},
		{"built-in module", "// `Readable.fromWeb` declares another stream class, so TypeScript rejects ours without a cast.\n" + cast, true},
		{"declarations of a package", "// Cast because @types/node does not list the hidden column yet.\n" + cast, true},
		{"lint directive in between", "// The typings of row-driver lack the hidden column of rows.\n// eslint-disable-next-line no-restricted-syntax\n" + cast, true},
		{"above an argument", "save(\n  // the generics of row-driver can't be extended with our rows\n  value as unknown as Row,\n  id,\n);", true},
		{"trailing", cast + " // cast because row-driver is generated without types for columns", true},
		{"above a one-statement function", "/** The return type of row-driver does not know our columns. */\nfunction toRow(value: Draft) {\n  return value as unknown as Row;\n}", true},
		{"task that names the defect", "// TODO: the typings of row-driver are wrong, remove the cast after an upgrade.\n" + cast, true},
		{"own types", "// The declared type of the row is wrong, because the column was renamed.\n" + cast, false},
		{"compiler limit", "// Type assertion because TS narrowing only works when the check is done inline\n" + cast, false},
		{"type of a workspace package", "// The declared types are wrong, SharedRow does not list the hidden column.\n" + cast, false},
		{"word that is also an import", "// The cast is here because we get the wrong type from our own cache.\n" + cast, false},
		{"file name", "// See rows.ts of row-driver: without it the table can't resolve the older columns.\n" + cast, false},
		{"required", "// The type cast to the row of row-driver is required here.\n" + cast, false},
		{"suppression", "// @ts-ignore the typings of row-driver are not available during the build\n" + cast, false},
		{"behaviour only", "// Ask row-driver again because the cached row is stale by now.\n" + cast, false},
		{"task", "// TODO: remove this type cast and customize row-driver with a timeout.\n" + cast, false},
		{"above another statement", "// The typings of row-driver are wrong: it returns a plain row.\nconst value = read();\n" + cast, false},
		{"above a longer function", "/** The typings of row-driver are wrong for old rows. */\nfunction toRow(value: Draft) {\n  check(value);\n  return value as unknown as Row;\n}", false},
	} {
		got := onlyReason(t, sample.name, "src/rows.ts", imports+sample.source, "double-type-assertion", project)
		if (got == explainedCastReason) != sample.explained {
			t.Errorf("%s: reason = %q, want explained = %v", sample.name, got, sample.explained)
		}
	}
}

// manifestReads counts how often a package.json is read.
type manifestReads struct {
	vfs.FS
	count int
}

func (files *manifestReads) ReadFile(path string) (string, bool) {
	if tspath.GetBaseFileName(path) == "package.json" {
		files.count++
	}
	return files.FS.ReadFile(path)
}

func TestManifestsAreReadOnceForAllCastsOfAFile(t *testing.T) {
	const cast = "// The typings of row-driver are wrong: it returns a plain row.\nexport const row# = value as unknown as Row;\n"
	source := "import driver from 'row-driver';\n" + strings.ReplaceAll(cast, "#", "1") + strings.ReplaceAll(cast, "#", "2")
	files := &manifestReads{FS: vfstest.FromMap(map[string]string{"/repo/.git/HEAD": "", "/repo/package.json": `{"dependencies":{"row-driver":"2"}}`}, true)}
	findings := CheckTypeSafetyHygiene(files, parseTypeScript(source, "/repo/src/rows.ts"), "src/rows.ts")
	if len(findings) != 2 || findings[1].String("contextualReason") != explainedCastReason || files.count != 1 {
		t.Errorf("%d findings and %d reads, want 2 explained casts and 1 read", len(findings), files.count)
	}
}

func TestNegativeTypeCasesAreContextual(t *testing.T) {
	for _, sample := range []struct {
		name, file, source string
		negative           bool
	}{
		{"type assertion", "src/helpers.test.ts", "// @ts-expect-error\nexpectType<Encoding>('text/plain');", true},
		{"chained type assertion", "src/helpers.test.ts", "// @ts-expect-error\nexpectTypeOf(read()).toEqualTypeOf<string>();", true},
		{"invalid argument", "src/log.test.ts", "log(\n  // @ts-expect-error\n  invalidParams,\n  request,\n);", false},
		{"assertion about a value", "src/log.test.ts", "// @ts-expect-error\nexpect(log(user)).toBe(1);", false},
		{"ignore", "src/helpers.test.ts", "// @ts-ignore\nexpectType<Encoding>('text/plain');", false},
		{"production", "src/log.ts", "// @ts-expect-error\nexpectType<Encoding>('text/plain');", false},
	} {
		got := onlyReason(t, sample.name, sample.file, sample.source, "ts-suppression-without-reason", nil)
		if (got == negativeTypeCaseReason) != sample.negative {
			t.Errorf("%s: reason = %q, want negative = %v", sample.name, got, sample.negative)
		}
	}
}

func TestEmptyObjectTypeArguments(t *testing.T) {
	expectHygieneLines(t, "unsafe-wide-type", map[string][]int{
		"export let client: ReturnType<typeof createClient<{}, {}, 3>>;":   {},
		"export let client: import('redis').Client<{}>;":                   {},
		"export let client: { options: {} };":                              {1},
		"export type Handler<Callback = Function> = { notify: Callback };": {1},
	})
}

func TestCompilerErrorsAreReasons(t *testing.T) {
	const call = "// eslint-disable-next-line\n// @ts-ignore\nrequest(params);"
	expectHygieneLines(t, "ts-suppression-without-reason", map[string][]int{
		"// we have to ignore ts errors because the client is a disjoint union\n" + call: {},
		"// TS incorrectly infers the params here\n" + call:                              {},
		"// TODO: fix TS errors\n" + call:                                                {3},
		"/* ignore ts error */\n" + call:                                                 {3},
		"// we have to send the params again\n" + call:                                   {3},
	})
}

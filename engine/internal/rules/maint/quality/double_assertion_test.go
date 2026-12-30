package quality

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func hygieneLines(t *testing.T, source string, ruleID string) []int {
	t.Helper()
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	lines := []int{}
	for _, finding := range CheckTypeSafetyHygiene(files, parseTypeScript(source, "/project/src/casts.ts"), "src/casts.ts") {
		if finding.RuleID() == ruleID {
			lines = append(lines, finding.Line())
		}
	}
	return lines
}

func expectHygieneLines(t *testing.T, ruleID string, cases map[string][]int) {
	t.Helper()
	for source, want := range cases {
		if got := hygieneLines(t, source, ruleID); !slices.Equal(got, want) {
			t.Errorf("%s\ngot lines %v, want %v", source, got, want)
		}
	}
}

func TestDoubleAssertionsThroughParenthesizedTypes(test *testing.T) {
	expectHygieneLines(test, "double-type-assertion", map[string][]int{
		"const row = value as (unknown) as Row;":          {1},
		"const row = (value as ((any))) as Row;":          {1},
		"const row = <Row><(unknown)>value;":              {1},
		"const row = value as (Base) as Row;":             {},
		"const row = value as (unknown);":                 {},
		"const row = globalThis as (unknown) as Context;": {},
	})
}

func TestDoubleAssertionsInEndToEndTestSetupAreSkipped(t *testing.T) {
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	const source = "const database = connection as unknown as Database;"
	for file, want := range map[string]int{
		"backend/src/setup/database.ts": 1, "backend/e2e-testing/setup/database.ts": 1, "backend/e2e-test/setup/database.ts": 0,
	} {
		if got := len(CheckTypeSafetyHygiene(files, parseTypeScript(source, "/project/"+file), file)); got != want {
			t.Errorf("%s: %d findings, want %d", file, got, want)
		}
	}
}

func TestCastsOfTheGlobalObjectAreAccepted(t *testing.T) {
	expectHygieneLines(t, "double-type-assertion", map[string][]int{
		"const cache = globalThis as unknown as { prisma?: Client };":                                             {},
		"const tracker = ((window) as any as { umami: Tracker }).umami;":                                          {},
		"declare const self: Worker;\nconst worker = self as unknown as { __WB_MANIFEST: string[] };":             {},
		"(window => {\n (window as unknown as { umami: Tracker }).umami = tracker;\n})(window as TrackerWindow);": {},
		"(window => {\n (window as unknown as { umami: Tracker }).umami = tracker;\n})(frame);":                   {2},
		"const settings = window.config as unknown as Settings;":                                                  {1},
		"function owner(self: Row) {\n return self as unknown as User;\n}":                                        {2},
		"import { global } from './globals';\nconst user = global as unknown as User;":                            {2},
	})
}

func TestPrismaJsonWritesAreAccepted(t *testing.T) {
	const header = "import { Prisma } from '@prisma/client';\n"
	expectHygieneLines(t, "double-type-assertion", map[string][]int{
		header + "const data = payload as unknown as Prisma.InputJsonValue;":                                    {},
		"import type { Prisma } from '@acme/database';\nconst data = list as unknown as Prisma.InputJsonArray;": {},
		header + "const settings = row.data as unknown as Settings;":                                            {2},
		header + "const user = form as unknown as Prisma.UserCreateInput;":                                      {2},
		"const data = payload as unknown as Prisma.InputJsonValue;":                                             {1},
		header + "function save(start?: Date) {\n return start as unknown as Prisma.InputJsonObject;\n}":        {3},
		header + "const end = new Date() as unknown as Prisma.InputJsonValue;":                                  {2},
	})
}

package sharedmisc

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// uncachedTestPathKind is classifyTestPath without any memo, with every pattern tested in its original order.
func uncachedTestPathKind(file string) TestPathKind {
	normalized := normalizeSlashes(file)
	directoryKind := testDirectoryKind(normalized[:strings.LastIndexByte(normalized, '/')+1])
	if directoryKind == TestPathFixture || directoryKind == TestPathHelper {
		return directoryKind
	}
	name := posixBaseName(normalized)
	if testHelperFilePattern.Test(name) {
		return TestPathHelper
	}
	if directoryKind == TestPathE2E || e2eFilePattern.Test(name) {
		return TestPathE2E
	}
	if testFilePattern.Test(name) {
		return TestPathTestFile
	}
	return directoryKind
}

var testPathTable = []string{
	"", "tests", "tests/", "src/item.ts", "src/item.spec.ts///",
	"tests/item.ts", "Tests/Item.TS", "TESTS/item.spec.TSX", "tests/item.cy.ts", "tests/test-helpers.ts",
	"tests/e2e/item.test.ts", "tests/e2e/jest.setup.ts", "tests/fixtures/jest.setup.ts", "tests/e2e/test-utils/item.ts",
	`C:\work\__TESTS__\item.ts`, `C:\work\__TESTS__\item.TEST.ts`, `C:/work\mixed/__fixtures__\a.ts`,
	`\\share\src\item.test.ts\child.ts`, "src/例/ tests /item.ts", "src/例//tests/item.ts",
	"packages/app/cypress/support/e2e.ts", "playwright.config.ts", "e2e/login.e2e-spec.ts", "src/__mocks__/fs.ts",
	"src/stories/Button.stories.tsx", "evals/score.ts", "my-test-utils/render.tsx", "sandbox/a.mjs",
	"integration-tests/a.cts", "type-tests/a.test-d.ts", "dtslint/index.d.ts", "src/vitest.workspace.setup.ts",
	"src/test_helpers.js", "src/a.int-spec.ts", "src/a.ie2e.ts", "app/e2e-tests/a.ts", "app/testing/a.ts",
}

func TestMemoizedTestPathKindMatchesUncached(t *testing.T) {
	directories := &rule.Memo[string, TestPathKind]{}
	for round := range 2 {
		for _, file := range testPathTable {
			want := uncachedTestPathKind(file)
			if got := TestPathKindOf(file); got != want {
				t.Errorf("round %d: TestPathKindOf(%q) = %q, want %q", round, file, got, want)
			}
			if got := classifyTestPath(file, directories); got != want {
				t.Errorf("round %d: scan-memo classification of %q = %q, want %q", round, file, got, want)
			}
		}
	}
}

func TestMemoizedTestPathKindIsSafeConcurrently(t *testing.T) {
	var workers sync.WaitGroup
	for worker := range 8 {
		workers.Go(func() {
			for index := range 200 {
				file := testPathTable[(index+worker)%len(testPathTable)]
				if got, want := TestPathKindOf(file), uncachedTestPathKind(file); got != want {
					t.Errorf("TestPathKindOf(%q) = %q, want %q", file, got, want)
					return
				}
			}
		})
	}
	workers.Wait()
}

func TestPatternMemoStopsStoringAtItsLimit(t *testing.T) {
	memo := &patternMemo{limit: 4}
	var workers sync.WaitGroup
	for worker := range 8 {
		workers.Go(func() {
			for index := range 50 {
				key := fmt.Sprintf("dir%d/", (index*7+worker)%30)
				if got := memo.get(key, testDirectoryKind); got != testDirectoryKind(key) {
					t.Errorf("memo answered %q for %q", got, key)
				}
			}
		})
	}
	workers.Wait()
	stored := 0
	memo.values.Range(func(any, any) bool { stored++; return true })
	if stored > 4 || memo.stored.Load() != int64(stored) {
		t.Errorf("memo holds %d entries and counts %d, want at most 4 and equal", stored, memo.stored.Load())
	}
	if got := memo.get("tests/", testDirectoryKind); got != TestPathTestDirectory {
		t.Errorf("a full memo must still answer, got %q", got)
	}
}

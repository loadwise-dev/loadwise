package sharedmisc

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestCachedTestPathPriority(t *testing.T) {
	directories := &rule.Memo[string, TestPathKind]{}
	for _, example := range []struct {
		file string
		want TestPathKind
	}{
		{"tests/item.ts", TestPathTestDirectory},
		{"src/auth/token.servertest.ts", TestPathTestFile},
		{"src/table.clienttest.tsx", TestPathTestFile},
		{"src/__e2e__/utils/auth.ts", TestPathE2E},
		{"src/mcp.gatewaye2e.ts", TestPathE2E},
		{"src/routes/deployments.latest.ts", TestPathNone},
		{"src/openapi.apispec.ts", TestPathNone},
		{"tests/item.spec.tsx", TestPathTestFile},
		{"tests/item.cy.ts", TestPathE2E},
		{"tests/test-helpers.ts", TestPathHelper},
		{"tests/e2e/item.test.ts", TestPathE2E},
		{"tests/e2e/jest.setup.ts", TestPathHelper},
		{"tests/fixtures/jest.setup.ts", TestPathFixture},
		{"tests/e2e/test-utils/item.ts", TestPathHelper},
		{`C:\work\__TESTS__\item.ts`, TestPathTestDirectory},
		{`C:\work\__TESTS__\item.TEST.ts`, TestPathTestFile},
		{`\\share\src\item.test.ts\child.ts`, TestPathNone},
		{"src/item.spec.ts///", TestPathTestFile},
		{"src/例/ tests /item.ts", TestPathNone},
		{"src/例//tests/item.ts", TestPathTestDirectory},
		{"tests", TestPathNone},
		{"tests/", TestPathTestDirectory},
		{"", TestPathNone},
	} {
		if got := classifyTestPath(example.file, directories); got != example.want {
			t.Errorf("cached classification of %q = %q, want %q", example.file, got, example.want)
		}
		if got := TestPathKindOf(example.file); got != example.want {
			t.Errorf("standalone classification of %q = %q, want %q", example.file, got, example.want)
		}
	}
}

func TestDirectoryPatternsShareOnlyScopedPaths(t *testing.T) {
	const source = "/repo/tests/nested/item.ts"
	scan := &rule.Scan{CurrentDirectory: "/repo"}
	workspace := newScanExecutionFiles(vfstest.FromMap(map[string]string{
		"/repo/package.json": "{}",
		source:               "",
	}, true), scan)
	nested := newScanExecutionFiles(vfstest.FromMap(map[string]string{
		"/repo/package.json":              "{}",
		"/repo/tests/nested/package.json": "{}",
		source:                            "",
	}, true), scan)
	if workspace.testDirectories == nil || workspace.testDirectories != nested.testDirectories {
		t.Fatal("expected one directory pattern cache for a scan")
	}
	if workspace.testPathKindInProject(source, nil) != TestPathTestDirectory ||
		nested.testPathKindInProject(source, nil) != TestPathNone {
		t.Fatal("each program must classify the path relative to its own manifest")
	}
	otherScan := newScanExecutionFiles(workspace.fileSystem, &rule.Scan{CurrentDirectory: "/repo"})
	if workspace.testDirectories == otherScan.testDirectories {
		t.Fatal("directory pattern cache must end with its scan")
	}
}

package sharedmisc_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPathKindsTellTestsSupportFilesAndProductionApart(t *testing.T) {
	for file, want := range map[string]sharedmisc.TestPathKind{
		"src/latest/a.ts": "", "src/contest/a.ts": "", "src/attest/a.ts": "", "src/latest-utils/a.ts": "",
		"src/retrieval/a.ts": "", "src/testing/a.ts": "", "a.stories.tsx": "", "src/playwright-browser-pool.ts": "",
		"spec/a.ts": "test-directory", "specs/a.ts": "test-directory", "src/__tests__/a.ts": "test-directory",
		`src\__tests__\a.ts`: "test-directory", "test/a.ts": "test-directory", "tests/a.ts": "test-directory",
		"integration-tests/a.ts": "test-directory", "test-d/foo.ts": "test-directory", "type-tests/foo.ts": "test-directory",
		"dtslint/foo.ts": "test-directory", "src/a.test.ts": "test-file", "src/a.test-d.ts": "test-file",
		"src/a.spec.ts": "test-file", "a.e2e-spec.ts": "e2e", "a.e2e-test.ts": "e2e", "a.cy.ts": "e2e",
		"cypress/component/a.tsx": "e2e", "e2e/a.ts": "e2e", "test-utils/a.ts": "helper", "medusa-test-utils/a.ts": "helper",
		"agent-evals/a.ts": "helper", "src/testSetup.ts": "helper", "jest.setup.ts": "helper",
		"playwright.config.ts": "helper", "playwright-ct.config.ts": "helper", "playwright.setup.ts": "helper",
		"e2e_tests/a.ts": "e2e", "e2e-tests/a.ts": "e2e", "e2e-test/a.ts": "",
		"test-project/a.ts": "test-directory", "scripts/hosting-tests/a.ts": "test-directory",
		"scripts/client-integration-tests/a.ts": "test-directory", "webframeworks-deploy-tests/a.ts": "test-directory",
		"types/tests.ts": "test-file", "src/features/lab-tests/a.ts": "", "src/ab-tests/a.ts": "", "src/tests.ts": "",
		"src/types/test.ts": "", "scripts/build.ts": "", "src/latest-project/a.ts": "",
		"fixtures/a.ts": "fixture", "test/__fixtures__/a.test.ts": "fixture", "src/__mocks__/a.ts": "fixture",
	} {
		if got := sharedmisc.TestPathKindOf(file); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
}

func projectFiles(files map[string]string) vfs.FS {
	mapped := map[string]string{}
	for name, content := range files {
		mapped["/repo/"+name] = content
	}
	return vfstest.FromMap(mapped, true)
}

func TestPathKindsStayInsideTheOwningProject(t *testing.T) {
	quality := map[string]string{
		"package.json":        `{"private":true}`,
		"pnpm-workspace.yaml": "packages:\n  - packages/quality/**\n  - '!packages/quality/testing/local'\n",
		"packages/quality/environments/containers/package.json":      `{"name":"containers"}`,
		"packages/quality/testing/package.json":                      `{"name":"intermediate-package"}`,
		"packages/quality/testing/runner/src/nested/tsconfig.json":   "{}",
		"packages/quality/testing/runner/package.json":               `{"name":"runner"}`,
		"packages/quality/testing/local/package.json":                `{"name":"local"}`,
		"packages/quality/environments/external/package.json":        `{"name":"external"}`,
		"packages/quality/environments/external/.git":                "gitdir: elsewhere\n",
		"packages/quality/environments/external/nested/package.json": `{"name":"nested"}`,
		"packages/quality/production/containers/package.json":        `{"name":"app-containers"}`,
	}
	helpers := map[string]string{
		"package.json":                                      `{"workspaces":["packages/*"]}`,
		"packages/test-utils/package.json":                  `{"name":"test-utils"}`,
		"packages/test-utils/src/nested/tsconfig.json":      "{}",
		"local/test-utils/package.json":                     `{"name":"local-test-utils"}`,
		"local/test-utils/src/nested/tsconfig.json":         "{}",
		"quality/environments/package.json":                 `{"name":"production-environments"}`,
		"quality/environments/containers/package.json":      `{"name":"production-containers"}`,
		"tests/standalone/package.json":                     `{"private":true}`,
		"packages/service/package.json":                     `{"private":true}`,
		"packages/service/src/__tests__/case/tsconfig.json": "{}",
		"test/integration/tsconfig.json":                    "{}",
		"tests/integration/tsconfig.json":                   "{}",
		"spec/integration/tsconfig.json":                    "{}",
		"e2e/integration/tsconfig.json":                     "{}",
		"tests/unit/tsconfig.json":                          "{}",
		"sandbox/api/tsconfig.json":                         `{"include":["src"]}`,
	}
	for _, project := range []struct {
		files map[string]string
		kinds map[string]sharedmisc.TestPathKind
	}{
		{quality, map[string]sharedmisc.TestPathKind{
			"packages/quality/environments/containers/src/tracing.ts":     "helper",
			"packages/quality/testing/runner/src/run.ts":                  "helper",
			"packages/quality/testing/runner/src/nested/run.ts":           "helper",
			"packages/quality/testing/local/src/service.ts":               "",
			"packages/quality/environments/external/src/service.ts":       "",
			"packages/quality/environments/external/nested/src/server.ts": "",
			"packages/quality/production/containers/src/service.ts":       "",
		}},
		{helpers, map[string]sharedmisc.TestPathKind{
			"packages/test-utils/src/nested/worker.ts":       "helper",
			"local/test-utils/src/nested/worker.ts":          "",
			"quality/environments/src/server.ts":             "",
			"quality/environments/containers/src/server.ts":  "",
			"tests/standalone/src/server.ts":                 "",
			"tests/standalone/test/server.ts":                "test-directory",
			"packages/service/src/__tests__/case/fixture.ts": "test-directory",
			"test/integration/case.ts":                       "test-directory",
			"tests/integration/case.ts":                      "test-directory",
			"spec/integration/case.ts":                       "test-directory",
			"e2e/integration/case.ts":                        "e2e",
			"tests/unit/case.ts":                             "test-directory",
			"sandbox/api/src/server.ts":                      "",
		}},
	} {
		fileSystem := projectFiles(project.files)
		for file, want := range project.kinds {
			if got := sharedmisc.TestPathKindInProject(fileSystem, "/repo/"+file, nil); got != want {
				t.Errorf("%s: %q, want %q", file, got, want)
			}
		}
	}
}

func TestOnlySpecsOrCypressEvidenceMakesATestForSecurityRules(t *testing.T) {
	fileSystem := projectFiles(map[string]string{"package.json": `{"private":true}`, "sandbox/api/tsconfig.json": "{}"})
	for file, want := range map[string]bool{
		"src/specs/server.ts": false, "src/cypress/server.ts": false, "sandbox/api/src/server.ts": false,
		"src/specs/server.spec.ts": true, "src/cypress/server.cy.ts": true, "cypress/support/index.ts": true,
	} {
		if got := seccore.IsTestSource(fileSystem, "/repo", "/repo/"+file); got != want {
			t.Errorf("%s: %v", file, got)
		}
	}
}

// Every scan reads the workspace declaration again, so editing it changes what a file is.
func TestEachScanReadsTheWorkspaceDeclarationAgain(t *testing.T) {
	const folder = "packages/quality/environments/containers"
	const declared = "packages:\n  - packages/quality/**\n"
	for _, step := range []struct {
		declaration string
		want        sharedmisc.TestPathKind
	}{
		{declared, "helper"},
		{declared + "  - '!" + folder + "'\n", ""},
		{declared, "helper"},
	} {
		fileSystem := projectFiles(map[string]string{"pnpm-workspace.yaml": step.declaration, folder + "/package.json": "{}"})
		if got := sharedmisc.TestPathKindInProject(fileSystem, "/repo/"+folder+"/src/tracing.ts", nil); got != step.want {
			t.Errorf("%q: %q, want %q", step.declaration, got, step.want)
		}
	}
}

package analysismodule

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestNestProjectWithoutItsOwnRootInheritsTheConfiguredSourceFolder(t *testing.T) {
	assertEntryPoints(t, "/project", map[string]string{
		"nest-cli.json":          `{"sourceRoot":"app-src","projects":{"jobs":{"entryFile":"scheduler"}}}`,
		"app-src/scheduler.ts":   "export const jobs = 1;",
		"undefined/scheduler.ts": "export const unused = 1;",
	}, []string{"nest-cli.json", "app-src/scheduler.ts", "undefined/scheduler.ts"},
		[]string{"app-src/scheduler.ts", "undefined/scheduler.ts"},
		[]string{"app-src/scheduler.ts"}, []string{"undefined/scheduler.ts"})
}

func TestSiblingImportsFollowWorkspaceExclusionAndReinclusion(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/repo/package.json":                  `{"workspaces":["packages/*","!packages/app-*","packages/app-current"]}`,
		"/repo/packages/lib/package.json":     `{"name":"@local/lib"}`,
		"/repo/packages/lib/src/core.ts":      "export const active = 1; export const stale = 2;",
		"/repo/packages/app-current/index.ts": "import { active } from '@local/lib/core';",
		"/repo/packages/app-legacy/index.ts":  "import { stale } from '@local/lib/core';",
	}, true)
	entries := createEntryPoints(entryPointInput{fileSystem: files, root: "/repo/packages/lib", inventory: []string{"package.json", "src/core.ts"}, sourceFiles: []string{"src/core.ts"}})
	want := []model.ModuleImport{{To: "src/core.ts", Names: model.ImportedNames{Names: []string{"active"}}}}
	if !reflect.DeepEqual(entries.SiblingUsages, want) {
		t.Errorf("sibling usages = %+v", entries.SiblingUsages)
	}
}

func TestImageEntryPointsNeedALiteralNodeCommandAndATraceableFile(t *testing.T) {
	known := jskit.NewSet("ops/job.js")
	const dockerfile = "FROM node:22\nWORKDIR /app\nCOPY ops/job.js ./\n"
	entry := func(lines string) (string, bool) {
		text := dockerfile + lines
		return dockerNodeEntry(&text, ".", known)
	}
	for _, command := range []string{"CMD [\"node\",\"job.js\"]\r", `ENTRYPOINT ["node","job.js"]`} {
		if got, found := entry(command); !found || got != "ops/job.js" {
			t.Errorf("%q: %q %v", command, got, found)
		}
	}
	for _, lines := range []string{
		`CMD ["node","other.js"]`, `CMD ["node","$FILE.js"]`, `CMD ["node","--require","job.js"]`,
		`CMD ["node","node_modules/pkg/job.js"]`, "CMD node job.js",
		"ENTRYPOINT [\"other\"]\nCMD [\"node\",\"job.js\"]", "RUN npm install some-package\nCMD [\"node\",\"job.js\"]",
		"COPY --from=build /out/job.js ./\nCMD [\"node\",\"job.js\"]", "FROM node:22\nWORKDIR /app\nCMD [\"node\",\"job.js\"]",
	} {
		if got, found := entry(lines); found {
			t.Errorf("%q: entry %q", lines, got)
		}
	}
	for _, command := range []string{`docker build "$CONTEXT"`, "docker build ../outside"} {
		if build, found := localDockerBuild(command, "."); found {
			t.Errorf("%q: %+v", command, build)
		}
	}
}

func TestWorkflowNodeStepsAllowFlagsAndScriptArgumentsButNotExpressions(t *testing.T) {
	workflow := "jobs:\n  build:\n    steps:\n" +
		"      - run: node --experimental-strip-types scripts/build.ts --prod\n" +
		"      - run: node -r ts-node/register 'src/check.ts' --level 2\n" +
		"      - run: node --import=tsx src/validate.ts --ci\n" +
		"      - run: node -e 'check' fake.js\n      - run: node --print fake.js\n      - run: node --unknown fake.js"
	want := []string{"scripts/build.ts", "src/check.ts", "src/validate.ts"}
	if got := workflowNodeEntries(workflow); !reflect.DeepEqual(got, want) {
		t.Errorf("entries = %q, want %q", got, want)
	}
}

func TestFrameworkConventionFilesNeedTheFrameworkAsADependency(t *testing.T) {
	for _, test := range []struct{ dependency, file string }{
		{"nuxt", "composables/use-user.ts"}, {"nuxt", "utils/user.ts"}, {"nuxt", "app/utils/user.ts"},
		{"nuxt", "plugins/analytics.ts"}, {"nuxt", "layouts/default.ts"}, {"nuxt", "middleware/auth.ts"},
		{"nuxt", "server/api/users.ts"}, {"nuxt", "server/middleware/log.ts"}, {"nuxt", "server/plugins/cache.ts"},
		{"@sveltejs/kit", "src/hooks.server.ts"}, {"@sveltejs/kit", "src/hooks.client.ts"}, {"@sveltejs/kit", "src/hooks.ts"}, {"@sveltejs/kit", "src/env.ts"},
		{"@sveltejs/kit", "src/params.ts"}, {"@sveltejs/kit", "src/params/id.js"}, {"astro", "src/content/config.ts"},
		{"astro", "src/content.config.ts"}, {"astro", "src/middleware.ts"}, {"astro", "src/middleware.js"},
		{"astro", "src/middleware/index.ts"}, {"config", "config/test.cjs"}, {"config", "config/staging.eu.ts"},
		{"@analogjs/platform", "src/server/plugins/env.ts"}, {"egg", "app/extend/application.js"}, {"ember-source", "app/app.js"}, {"ember-source", "app/adapters/order.js"}, {"egg", "config/plugin.prod.js"}, {"egg", "config/plugin.js"}, {"thinkjs", "src/extend/think.js"},
	} {
		if !isFrameworkConventionFile(conventionFrameworks([]string{test.dependency}), test.file) {
			t.Errorf("%s is not a %s file", test.file, test.dependency)
		}
		if isFrameworkConventionFile(conventionFrameworks([]string{"left-pad"}), test.file) ||
			isFrameworkConventionFile(nil, test.file) {
			t.Errorf("%s counts without %s", test.file, test.dependency)
		}
	}
}

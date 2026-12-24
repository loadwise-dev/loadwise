package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDeploymentReferencesAreContextual(t *testing.T) {
	for _, sample := range []struct {
		file, body string
		matches    bool
	}{
		{"Dockerfile", "FROM node\nCOPY . .\nRUN npm run build\nCMD [\"node\",\"src/job.ts\"]", true},
		{"Dockerfile", `CMD ["bun","./src/job.ts"]`, true},
		{"compose.yaml", "services:\n  app:\n    command: [\"node\",\"src/job.ts\"]", true},
		{"wrangler.toml", `main = "./src/job.ts"`, true},
		{"wrangler.jsonc", `{"main":"src/job.ts"}`, true},
		{"serverless.yml", "functions:\n  job:\n    handler: src/job.handler", true},
		{"sst.config.ts", `export default { run() { new sst.aws.Function("Job", {handler: "src/job.handler"}) } }`, true},
		{"ecosystem.config.cjs", `module.exports = { apps: [{ script: "src/job.ts" }] }`, true},
		{"ecosystem.config.cjs", `module.exports = { apps: [{ script: "src/job.ts", cwd:"src/orphan.ts" }] }`, true},
		{"lefthook.yml", `command: {run:"tsx src/job.ts"}`, true},
		{"justfile", "start:\n  bun run src/job.ts", true},
		{"mise.toml", `run = "bun src/job.ts"`, true},
		{"deno.json", `{"tasks":{"start":"deno run -A src/job.ts"}}`, true},
		{"bunfig.toml", `preload = ["./src/job.ts"]`, true},
		{"knip.json", `{"entry":["src/job.ts"]}`, true},
		{"vercel.json", `{"functions":{"src/job.ts":{}}}`, true},
		{"wrangler.toml", `# main = "./src/job.ts"`, false},
		{"serverless.yml", `handler: ../src/job.handler`, false},
		{"example.json", `{"main":"src/job.ts"}`, false},
		{"wrangler.json", `{"ignored":"src/job.ts"}`, false},
		{"node_modules/worker/wrangler.toml", `main = "src/job.ts"`, false},
		{"Dockerfile", "COPY src/job.ts .", false},
		{"wrangler.toml", `main = "src/job.ts.bak"`, false},
		{"wrangler.toml", `main = "./src/job.ts"` + " # src/orphan.ts", true},
	} {
		sources := []string{"src/job.ts", "src/orphan.ts"}
		system := vfstest.FromMap(map[string]string{"/project/" + sample.file: sample.body}, true)
		scripts := operatorReferences(system, "/project", []string{sample.file}, jskit.NewSet(sources...), 1)
		never := func(string) bool { return false }
		findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
			Files: sources, Usages: make([]model.ModuleUsage, len(sources)), IsEntryPoint: never, IsToolingFile: never,
			OperatorScripts: &scripts,
		})
		if len(findings) != 2 || strings.Contains(findings[0].String("contextualReason"), sample.file) != sample.matches ||
			findings[1].String("contextualReason") != "" {
			t.Errorf("%s %s: expected named context %t and visible orphan, got %v", sample.file, sample.body, sample.matches, findings)
		}
	}
}

func TestPlatformFunctionDiscovery(t *testing.T) {
	sources := map[string]string{
		"api/hello.ts":                        "export default function handler() {}",
		"api/helper.ts":                       "export const left = 1",
		"site/api/hello.ts":                   "export default function handler() {}",
		"netlify/functions/f.ts":              "export default () => 1",
		"netlify/functions/shared.ts":         "export const left = 1",
		"supabase/functions/g/index.ts":       "export {}",
		"supabase/functions/_shared/index.ts": "export {}",
	}
	files := projectFiles{inventory: []string{"vercel.json", "site/vercel.json"}}
	var usages []model.ModuleUsage
	for file, source := range sources {
		files.jsFiles = append(files.jsFiles, file)
		usages = append(usages, collectModuleUsage(createSourceFile("/project/"+file, source), file, model.ModuleResolver{}))
	}
	never := func(string) bool { return false }
	findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
		Files: files.jsFiles, Usages: usages, IsEntryPoint: never, IsToolingFile: never, SiblingUsages: platformFunctionImports(files, usages),
	})
	if len(findings) != 3 {
		t.Fatalf("wanted three orphans, got %v", findings)
	}
	for _, finding := range findings {
		if !strings.Contains(finding.File(), "shared") && finding.File() != "api/helper.ts" {
			t.Error(finding)
		}
	}
}

func TestAdditionalBuildEntries(t *testing.T) {
	contents := map[string]string{
		"package.json":     `{"devDependencies":{"vitest":"4"}}`,
		"vitest.config.ts": `export default {test:{environment:"./src/env.ts"}}`,
		"tsdown.config.ts": `import {defineConfig} from "tsdown"
export default defineConfig({entry:["./src/lib.ts",{client:"./src/web.ts"}]})`,
	}
	files := []string{"src/env.ts", "src/lib.ts", "src/web.ts", "bench/run.bench.ts", "src/spare.ts"}
	inventory := append([]string{"package.json", "vitest.config.ts", "tsdown.config.ts"}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, files[:4], files[4:])
	contents["vitest.config.ts"] = `import { defineConfig } from "vitest/config"
export default defineConfig({test:{environment:"./src/env.ts"}})`
	assertEntryPoints(t, "/project", contents, inventory, files, files[:4], files[4:])
	contents["package.json"] = "{}"
	contents["vitest.config.ts"] = `export default {exclude:["./src/env.ts"]}`
	assertEntryPoints(t, "/project", contents, inventory, files, files[1:3], []string{"bench/run.bench.ts", "src/env.ts", "src/spare.ts"})
	contents["vitest.config.ts"] = `const unused = {environment: "./src/env.ts"};export default {test:{environment:"node"}}`
	assertEntryPoints(t, "/project", contents, inventory, files, files[1:3], []string{"src/env.ts"})
}

func TestVercelFunctionsAreBesideTheirConfiguration(t *testing.T) {
	const file = "site/api/hello.ts"
	usage := collectModuleUsage(createSourceFile("/project/"+file, "export default function handler() {}"), file, model.ModuleResolver{})
	for config, want := range map[string]int{"site/vercel.json": 1, "vercel.json": 0, "other/vercel.json": 0, "site/old-vercel.json": 0} {
		files := projectFiles{inventory: []string{config}, jsFiles: []string{file}}
		if imports := platformFunctionImports(files, []model.ModuleUsage{usage}); len(imports) != want {
			t.Errorf("%s: %d entries, want %d", config, len(imports), want)
		}
	}
}

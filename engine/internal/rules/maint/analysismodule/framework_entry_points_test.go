package analysismodule

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFrameworkDiscoveryRequiresPackage(t *testing.T) {
	for dependency, files := range map[string][]string{
		"next":                  {"src/proxy.ts", "src/instrumentation-client.js", "src/mdx-components.tsx"},
		"next-intl":             {"src/i18n/request.ts"},
		"@tanstack/react-start": {"src/router.tsx", "src/start.ts", "src/client.tsx"},
		"@sveltejs/kit":         {"src/service-worker.ts", "src/instrumentation.server.ts"},
		"astro":                 {"src/actions/index.ts"},
	} {
		contents := map[string]string{"package.json": `{"dependencies":{"` + dependency + `":"1"}}`, "other/package.json": "{}"}
		sources := slices.Clone(files)
		for _, file := range files {
			sources = append(sources, "other/"+file, "src/nested/"+strings.TrimPrefix(file, "src/"))
		}
		inventory := append([]string{"package.json", "other/package.json"}, sources...)
		assertEntryPoints(t, "/project", contents, inventory, sources, files, sources[len(files):])
		contents["package.json"] = "{}"
		assertEntryPoints(t, "/project", contents, inventory, sources, nil, sources)
	}
}

func TestPrismaContractEntries(t *testing.T) {
	const config = "prisma.config.ts"
	contents := map[string]string{
		"package.json": `{"dependencies":{"@prisma/orm-postgres":"8.0.1"}}`,
		config: `import {defineConfig} from '@prisma/orm-postgres/config'
export default defineConfig({ contract: './src/db/contract.ts' })`,
	}
	entries := []string{config, "src/db/contract.ts", "migrations/app/20261223T1742_init/migration.ts", "migrations/snapshots/hash/contract.d.ts"}
	ordinary := []string{"src/service/contract.ts", "src/db/local.ts", "src/data/migration.ts"}
	files := append(slices.Clone(entries), ordinary...)
	inventory := append([]string{"package.json", "src/db/contract.json"}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, entries, ordinary)
	contents[config] = `import { defineConfig as ormConfig } from '@prisma/orm-sqlite/config'
import { definePrismaConfig } from 'prisma/config'
export default definePrismaConfig({orm: ormConfig({contract: {path:'./src/db/contract.ts'}})})`
	assertEntryPoints(t, "/project", contents, inventory, files, entries, ordinary)
	contents[config] = `export default {contract: variable}`
	assertEntryPoints(t, "/project", contents, inventory, files, nil, []string{"src/db/contract.ts"})
	contents[config] = `import {defineConfig} from './local'
export default defineConfig({contract: './src/db/contract.ts'})`
	assertEntryPoints(t, "/project", contents, inventory, files, nil, []string{"src/db/contract.ts"})
}

func TestNextDirectDependencyAndPrivateFolders(t *testing.T) {
	entries := []string{"app/page.tsx", "src/app/(group)/[id]/route.ts", "app/layout.jsx", "app/(a)/@modal/default.tsx",
		"app/global-error.tsx", "app/global-not-found.tsx", "app/unauthorized.tsx", "src/app/account/forbidden.tsx",
		"app/robots.ts", "app/sitemap.ts", "app/manifest.ts", "app/a/icon2.tsx", "app/a/apple-icon.tsx",
		"app/opengraph-image.tsx", "app/shop/twitter-image.tsx", "app/store/not-found.tsx", "app/error.tsx",
		"app/loading.tsx", "app/template.tsx"}
	ordinary := []string{"app/unused-panel.tsx", "app/_components/dead.tsx", "src/app/_components/page.tsx",
		"app/lib/util.ts", "src/app/feature/manifest.ts", "src/lib/app/page.tsx", "app/shop/page-helper.tsx"}
	files := append(slices.Clone(entries), ordinary...)
	inventory := append([]string{"package.json"}, files...)
	assertEntryPoints(t, "/project", map[string]string{"package.json": `{"dependencies":{"next":"16"}}`}, inventory, files, entries, ordinary)
}

func TestDynamicApplicationEntrypoints(t *testing.T) {
	directory := "src/langs"
	for _, importer := range []string{"src/boot.ts", "src/main.ts", "src/middleware.ts", "src/pages/[slug].tsx", "src/routes/index.ts", "vitest.config.ts", "tests/main.ts"} {
		project := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
		files := []string{importer, "src/langs/en.ts", "src/unrelated.ts"}
		entries := createEntryPoints(entryPointInput{fileSystem: project, root: "/project", inventory: append([]string{"package.json"}, files...), sourceFiles: files})
		usages := []model.ModuleUsage{{DynamicUnresolved: []model.DynamicLoadSite{{Directory: &directory, Line: 4}}}, {}, {}}
		findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
			Files: files, Usages: usages, IsEntryPoint: entries.IsEntryPoint, IsToolingFile: entries.IsToolingFile,
		})
		if len(findings) < 2 {
			t.Fatalf("%s lost findings: %v", importer, findings)
		}
		want := importer != "vitest.config.ts" && importer != "tests/main.ts"
		got := findings[len(findings)-2].String("contextualReason")
		if strings.Contains(got, importer+":4") != want || findings[len(findings)-1].String("contextualReason") != "" {
			t.Errorf("from %s: expected scoped context %t, got %q", importer, want, got)
		}
	}
}

func TestNextRouteUnusedExports(t *testing.T) {
	const route = "src/app/api/route.ts"
	const helper = "src/app/lib/util.ts"
	project := vfstest.FromMap(map[string]string{"/project/package.json": `{"dependencies":{"next":"16"}}`}, true)
	files := []string{route, helper}
	entries := createEntryPoints(entryPointInput{fileSystem: project, root: "/project", inventory: append([]string{"package.json"}, files...), sourceFiles: files})
	usages := []model.ModuleUsage{
		collectModuleUsage(createSourceFile("/project/"+route, `export const GET=()=>1;export const maxDuration=10;export const helperLeft=()=>2;`), route, model.ModuleResolver{}),
		{Exports: []model.ExportedName{{Name: "used"}, {Name: "neverUsed"}}},
	}
	usages[0].Imports = []model.ModuleImport{{To: helper, Names: model.ImportedNames{Names: []string{"used"}}}}
	findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
		Files: files, Usages: usages, IsEntryPoint: entries.IsEntryPoint, IsToolingFile: entries.IsToolingFile,
		FrameworkExports: entries.FrameworkExports,
	})
	var unused []string
	for _, finding := range findings {
		unused = append(unused, finding.String("exportName"))
		if _, hasFix := finding.Get("fix"); hasFix && finding.File() == route {
			t.Error("Unexpected edit for framework-owned export")
		}
	}
	if !slices.Equal(unused, []string{"helperLeft", "neverUsed"}) {
		t.Errorf("unused Next exports: %v", unused)
	}
}

func TestReactRouterConfiguredRoutes(t *testing.T) {
	const routes = "app/routes.ts"
	contents := map[string]string{
		"package.json": `{"dependencies":{"react-router":"7","@react-router/dev":"7"}}`,
		routes: `import {index, route} from '@react-router/dev/routes'
export default [index('features/home.tsx'), route('about', './features/about.tsx')]`,
	}
	files := []string{routes, "app/entry.client.tsx", "app/root.tsx", "app/features/home.tsx", "app/features/about.tsx", "app/features/orphan.tsx"}
	inventory := append([]string{"package.json"}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, files[:5], files[5:])
	contents[routes] = `export default buildRoutes()`
	assertEntryPoints(t, "/project", contents, inventory, files, files, nil)
}

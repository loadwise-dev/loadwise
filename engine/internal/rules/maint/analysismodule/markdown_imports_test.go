package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMDXSkipsExamplesAndPackages(t *testing.T) {
	for _, doc := range []string{
		"# Guide\n\nimport Widget from './Widget'",
		"```jsx\nimport Widget from './Widget'\n```",
		"---\nimport Widget from './Widget'\n---\n# Guide",
		"---\nimport Widget from './Widget'",
		"import Widget from 'package'",
		"import Widget from './Widget'; doSomething()",
	} {
		if script := mdxScript(doc); script != "" {
			t.Errorf("unexpected MDX import %q", script)
		}
	}
}

func TestNearbyMDXImports(t *testing.T) {
	files := projectFiles{jsFiles: []string{"ui/card.tools.tsx", "guide/_components/Badge.jsx", "ui/spare.tsx"}}
	sources := map[string]string{
		"/repo/ui/card.tools.tsx":           "export const Demo = 1, spare = 2",
		"/repo/guide/_components/Badge.jsx": "export default function Badge() {}",
		"/repo/ui/spare.tsx":                "export const spare = 2",
		"/repo/ui/card.mdx":                 "import { Docs } from 'kit'\nimport { Demo } from './card.tools';\n\n<Demo/>\n",
		"/repo/guide/start/first/intro.mdx": "---\r\ntitle: Intro\r\n---\r\n\r\nimport Badge from '../../_components/Badge'\r\n\r\n# Intro <Badge/>",
		"/repo/ui/sample.mdx":               "~~~js\nimport { spare } from './spare'\n~~~",
		"/repo/ui/invalid.mdx":              "import prose like this from './spare'",
		"/repo/ui/code.mdx":                 "    import { spare } from './spare'",
		"/repo/ui/example.md":               "import { spare } from './spare'",
		"/repo/articles/plain.mdx":          "# Ordinary article",
	}
	for file := range sources {
		files.inventory = append(files.inventory, strings.TrimPrefix(file, "/repo/"))
	}
	fs := entryReadCounter{vfstest.FromMap(sources, true), map[string]int{}}
	project := scannedProject{root: "/repo", fileSystem: fs, host: ScanHost{CreateResolver: func(root string, js, components []string) model.ModuleResolver {
		return maintinputs.CreateResolver(fs, root, js, components, nil)
	}}}
	got := readComponentImports(project, files)
	used := map[string]string{}
	for _, usage := range got.usages {
		for _, item := range usage.Imports {
			used[item.To] = strings.Join(item.Names.Names, ",")
		}
	}
	if got.unreadable != "" || len(used) != 2 || used[files.jsFiles[0]] != "Demo" || used[files.jsFiles[1]] != "default" {
		t.Fatalf("MDX references %v, unreadable %q", used, got.unreadable)
	}
	if fs.reads["/repo/articles/plain.mdx"] != 0 || fs.reads["/repo/ui/example.md"] != 0 || fs.reads["/repo/ui/card.mdx"] != 1 {
		t.Fatalf("unexpected component reads %v", fs.reads)
	}
	input := rootunused.UnusedModulesInput{
		Files: files.jsFiles, IsEntryPoint: func(string) bool { return false }, IsToolingFile: func(string) bool { return false },
	}
	for _, file := range files.jsFiles {
		source := createSourceFile("/repo/"+file, sources["/repo/"+file])
		input.Usages = append(input.Usages, collectModuleUsage(source, file, model.ModuleResolver{}))
	}
	got.addTo(&input)
	findings := rootunused.CheckUnusedModules(input)
	if len(findings) != 2 || findings[0].RuleID() != "unused-export" || !strings.Contains(findings[0].String("message"), "spare") ||
		findings[1].RuleID() != "unreferenced-file" || findings[1].File() != "ui/spare.tsx" {
		t.Fatalf("expected only the unused sibling and spare export, got %v", findings)
	}
}

func TestSkipMarkdownCallerWithoutProcessor(t *testing.T) {
	const caller = "src/main.ts"
	const config = "svelte.config.js"
	match := &model.FileMatch{Kind: model.FileMatchKindGlob, Include: []string{"docs/*.md"}}
	input := rootunused.UnusedModulesInput{Files: []string{caller}, Usages: []model.ModuleUsage{
		{DynamicUnresolved: []model.DynamicLoadSite{{FileMatch: match}}},
	}}
	fs := entryReadCounter{vfstest.FromMap(map[string]string{
		"/repo/" + caller: `import.meta.glob("docs/*.md")`,
		"/repo/" + config: `export default {}`,
	}, true), map[string]int{}}
	project := scannedProject{fileSystem: fs, root: "/repo"}
	for _, scripts := range [][]string{{caller}, {caller, config}} {
		markdownComponents(project, projectFiles{jsFiles: scripts}, input)
	}
	if fs.reads["/repo/"+caller] != 0 || fs.reads["/repo/"+config] != 1 {
		t.Fatalf("unexpected reads %v", fs.reads)
	}
}

func TestMarkdownComponentImports(t *testing.T) {
	const settings = `import {mdsvex} from "mdsvex"
const config = {extensions:[".svelte",".md"],preprocess:[mdsvex({extensions:[".md"]})],kit:{alias:{$copy:"pages"}}}
export default config`
	for _, example := range []struct {
		name, config string
		want         int
	}{
		{"configured", settings, 1},
		{"ordinary Markdown", strings.Replace(settings, "from \"mdsvex\"", "from \"./other\"", 1), 2},
	} {
		t.Run(example.name, func(t *testing.T) {
			const page = "<script lang='ts'>import {live} from '$lib/theme'</script>\n{live}"
			sources := map[string]string{
				"/repo/package.json":             `{"devDependencies":{"@sveltejs/kit":"*","mdsvex":"*"}}`,
				"/repo/svelte.config.js":         example.config,
				"/repo/src/main.ts":              `import {text} from './lib/theme'; const pages = import.meta.glob("$copy/*/docs/*.md");`,
				"/repo/src/lib/theme.ts":         `export const text = 'x'; export const live = 'y'; export const spare = 'z';`,
				"/repo/pages/en/docs/index.md":   page,
				"/repo/pages/en/docs/example.md": "~~~md\n" + strings.ReplaceAll(page, "live", "spare") + "\n~~~",
				"/repo/pages/en/other/page.md":   strings.ReplaceAll(page, "live", "spare"),
				"/repo/pages/en/raw/file.md":     strings.ReplaceAll(page, "live", "spare"),
			}
			sources["/repo/src/main.ts"] += ` const raw = import.meta.glob("$copy/*/raw/*.md", {query:"?raw"});`
			files := projectFiles{jsFiles: []string{"svelte.config.js", "src/main.ts", "src/lib/theme.ts"}}
			for file := range sources {
				files.inventory = append(files.inventory, strings.TrimPrefix(file, "/repo/"))
			}
			fs := vfstest.FromMap(sources, true)
			project := scannedProject{fileSystem: fs, root: "/repo", host: ScanHost{CreateResolver: func(root string, js, components []string) model.ModuleResolver {
				return maintinputs.CreateResolver(fs, root, js, components, nil)
			}}}
			input := rootunused.UnusedModulesInput{Files: files.jsFiles, IsEntryPoint: func(file string) bool { return file != "src/lib/theme.ts" }, IsToolingFile: func(string) bool { return false }}
			resolve := project.host.CreateResolver(project.root, files.jsFiles, nil)
			for _, file := range files.jsFiles {
				source := createSourceFile("/repo/"+file, sources["/repo/"+file])
				input.Usages = append(input.Usages, collectModuleUsage(source, file, resolve))
			}
			got := checkUnusedModules(project, files, model.ScanOptions{}, func() componentImports { return readComponentImports(project, files) }, input)
			if len(got) != example.want || got[0].RuleID() != "unused-export" || example.want == 1 && !strings.Contains(got[0].String("message"), "spare") {
				for _, finding := range got {
					t.Log(finding.String("message"))
				}
				t.Fatalf("got %d findings, expected %d", len(got), example.want)
			}
		})
	}
}

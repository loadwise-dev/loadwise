package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type keptSample struct {
	texts   map[string]string
	imports map[string]string
}

// hidden runs the steps under test on one finding of the rule in each file.
func (sample keptSample) hidden(ruleID, file, exportName string) bool {
	onDisk := map[string]string{}
	var inventory, files []string
	var usages []model.ModuleUsage
	for name, text := range sample.texts {
		onDisk["/repo/"+name] = text
		inventory = append(inventory, name)
		files = append(files, name)
		usage := model.ModuleUsage{}
		if target := sample.imports[name]; target != "" {
			usage.Imports = []model.ModuleImport{{To: target}}
		}
		usages = append(usages, usage)
	}
	finding := rule.NewFinding(file, 1, 1, ruleID, "message")
	finding.Set("exportName", exportName)
	project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true), configs: &configCache{}}
	findings := []*rule.Finding{finding}
	explainHostExports(project, inventory, findings)
	explainKeptCode(project, inventory, files, usages, findings)
	return finding.String("contextualReason") != ""
}

func TestKeptCodeInUnusedFolders(t *testing.T) {
	const kept = "- `templates/unused/` - kept for reference, no need to update them"
	for name, sample := range map[string]struct {
		guide, file, imported string
		want                  bool
	}{
		"documented":            {kept, "templates/unused/bot.ts", "", true},
		"imported from outside": {kept, "templates/unused/bot.ts", "templates/unused/bot.ts", false},
		"only the folder name":  {"", "templates/unused/bot.ts", "", false},
		"route about unused":    {"- `app/unused/` lists the licenses nobody uses", "app/unused/page.tsx", "", false},
		"route about archives":  {"- `app/unused/` lists archived licenses", "app/unused/page.tsx", "", false},
		"to be removed":         {"- `src/unused/` is no longer used, delete it after the release", "src/unused/bot.ts", "", false},
		"another folder":        {"- `old/templates/unused/` is kept for reference", "templates/unused/bot.ts", "", false},
		"a folder inside it":    {"- `templates/unused/old` is kept for reference", "templates/unused/bot.ts", "", false},
		"not a folder name":     {kept, "src/unusedReport.ts", "", false},
	} {
		project := keptSample{
			texts:   map[string]string{"docs/guide.md": sample.guide, sample.file: "", "src/app.ts": ""},
			imports: map[string]string{"src/app.ts": sample.imported},
		}
		if got := project.hidden("stray-console", sample.file, ""); got != sample.want {
			t.Errorf("%s: hidden = %v", name, got)
		}
	}
}

func TestKeptCodeInOpenedFixtures(t *testing.T) {
	sample := keptSample{texts: map[string]string{
		"test_fixtures/scroll.ts":    "",
		"test_fixtures/imported.ts":  "",
		"test_fixtures/used.ts":      "",
		"test_fixtures/mocked.ts":    "",
		"test_fixtures/forgotten.ts": "",
		"test_fixtures/index.ts":     "",
		"color-fixtures/plain.ts":    "",
		"other-fixtures/plain.ts":    "",
		"src/test/names.test.ts":     "expect(entry).toBe('index.ts');",
		"src/test/color.test.ts":     "const names = ['plain.ts'];\nconst folder = resolve(root, '../color-fixtures');",
		"src/test/used.test.ts":      "read('../../test_fixtures/used.ts');",
		"src/test/open.test.ts": "const file = path.join(root, \"../test_fixtures/scroll.ts\");\n" +
			"import {a} from '../../test_fixtures/imported.ts';\nvi.mock('../../test_fixtures/mocked.ts');\n",
		"src/open.ts": "read('test_fixtures/forgotten.ts')",
	}, imports: map[string]string{"src/test/used.test.ts": "test_fixtures/used.ts"}}
	for file, want := range map[string]bool{
		"test_fixtures/scroll.ts": true, "color-fixtures/plain.ts": true,
		"test_fixtures/imported.ts": false, "test_fixtures/used.ts": false, "test_fixtures/mocked.ts": false,
		"test_fixtures/forgotten.ts": false, "test_fixtures/index.ts": false, "other-fixtures/plain.ts": false,
	} {
		if got := sample.hidden("unused-export", file, "a"); got != want {
			t.Errorf("%s: hidden = %v", file, got)
		}
	}
}

func TestKeptCodeInFixturesOfAnotherPackage(t *testing.T) {
	sample := keptSample{texts: map[string]string{
		"package.json":                         "{}",
		"packages/a/package.json":              "{}",
		"packages/b/package.json":              "{}",
		"packages/a/fixtures/x.ts":             "",
		"packages/b/fixtures/x.ts":             "",
		"packages/a/fixtures/app/package.json": "{}",
		"packages/a/fixtures/app/src/y.ts":     "",
		"packages/a/fixtures/app/src/z.ts":     "",
		"packages/a/test/open.test.ts":         "read('../fixtures/x.ts'); read('../fixtures/app/src/y.ts'); expect(names).toEqual(['src/z.ts']);",
	}}
	for file, want := range map[string]bool{"packages/a/fixtures/x.ts": true, "packages/b/fixtures/x.ts": false,
		"packages/a/fixtures/app/src/y.ts": true, "packages/a/fixtures/app/src/z.ts": false} {
		if got := sample.hidden("unused-export", file, "a"); got != want {
			t.Errorf("%s: hidden = %v", file, got)
		}
	}
}

func TestKeptCodeImportedByDocumentedPath(t *testing.T) {
	manifest := func(extra string) string {
		return `{"name":"forms","version":"1.0.0",` + extra + `"scripts":{"compile":"npx babel -q src/js --out-dir lib/js"}}`
	}
	for name, sample := range map[string]struct {
		manifest, guide, file string
		want                  bool
	}{
		"documented path": {manifest(""), "import x from 'forms/lib/js/state';", "src/js/state.js", true},
		"outside sources": {manifest(""), "import x from 'forms/lib/js/state';", "tools/state.js", false},
		"nested sources":  {manifest(""), "import x from 'forms/lib/js/state';", "tools/src/js/state.js", false},
		"entry only":      {manifest(""), "import x from 'forms';", "src/js/state.js", false},
		"export map":      {manifest(`"exports":"./index.js",`), "import x from 'forms/lib/js/state';", "src/js/state.js", false},
		"private package": {manifest(`"private":true,`), "import x from 'forms/lib/js/state';", "src/js/state.js", false},
	} {
		project := keptSample{texts: map[string]string{"package.json": sample.manifest, "docs/guide.md": sample.guide, sample.file: ""}}
		if got := project.hidden("unused-export", sample.file, "a"); got != sample.want {
			t.Errorf("%s: hidden = %v", name, got)
		}
	}
}

func TestExportedConstantTypeAssertion(t *testing.T) {
	const file = "src/tiers.ts"
	for code, want := range map[string]bool{
		"export const covered: [Missing] extends [never] ? true : Missing = true": true,
		"export const covered: Missing extends never ? true : Missing = true":     true,
		"export const covered: Missing extends string ? true : never = true":      false,
		"export const covered: boolean = true; type Other = never":                false,
		"export const covered: Keys extends never ? 1 : 2 = 1":                    false,
	} {
		sample := keptSample{texts: map[string]string{file: code}}
		if got := sample.hidden("unused-export", file, "covered"); got != want {
			t.Errorf("%s: hidden = %v", code, got)
		}
	}
}

func TestComponentKitAliases(t *testing.T) {
	for name, sample := range map[string]struct {
		aliases, file string
		want          bool
	}{
		"subpath import":           {`{"ui":"#comp/ui"}`, "src/shared/components/ui/separator.ts", true},
		"outside subpath import":   {`{"ui":"#comp/ui"}`, "src/shared/components/panel.ts", false},
		"components names the kit": {`{"components":"@/components/ui"}`, "src/components/ui/menu.tsx", true},
		"longest subpath key":      {`{"ui":"#deep/kit/ui"}`, "src/kit/ui/menu.tsx", true},
		"folder named ui":          {`{"components":"@/ui"}`, "src/ui/invoice.tsx", false},
		"beside the kit":           {`{"components":"@/components"}`, "src/components/menu.tsx", false},
	} {
		onDisk := map[string]string{
			"/repo/components.json": `{"aliases":` + sample.aliases + `}`,
			"/repo/package.json":    `{"imports":{"#*":"./lib/*","#comp/*":"./src/shared/components/*","#deep/*":"./lib/deep/*","#deep/kit/*":"./src/kit/*"}}`,
		}
		finding := rule.NewFinding(sample.file, 1, 1, "unused-export", "message")
		project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true), configs: &configCache{}}
		markComponentKitExports(project, []string{"components.json", "package.json", sample.file}, []*rule.Finding{finding})
		if got := finding.String("contextualReason") != ""; got != sample.want {
			t.Errorf("%s: hidden = %v", name, got)
		}
	}
}

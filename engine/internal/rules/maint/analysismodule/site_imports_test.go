package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestImportsFromTheRootOfASite(t *testing.T) {
	files := projectFiles{jsFiles: []string{"site/src/home.tsx", "site/src/icons/index.ts", "site/src/total.js", "app/main.ts"}}
	files.inventory = append([]string{"site/docusaurus.config.ts"}, files.jsFiles...)
	importing := func(specifiers ...string) model.ModuleUsage {
		usage := model.ModuleUsage{}
		for _, specifier := range specifiers {
			usage.Unresolved = append(usage.Unresolved, model.UnresolvedImport{Specifier: specifier, Names: model.ImportedNames{Names: []string{"Cart"}}})
		}
		return usage
	}
	imports := siteImports(files, rootunused.UnusedModulesInput{
		Files:          []string{"site/src/home.tsx", "app/main.ts"},
		Usages:         []model.ModuleUsage{importing("@site/src/icons", "@site/src/lost", "@shop/src/total"), importing("@site/src/total")},
		ImporterFiles:  []string{"site/docs/intro.mdx"},
		ImporterUsages: []model.ModuleUsage{importing("@site/src/total")},
	})
	var found []string
	for _, item := range imports {
		found = append(found, item.To)
	}
	if want := []string{"site/src/icons/index.ts", "site/src/total.js"}; !slices.Equal(found, want) {
		t.Errorf("imports of %v, want %v", found, want)
	}
}

func TestPagesImportFromTheRootOfASite(t *testing.T) {
	const page = "---\ntitle: Rows\n---\n\nimport Rows from \"@site/src/rows\";\nimport Tabs from '@theme/Tabs';\n\n<Rows />\n"
	if script, want := compiledMDXScript(page), "import Rows from \"@site/src/rows\";\n"; script != want {
		t.Errorf("script = %q, want %q", script, want)
	}
}

package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestComponentKitDuplicates(t *testing.T) {
	const source = "kit/registry/forms/field.tsx"
	const installed = "app/client/components/field.tsx"
	const mounted = "plugin/client/panel/components/field.tsx"
	const registry = `{"$schema":"https://ui.shadcn.com/schema/registry.json","include":["registry/forms/registry.json"]}`
	const collection = `{"items":[{"files":[{"path":"field.tsx","type":"registry:component","target":"client/components/field.tsx"}]}]}`
	const component = "import {\r\n Input\r\n} from '#ui/input';\r\nexport function Field(){return <Input/>}"
	for _, test := range []struct {
		name, consumer, root, entry, text string
		reverse, extra, want              bool
	}{
		{"installed", installed, registry, collection, component, false, false, true},
		{"mounted", mounted, registry, collection, strings.Replace(component, "#ui/input", "../input.js", 1), true, false, true},
		{"two local copies", installed, registry, collection, component, false, true, false},
		{"no registry", installed, "", collection, component, false, false, false},
		{"unlisted collection", installed, strings.Replace(registry, "forms", "other", 1), collection, component, false, false, false},
		{"different source", installed, registry, strings.Replace(collection, "field", "button", 1), component, false, false, false},
		{"different target", "app/client/other/field.tsx", registry, collection, component, false, false, false},
		{"unrelated code", installed, registry, collection, component + "\nexport const extra = true", false, false, false},
		{"malformed", installed, registry, "{", component, false, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			known := architecturequalitydata.ProjectSources{Root: "/p", Archived: jskit.NewSet[string](), Files: vfstest.FromMap(map[string]string{
				"/p/kit/registry.json": test.root, "/p/kit/registry/forms/registry.json": test.entry,
				"/p/" + source: component, "/p/" + test.consumer: test.text,
			}, true)}
			first, second := source, test.consumer
			if test.reverse {
				first, second = second, first
			}
			finding := rule.NewFinding(first, 1, 1, "duplicate-implementation", "message")
			sites := []any{rule.NewObject().Set("file", second)}
			if test.extra {
				sites = append(sites, rule.NewObject().Set("file", mounted))
			}
			finding.Set("related", sites)
			attachContextualReasons([]*rule.Finding{finding}, known)
			if reason := finding.String("contextualReason"); strings.Contains(reason, "shadcn") != test.want {
				t.Fatalf("unexpected context %q", reason)
			}
		})
	}
}

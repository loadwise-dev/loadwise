package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestTextsThatOnlySeemToNameAFile(t *testing.T) {
	const script, page = "web/src/orders/list.js", "web/docs/a.md"
	for name, example := range map[string]struct {
		by, text string
		named    bool
	}{
		"quoted in velocity":   {"web/a.vm", "<script src=\"/app/src/orders/list.js\"></script>", true},
		"velocity line":        {"web/a.vm", "## \"/app/src/orders/list.js\"", false},
		"velocity block":       {"web/a.vm", "#*\n\"/app/src/orders/list.js\"\n*#", false},
		"prose in a template":  {"web/a.vm", "See /app/src/orders/list.js for more.", false},
		"razor comment":        {"web/a.razor", "@*\n<script src=\"/app/src/orders/list.js\"></script> *@", false},
		"address in cljs":      {"web/a.cljs", "[:a {:href \"/orders/list\"}]", false},
		"required in cljs":     {"web/a.cljs", "[\"/orders/list\" :refer [List]]", true},
		"commented require":    {"web/a.cljs", ";; [\"/orders/list\" :refer [List]]", false},
		"site import":          {page, "import List from '@site/src/orders/list';", true},
		"site import in fence": {page, "```js\nimport List from '@site/src/orders/list';\n```", false},
		"site import hidden":   {page, "<!--\nimport List from '@site/src/orders/list';\n-->", false},
	} {
		search := newMentionSearch([]string{script, example.by}, []*mentionCandidate{newMentionCandidate(rule.NewFinding(script, 1, 1, "unreferenced-file", "message"))})
		if named := len(search.mentionsIn(example.by, example.text)) > 0; named != example.named {
			t.Errorf("%s: named = %v, want %v", name, named, example.named)
		}
	}
}

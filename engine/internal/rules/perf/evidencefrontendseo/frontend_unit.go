//go:build lwonly && lwonly_R_perf_evidence_frontend_seo

package evidencefrontendseo

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// In a full build the frontend and SEO dispatchers call these checks. In this unit's isolated build
// those dispatchers are absent, so replay just their calls to this unit in the same hook positions.
func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookNode,
		Name:  "frontend/frontend-perf#checkFrontendNode",
		Unit:  unitID,
		Rules: []string{navigationWithoutLinkRuleID},
		Node: func(context *rule.Context, node *ast.Node) {
			if ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node) {
				CheckNavigationWithoutLink(node, context)
			}
		},
	}, rule.Entry{
		Hook:  perf.HookFileEndFull,
		Name:  "frontend/seo/seo-rules#checkSeoFile",
		Unit:  unitID,
		Rules: []string{clientFetchedContentRuleID, ruleID},
		File: func(context *rule.Context) {
			CheckClientFetchedContent(context.File, context)
			CheckAngularRouteTitles(context.File, context)
		},
	})
}

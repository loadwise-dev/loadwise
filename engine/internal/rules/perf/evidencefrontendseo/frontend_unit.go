//go:build lwonly && lwonly_R_perf_evidence_frontend_seo && !lwonly_R_perf_frontend_frontend_2

package evidencefrontendseo

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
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

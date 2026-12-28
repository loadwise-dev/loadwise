//go:build lwonly && lwonly_R_perf_frontend_seo && !lwonly_R_perf_frontend_frontend_2

package frontendseo

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
)

// The full engine's checkSeoFile dispatcher belongs to O-perf-orm. In an isolated
// build replay only this unit's calls at the same position in the file walk.
func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookFileEndFull,
		Name: "frontend/seo/seo-rules#checkSeoFile",
		Unit: "R-perf-frontend-seo",
		Rules: []string{
			routeMetadataRuleID, sitewideNoindexRuleID,
			"nuxt-missing-route-metadata", "nuxt-client-fetched-page-content",
			nuxtFetchWaterfallRuleID, nuxtSitewideNoindexRuleID,
			"svelte-missing-route-metadata", "svelte-client-fetched-page-content",
			"svelte-load-fetch-waterfall",
		},
		File: func(context *rule.Context) {
			frontendlifecycle.WithSeoFileInventory(func() struct{} {
				CheckRouteMetadata(context.File, context)
				CheckSitewideNoindex(context.File, context)
				CheckNuxtPage(context.File, context)
				CheckNuxtFetchWaterfall(context.File, context)
				CheckNuxtSitewideNoindex(context.File, context)
				CheckSvelteKitPage(context.File, context)
				CheckSvelteLoadWaterfall(context.File, context)
				return struct{}{}
			})
		},
	})
}

//go:build !lwonly || (lwonly_R_perf_frontend_seo && lwonly_R_perf_evidence_frontend_seo)

package registry

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/orm"
)

// The isolated SEO units register their own subsets. A full scan shares one inventory across both.
func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookFileEndFull,
		Name: "frontend/seo/seo-rules#checkSeoFile",
		Unit: "R-perf-frontend-seo",
		Rules: []string{
			"next-missing-route-metadata", "next-sitewide-noindex", "next-client-fetched-page-content",
			"nuxt-missing-route-metadata", "nuxt-client-fetched-page-content", "nuxt-fetch-waterfall", "nuxt-sitewide-noindex",
			"svelte-missing-route-metadata", "svelte-client-fetched-page-content", "svelte-load-fetch-waterfall",
			"angular-route-missing-title",
		},
		File: func(context *rule.Context) { orm.CheckSeoFile(context, context.File) },
	})
}

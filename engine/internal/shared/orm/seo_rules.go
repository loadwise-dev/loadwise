// Port of lib/performance/frontend/seo/seo-rules.ts.
// SEO rules for frontend projects: the route head (title, description, robots) and server-rendered
// content. Each runs once per file; frontend-navigation-without-link runs per JSX element from the
// frontend node walk.

package orm

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func CheckSeoFile(context *rule.Context, sourceFile *ast.SourceFile) {
	frontendlifecycle.WithSeoFileInventory(func() struct{} {
		frontendseo.CheckRouteMetadata(sourceFile, context)
		frontendseo.CheckSitewideNoindex(sourceFile, context)
		evidencefrontendseo.CheckClientFetchedContent(sourceFile, context)
		// The Nuxt, SvelteKit and Angular equivalents.
		frontendseo.CheckNuxtPage(sourceFile, context)
		frontendseo.CheckNuxtFetchWaterfall(sourceFile, context)
		frontendseo.CheckNuxtSitewideNoindex(sourceFile, context)
		frontendseo.CheckSvelteKitPage(sourceFile, context)
		frontendseo.CheckSvelteLoadWaterfall(sourceFile, context)
		evidencefrontendseo.CheckAngularRouteTitles(sourceFile, context)
		return struct{}{}
	})
}

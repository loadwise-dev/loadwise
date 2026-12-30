package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestUnreachableFixPreservesModuleLinkage(t *testing.T) {
	const exit = "throw new Error('No default entry point.');\n"
	const dead = "start();\n"
	const links = "import './register.js';\nexport { run } from './worker.js';\n"
	const api = "export const ready = false;\nexport default ready;\n"
	sourcetest.RunSiteCases(t, "unreachable-code", unreachableFix, []sourcetest.SiteCase{
		{
			Name: "module marker", File: "index.ts", Target: "start()",
			Code: exit + dead + "export {};\n", Want: exit + "export {};\n", RequireReview: true,
		},
		{
			Name: "linked dependencies between dead calls", File: "index.ts", Target: "start()",
			Code: exit + dead + links + "stop();\n", Want: exit + links, RequireReview: true,
		},
		{
			Name: "only a side effect import", File: "index.ts", Target: "import",
			Code: exit + "import './register.js';\n",
		},
		{
			Name: "named and default exports", File: "index.ts", Target: "start()",
			Code: exit + dead + api, Want: exit + api, RequireReview: true,
		},
		{
			Name: "ordinary dead statements", File: "index.ts", Target: "start()",
			Code: exit + dead + "stop();\n", Want: exit, RequireReview: true,
		},
	})
}

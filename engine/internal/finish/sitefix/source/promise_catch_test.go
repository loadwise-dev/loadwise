package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestFloatingPromiseFixRequiresAConsumerForRejections(t *testing.T) {
	sourcetest.RunSiteCases(t, "floating-promise", floatingPromiseFix, []sourcetest.SiteCase{
		{
			Name: "discarded rejection still needs an ordering review", File: "jobs.ts", Target: "load()",
			Code:          "async function run() { load(); }",
			Want:          "async function run() { await load(); }",
			RequireReview: true,
			Extra:         []jsv.Member{{Key: "confidenceReason", Value: evidence.DiscardedRejection}},
		},
		{
			Name: "timer", File: "jobs.ts", Target: "load()",
			Code: `setTimeout(async () => { load(); }, 100);`,
		},
		{
			Name: "aliased timer", File: "jobs.ts", Target: "load()",
			Code: `import { setTimeout as later } from "node:timers";
later(async () => { load(); }, 100);`,
		},
		{
			Name: "aliased next tick", File: "jobs.ts", Target: "load()",
			Code: `import { nextTick as defer } from "node:process";
defer(async () => { load(); });`,
		},
		{
			Name: "wrapped next-tick callback", File: "jobs.ts", Target: "load()",
			Code: `process.nextTick((async () => { load(); }) as () => Promise<void>);`,
		},
		{
			Name: "per-item callback", File: "jobs.ts", Target: "load()",
			Code: `items.forEach(async () => { load(); });`,
		},
		{
			Name: "loop rewrite in interval", File: "jobs.ts", Target: "forEach",
			Code: `globalThis.setInterval(async () => { items.forEach(async item => { await load(item); }); }, 100);`,
		},
		{
			Name: "event listener", File: "jobs.ts", Target: "load()",
			Code: `events["on"]("ready", async () => { load(); });`,
		},
		{
			Name: "scheduled task", File: "jobs.ts", Target: "load()",
			Code: `cron.schedule("* * * * *", async () => { load(); });`,
		},
		{
			Name: "promise executor", File: "jobs.ts", Target: "load()",
			Code: `new Promise(async resolve => { load(); resolve(); });`,
		},
		{
			Name: "task passed to the timer callback", File: "jobs.ts", Target: "load()",
			Code:          `setTimeout(enqueue, 100, async () => { load(); });`,
			Want:          `setTimeout(enqueue, 100, async () => { await load(); });`,
			RequireReview: true,
		},
		{
			Name: "awaited callback", File: "jobs.ts", Target: "load()",
			Code:          `await runJob(async () => { load(); });`,
			Want:          `await runJob(async () => { await load(); });`,
			RequireReview: true,
		},
	})
}

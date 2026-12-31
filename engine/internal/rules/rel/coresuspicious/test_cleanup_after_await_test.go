package coresuspicious

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestCleanupCallbackOverloadsAndAwaitOrder(t *testing.T) {
	const file = "poll.test.ts"
	project := testprogram.New(t, map[string]string{
		file: `import { test as run } from 'node:test';
run.only('timeout', (async () => {
	const timer = setInterval(poll, 500);
	await message();
	clearInterval(timer);
})!, 1000);
run('options', { timeout: 1000 }, async function () {
	const timer = setInterval(poll, 500);
	await message();
	clearInterval(timer);
});
run('before creation', async () => {
	await message();
	const timer = setInterval(poll, 500);
	const nested = async () => { await message(); };
	clearInterval(timer);
});
other('unrelated', async () => {
	const timer = setInterval(poll, 500);
	await message();
	clearInterval(timer);
});`,
	})
	context := rule.NewContext(nil, project.Engine, project.File(t, file), "rel")
	findings := CheckTestCleanupAfterAwait(context, file)
	if len(findings) != 2 || findings[0].Line() != 5 || findings[1].Line() != 10 {
		t.Fatalf("expected late cleanup on lines 5 and 10, got %v", findings)
	}
}

package syncio

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestAwaitBetweenSharedReadAndWriteRequiresReview(t *testing.T) {
	const source = `import { readFileSync } from 'node:fs';
let count = 0;
export async function load(file: string) {
  const previous = count;
  const contents = readFileSync(file);
  count = previous + 1;
  return contents;
}
`
	const ruleID = "node-sync-fs-in-async"
	project := sourcetest.NewProject(t, Builders(), map[string]string{"load.ts": source})
	result := project.Build(t, ruleID, "load.ts", "readFileSync(file)")
	if result == nil {
		t.Fatal("expected an async replacement")
	}
	after := sitefix.ApplyEdits(source, result.Edits)
	if !strings.Contains(after, "const previous = count;\n  const contents = await readFile(file);\n  count = previous + 1;") {
		t.Fatalf("expected a new suspension point between the read and write:\n%s", after)
	}
	fix := sitefix.NewFix(nil, result)
	sitefix.ApplySafetyTier(ruleID, fix)
	if fix.Str("safety") != "unsafe" || fix.Get("requiresReview") != true || fix.Str("safetyReason") == "" {
		t.Fatalf("a concurrent update could be lost: %v", fix)
	}
}

package queryloopsguard

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A send imported under another name reaches the same provider.
func TestNotificationProviderThroughRenamedImport(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/web-push/index.d.ts": "export declare function sendNotification(subscription: unknown): Promise<void>",
		"case.ts":                          "import { sendNotification as push } from 'web-push';\npush({});",
	})
	call := testprogram.Find(project.File(t, "case.ts"), ast.IsCallExpression)
	if got := providerName(call, project.Checker); got != "sendNotification" {
		t.Errorf("provider method name = %q, want sendNotification", got)
	}
}

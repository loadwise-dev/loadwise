package queryloopsguard

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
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

func TestNotificationProviderResolvesModuleAliases(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/web-push/index.d.ts": "export declare function sendNotification(subscription: unknown): Promise<void>",
		"barrel.ts":                        "export { sendNotification } from 'web-push';",
		"local.ts":                         "export function sendNotification(subscription: unknown) {}",
		"renamed.ts":                       "import { sendNotification as push } from './barrel'; push({});",
		"escaped.ts":                       `import { sendNotification as push } from 'web\u002dpush'; push({});`,
		"unrelated.ts":                     "import { sendNotification as push } from './local'; push({});",
		"shadow.ts":                        "import { sendNotification as push } from './barrel'; function f(push: Function) { push({}); }",
	})
	for _, name := range []string{"renamed.ts", "escaped.ts", "unrelated.ts", "shadow.ts"} {
		file := project.File(t, name)
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
		call := testprogram.Find(file, ast.IsCallExpression)
		got := providerOf(call, context)
		if name == "renamed.ts" || name == "escaped.ts" {
			if got == nil || got.Label != "web-push sendNotification" {
				t.Errorf("%s: expected web-push, got %v", name, got)
			}
		} else if got != nil {
			t.Errorf("%s: unexpected provider %s", name, got.Label)
		}
	}
}

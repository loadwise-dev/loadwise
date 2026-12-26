package checkrun

import (
	"encoding/json"
	"slices"
	"testing"
)

type locatedFinding struct {
	RuleID, File, ContextualReason string
	Line, Column                   int
}

func securityFindings(t *testing.T, ruleID string, files map[string]string) []locatedFinding {
	t.Helper()
	result := runMode(t, writeProject(t, files), []string{"--only", "sec", "--json", "--include-contextual", "--all-findings"})
	var report struct {
		Security struct{ Findings []locatedFinding }
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
	}
	return slices.DeleteFunc(report.Security.Findings, func(finding locatedFinding) bool { return finding.RuleID != ruleID })
}

func TestSecretInLogReportsAnAliasedChildBindingAtTheReferenceInTheCall(t *testing.T) {
	findings := securityFindings(t, "secret-in-log", map[string]string{
		"package.json": `{"dependencies":{"pino":"^9.0.0"}}`,
		"node_modules/pino/index.d.ts": `interface LogFn { (object: object, message?: string, ...args: unknown[]): void; (message: string, ...args: unknown[]): void; }
export interface BaseLogger { info: LogFn; warn: LogFn; error: LogFn; fatal: LogFn; }
export type Logger = BaseLogger & { child(bindings: object, options?: object): Logger };
declare function pino(options?: object): Logger;
declare namespace pino { function destination(): { write(line: string): void }; }
export default pino;`,
		"main.ts": `import pino from 'pino';
import Bunyan = require('bunyan');
declare const opts: object;
declare const ctx: { token: string };
const appLog = pino();
const paths = ['password'];
const tokenRedacted = pino({ redact: ['token'] });
const otherRedacted = pino({ redact: { paths: ['password', 'auth.secret'], censor: '***' } });
const otherByName = pino({ redact: paths });
const wildcard = pino({ redact: ['user.*'] });
const opaqueRedact = pino({ redact: opts });
const unsetRedact = pino({ redact: undefined });
const bunyanLog = new Bunyan({ name: 'app', redact: ['token'] } as never);
export class Service {
  constructor(private readonly trail: Bunyan) {}
  run(token: string, password: string) { const bindings = { token }; const nested = { ...bindings }; appLog.child(bindings); }
}`,
	})
	if len(findings) != 1 || findings[0].Line != 16 || findings[0].Column != 115 {
		t.Errorf("findings = %+v", findings)
	}
}

func TestGenericErrorMiddlewareNeedsADatabaseDependencyOfItsPackageOrWorkspace(t *testing.T) {
	const middleware = `
export function handle(err: Error, req: unknown, res: any, next: unknown) {
  res.status(500).json({ error: err.message });
}`
	if findings := securityFindings(t, "database-error-in-response", map[string]string{
		"package.json": `{"dependencies":{"express":"^5.0.0"}}`,
		"main.ts":      middleware,
	}); len(findings) != 0 {
		t.Errorf("without a database: %+v", findings)
	}
	for wanted, files := range map[string]map[string]string{
		"packages/api/main.ts": {
			"package.json":              `{"workspaces":["packages/*"],"dependencies":{"pg":"^8.0.0"}}`,
			"packages/api/package.json": `{"dependencies":{"express":"^5.0.0"}}`,
			"packages/api/main.ts":      middleware,
		},
		"package-handler/main.ts": {
			"package.json":                 `{}`,
			"package-handler/main.ts":      middleware,
			"package-handler/package.json": `{"optionalDependencies":{"kysely":"^0.28.0"}}`,
			"tools/isolated/main.ts":       middleware,
			"tools/isolated/package.json":  `{"dependencies":{"express":"^5.0.0"}}`,
		},
	} {
		findings := securityFindings(t, "database-error-in-response", files)
		if len(findings) != 1 || findings[0].File != wanted || findings[0].ContextualReason == "" {
			t.Errorf("want one contextual finding in %s, got %+v", wanted, findings)
		}
	}
}

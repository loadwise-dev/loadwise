package scopedrizzle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func confirmsLog(t *testing.T, files map[string]string) bool {
	t.Helper()
	project := testprogram.New(t, files)
	file := project.File(t, "main.ts")
	confirmed := false
	context := currentContext(&rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
		Reporter: func(_ *rule.Context, report rule.Report) { confirmed = confirmed || report.Details != nil },
	})
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			loggingCheck(node, context)
		}
	})
	return confirmed
}

func TestLogProofNeedsTheCredentialItself(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		source    string
		more      map[string]string
		confirmed bool
	}{
		{name: "parameter", source: "export function f(password: string) { console.log('password', password) }", confirmed: true},
		{name: "untyped", source: "export function f(req: any) { console.log(req.body.password) }", confirmed: true},
		{name: "assembled", source: "export function f(user: string) { let password = ''; password = user + '1'; console.info('User password: ' + password) }", confirmed: true},
		{name: "fetched token", source: "declare function getToken(): Promise<string>; export async function f() { const accessToken = await getToken(); console.log(`got ${accessToken}`) }", confirmed: true},
		{name: "nullable", source: "export function f(apiKey: string | undefined) { console.log({ apiKey }) }", confirmed: true},
		{name: "environment", source: "console.log('key', process.env.STRIPE_API_KEY);", confirmed: true},
		{name: "logger without redaction", source: "declare const logger: any; export function f(password: string) { logger.info({ password }) }", confirmed: true},

		{name: "masked variable", source: "declare function mask(value: string): string; export function f(key: string) { const apiKey = mask(key); console.log(apiKey) }"},
		{name: "sliced variable", source: "export function f(key: string) { const apiKey = key.slice(-4); console.log(apiKey) }"},
		{name: "reassigned mask", source: "export function f(password: string) { password = '***'; console.log(password) }"},
		{name: "presence", source: "export function f(key: string) { const apiKey = key ? 'set' : 'missing'; console.log({ apiKey }) }"},
		{name: "redacted object", source: "declare function redact<T>(value: T): T; export function f(user: { password: string }) { const safe = redact(user); console.log(safe.password) }"},
		{name: "redacted in place", source: "declare function redact<T>(value: T): T; export function f(user: { password: string }) { console.log(redact(user).password) }"},
		{name: "nullable record", source: "export function f(apiKey: { id: string } | null) { console.log(apiKey) }"},
		{name: "untyped record", source: "declare const prisma: any; export async function f() { const apiKey = await prisma.apiKey.create({}); console.log(apiKey) }"},
		{name: "validation message", source: "export function f(errors: { password?: string }) { console.log(errors.password) }"},
		{name: "translation", source: "declare const messages: { password: string }; console.log(messages.password);"},
		{name: "enum", source: "enum Method { apiKey = 'api-key' } console.log(Method.apiKey);"},
		{name: "working directory", source: "const pwd = process.cwd(); console.log(pwd);"},
		{name: "public browser key", source: "declare const firebaseConfig: { apiKey: string }; console.log(firebaseConfig.apiKey);"},
		{name: "bundled variable", source: "console.log(process.env.REACT_APP_API_KEY);"},
		{name: "card in a game", source: "declare const deck: any; for (const cardNumber of deck) { console.log(cardNumber) }"},
		{name: "debug switch", source: "declare const DEBUG: boolean; export function f(password: string) { if (DEBUG) console.log(password) }"},
		{name: "development switch", source: "declare const isDev: boolean; export function f(password: string) { isDev && console.log(password) }"},
		{name: "pino redact", source: "import pino from 'pino'; const logger = pino({ redact: ['password'] }); export function f(password: string) { logger.info({ password }) }"},
		{name: "redaction configured elsewhere", source: "import { logger } from './logger'; export function f(password: string) { logger.info({ password }, 'created') }",
			more: map[string]string{"logger.ts": "declare const winston: any; const redactSecrets = winston.format((info: any) => { delete info.password; return info }); export const logger: any = winston.createLogger({ format: redactSecrets() });"}},
		{name: "logger that masks", source: "import { logger } from './logger'; export function f(password: string) { logger.info(password) }",
			more: map[string]string{"logger.ts": "function maskSecrets(text: string) { return text.replace(/./g, '*') } export const logger = { info(text: string) { console.log(maskSecrets(text)) } };"}},
	} {
		files := map[string]string{"main.ts": testCase.source}
		for name, text := range testCase.more {
			files[name] = text
		}
		if confirmed := confirmsLog(t, files); confirmed != testCase.confirmed {
			t.Errorf("%s: confirmed %v, want %v", testCase.name, confirmed, testCase.confirmed)
		}
	}
}

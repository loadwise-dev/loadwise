package exposurecors

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// confirmations runs the checks over main.ts and returns the confidence reason of each finding of proofRule, "" for one
// that is not confirmed.
func confirmations(t *testing.T, proofRule, source string) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{
		"main.ts":                              source,
		"node_modules/errorhandler/index.d.ts": "export default function errorhandler(): any;",
		"package.json":                         `{"dependencies":{"pg":"8"}}`,
	})
	file := project.File(t, "main.ts")
	reasons := []string{}
	base := &rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
		Reporter: func(_ *rule.Context, report rule.Report) {
			if report.RuleID != proofRule {
				return
			}
			reason := ""
			if report.Details != nil {
				if value, found := report.Details.Get("confidenceReason"); found {
					reason = value.(string)
				}
			}
			reasons = append(reasons, reason)
		},
	}
	context := &model.SecurityRuleContext{Context: base, FileContext: &model.FileContext{
		UnderNonProductionGuard: func(*ast.Node) bool { return false },
	}, LibraryCall: func(call *ast.Node) *model.LibraryCall { return securitybindings.LibraryCall(call, base) }}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		switch node.Kind {
		case ast.KindCallExpression:
			checkCall(node, context)
			errorResponsesCheckCall(node, context)
			frontendSecurityCheckCall(node, context)
		case ast.KindNewExpression:
			checkNew(node, context)
		case ast.KindPropertyAssignment:
			checkCorsProperty(node, context)
		}
	})
	return reasons
}

func TestExposureProofs(t *testing.T) {
	const responses = "declare const res: any; declare const prisma: any; declare const manager: any;\n"
	for _, test := range []struct{ rule, source, want string }{
		{"frontend-storage-secret-token", `declare const data: {token: string}; localStorage.setItem('authToken', data.token);`, evidence.SignInCredentialInWebStorage},
		{"frontend-storage-secret-token", `declare const token: string; localStorage.setItem('mfaTempToken', token);`, ""},
		{"frontend-storage-secret-token", `declare const form: object; localStorage.setItem('secretForm', JSON.stringify(form));`, ""},
		// Values that are not a sign-in credential, whatever their name contains.
		{"frontend-storage-secret-token", `declare const csrfToken: string; localStorage.setItem('token', csrfToken);`, ""},
		{"frontend-storage-secret-token", `declare const showPassword: any; localStorage.setItem('showPassword', showPassword);`, ""},
		{"frontend-storage-secret-token", `declare const pushToken: string; localStorage.setItem('token', pushToken);`, ""},
		{"frontend-storage-secret-token", `declare const selectedToken: string; localStorage.setItem('token', selectedToken);`, ""},
		{"frontend-storage-secret-token", `declare const nextToken: string; localStorage.setItem('token', nextToken);`, ""},
		{"frontend-storage-secret-token", `declare const cart: any; localStorage.setItem('cart-token', cart.token);`, ""},
		{"frontend-storage-secret-token", `declare const tokenType: string; localStorage.setItem('token', tokenType);`, ""},
		{"frontend-storage-secret-token", `declare const tokenCount: string; localStorage.setItem('token', tokenCount);`, ""},
		{"frontend-storage-secret-token", `declare const encryptedToken: string; localStorage.setItem('token', encryptedToken);`, ""},
		{"frontend-storage-secret-token", `declare const apiKey: string; localStorage.setItem('api_key', apiKey);`, ""},
		{"frontend-storage-secret-token", `declare const isDev: boolean; declare const token: string; if (isDev) localStorage.setItem('token', token);`, ""},
		{"frontend-storage-secret-token", `declare const token: string; if (typeof localStorage !== 'undefined') localStorage.setItem('supabase_token', token);`, evidence.SignInCredentialInWebStorage},
		{"postmessage-missing-origin-check", `declare function login(): Promise<any>; async function run() { const { token: fresh } = await login(); window.parent.postMessage({ data: { token: fresh } }, '*'); }`, evidence.CredentialPostedToAnyOrigin},
		{"postmessage-missing-origin-check", `window.parent.postMessage({ token: localStorage.getItem('token') }, '*');`, evidence.CredentialPostedToAnyOrigin},
		{"postmessage-missing-origin-check", `declare const token: string; (window.opener as Window).postMessage({ token }, '*');`, evidence.CredentialPostedToAnyOrigin},
		// The embedding page passed this one in, and a page posting to itself reaches only itself.
		{"postmessage-missing-origin-check", `function done({ token }: { token: string }) { window.parent.postMessage({ token }, '*'); }`, ""},
		{"postmessage-missing-origin-check", `async function page(params: Promise<any>) { const { token } = await params; window.parent.postMessage({ token }, '*'); }`, ""},
		{"postmessage-missing-origin-check", `declare function login(): Promise<any>; async function run() { const { token } = await login(); window.postMessage({ token }, '*'); }`, ""},
		{"postmessage-missing-origin-check", `declare const hasToken: boolean; (window.opener as Window).postMessage({ hasToken }, '*');`, ""},
		{"postmessage-missing-origin-check", `declare const value: string; window.parent.postMessage({ height: value }, '*');`, ""},
		{"database-error-in-response", responses + `async function run() { try { await prisma.user.findMany() } catch (err) { res.status(500).json(err) } }`, evidence.DatabaseErrorInResponse},
		{"database-error-in-response", responses + `async function run() { try { await manager.client.connect() } catch (err) { res.status(500).json(err) } }`, ""},
		// Names that only look like a database client, errors that never reach this catch, and errors chosen or mapped.
		{"database-error-in-response", responses + `declare const chatModel: any; async function run() { try { await chatModel.invoke('hi') } catch (err) { res.status(500).json(err) } }`, ""},
		{"database-error-in-response", responses + `declare const Sandbox: any; async function run() { try { await Sandbox.create() } catch (err) { res.status(500).json(err) } }`, ""},
		{"database-error-in-response", responses + `declare const githubRepository: any; async function run() { try { await githubRepository.branches() } catch (err) { res.status(500).json(err) } }`, ""},
		{"database-error-in-response", responses + `declare const ping: any; async function run() { try { try { await prisma.user.findMany() } catch { } await ping() } catch (err) { res.status(500).json(err) } }`, ""},
		{"database-error-in-response", responses + `declare const isPublicError: any; async function run() { try { await prisma.user.findMany() } catch (err: any) { res.status(500).json({ error: isPublicError(err) ? err.message : 'Failed' }) } }`, ""},
		{"database-error-in-response", responses + `declare const toPublicError: any; async function run() { try { await prisma.user.findMany() } catch (err: any) { err = toPublicError(err); res.status(500).json(err) } }`, ""},
		{"database-error-in-response", responses + `class DatabaseError extends Error {} async function run() { try { JSON.parse('') } catch (err) { if (err instanceof DatabaseError) res.status(500).json({ error: err.message }) } }`, ""},
		{"database-error-in-response", responses + `declare const user: any; async function run() { try { await prisma.user.findMany() } catch (err: any) { if (user.isAdmin) res.status(500).json({ error: err.message }) } }`, ""},
		{"database-error-in-response", responses + `declare const flags: any; async function run() { try { await prisma.user.findMany() } catch (err: any) { if (!flags.localMode) { res.status(500).send('Failed'); return } res.status(500).json({ error: err.message }) } }`, ""},
		{"database-error-in-response", responses + `declare const userModel: any; async function run() { try { await userModel.findOne({}) } catch (err) { res.status(500).json(err) } }`, evidence.DatabaseErrorInResponse},
		{"error-stack-in-response", responses + `try { JSON.parse('') } catch (err: any) { res.send(err.stack) }`, evidence.ErrorStackInResponse},
		{"error-stack-in-response", responses + `declare const config: any; try { JSON.parse('') } catch (err: any) { if (config.devMode) { res.send(err.stack) } }`, ""},
		{"error-stack-in-response", responses + `declare const hash: any; try { JSON.parse('') } catch (err: any) { res.send({ id: hash(err.stack) }) }`, ""},
		{"error-stack-in-response", responses + `declare const options: any; try { JSON.parse('') } catch (err: any) { res.send({ stack: options.verbose ? err.stack : undefined }) }`, ""},
		{"error-stack-in-response", responses + "try { JSON.parse('') } catch (err: any) { res.send({ error: `Failed: ${err.stack || err.message}` }) }", evidence.ErrorStackInResponse},
		{"error-stack-in-response", `import errorhandler from 'errorhandler'; declare const app: any; declare const mode: string; switch (mode) { case 'development': app.use(errorhandler()); }`, ""},
		{"error-stack-in-response", `import errorhandler from 'errorhandler'; declare const app: any; app.configure('development', () => { app.use(errorhandler()); });`, ""},
		{"error-stack-in-response", `import errorhandler from 'errorhandler'; export const developmentErrors = errorhandler();`, ""},
		{"cors-credentials-any-origin", `export default { devServer: { cors: { origin: true, credentials: true } } };`, ""},
		{"cors-credentials-any-origin", `declare const app: any; app.enableCors({ origin: '*', credentials: true });`, ""},
		{"cors-origin-regex-unanchored", `declare const app: any; app.enableCors({ origin: /example\.com$/, credentials: true });`, evidence.OriginPatternAdmitsOtherHosts},
		{"cors-origin-regex-unanchored", `declare const app: any; app.enableCors({ origin: (origin: any, done: any) => done(null, /example\.com$/.test(origin)), credentials: true });`, evidence.OriginPatternAdmitsOtherHosts},
		// A look-alike host gains nothing from analytics, a block list, or an address the setting holds as a pattern.
		{"cors-origin-regex-unanchored", `declare const track: any; export function visit(origin: string) { if (/example\.com/.test(origin)) track('internal'); }`, ""},
		{"cors-origin-regex-unanchored", `export function options(origin: string) { if (/example\.com/.test(origin)) throw new Error('blocked'); return { origin, credentials: true }; }`, ""},
		{"cors-origin-regex-unanchored", `declare const process: any; export function options(origin: string) { const allowed = new RegExp(process.env.CORS_ORIGIN); return { origin: allowed.test(origin), credentials: true }; }`, ""},
		{"cors-credentials-any-origin", `declare const app: any; declare const cors: any; app.enableCors({ origin: true, credentials: true });`, evidence.AnyOriginReflectedWithCredentials},
		{"cors-credentials-any-origin", `declare const app: any; declare const isDev: boolean; if (isDev) app.enableCors({ origin: true, credentials: true });`, ""},
		{"error-stack-in-response", responses + `declare const profile: any; res.send(profile.stack);`, ""},
		{"error-stack-in-response", `import errorhandler from 'errorhandler'; declare const app: any; app.use(errorhandler());`, evidence.ErrorStackInResponse},
	} {
		got := confirmations(t, test.rule, "/// <reference lib=\"dom\" />\n"+test.source)
		if !slices.Equal(got, []string{test.want}) {
			t.Errorf("%s: reasons %q, want %q", test.source, got, test.want)
		}
	}
}

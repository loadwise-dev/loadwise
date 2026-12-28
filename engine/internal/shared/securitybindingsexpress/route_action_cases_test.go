package securitybindingsexpress

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// routeActionCase is a route file whose action the TypeScript hasUnguardedWrite reports (finding) or not.
// The expectation comes from `node dist/bin/loadwise.js sec --json --all-findings` (server-action-missing-auth) on
// the same files.
type routeActionCase struct {
	name    string
	path    string
	source  string
	finding bool
}

var routeActionCases = []routeActionCase{
	{name: "plain", path: "/repo/app/routes/plain.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await db.user.deleteMany({}); return null; }
`},
	{name: "auth-before", path: "/repo/app/routes/auth-before.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await requireUser(request); await db.user.deleteMany({}); return null; }
`},
	{name: "auth-after", path: "/repo/app/routes/auth-after.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await db.user.deleteMany({}); await requireUser(request); return null; }
`},
	{name: "auth-not-awaited", path: "/repo/app/routes/auth-not-awaited.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { requireUser(request); await db.user.deleteMany({}); return null; }
`},
	{name: "if-one-branch", path: "/repo/app/routes/if-one-branch.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { if (request.x) { await requireUser(request); } await db.user.deleteMany({}); return null; }
`},
	{name: "if-both-branches", path: "/repo/app/routes/if-both-branches.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { if (request.x) { await requireUser(request); } else { await requireSession(request); } await db.user.deleteMany({}); return null; }
`},
	{name: "early-throw", path: "/repo/app/routes/early-throw.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { const u = await getSession(request); if (!u) throw redirect('/login'); await db.user.deleteMany({}); return null; }
`},
	{name: "early-return", path: "/repo/app/routes/early-return.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { if (!request.ok) return null; await db.user.deleteMany({}); return null; }
`},
	{name: "helper-auth", path: "/repo/app/routes/helper-auth.tsx", finding: false, source: `import { json } from '@remix-run/node';
async function guard(r) { await requireUser(r); }
export async function action({ request }) { await guard(request); await db.user.deleteMany({}); return null; }
`},
	{name: "helper-auth-not-awaited", path: "/repo/app/routes/helper-auth-not-awaited.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function guard(r) { await requireUser(r); }
export async function action({ request }) { guard(request); await db.user.deleteMany({}); return null; }
`},
	{name: "helper-writes", path: "/repo/app/routes/helper-writes.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function wipe() { await db.user.deleteMany({}); }
export async function action() { await wipe(); return null; }
`},
	{name: "helper-writes-guarded", path: "/repo/app/routes/helper-writes-guarded.tsx", finding: false, source: `import { json } from '@remix-run/node';
async function wipe() { await db.user.deleteMany({}); }
export async function action({ request }) { await requireUser(request); await wipe(); return null; }
`},
	{name: "local-guard-throws", path: "/repo/app/routes/local-guard-throws.tsx", finding: false, source: `import { json } from '@remix-run/node';
async function requireUser(r) { if (!r.user) { throw new Error('no'); } return r.user; }
export async function action({ request }) { await requireUser(request); await db.user.deleteMany({}); return null; }
`},
	{name: "local-guard-no-throw", path: "/repo/app/routes/local-guard-no-throw.tsx", finding: true, source: `import { json } from '@remix-run/node';
function requireUser(r) { return r.user; }
export async function action({ request }) { requireUser(request); await db.user.deleteMany({}); return null; }
`},
	{name: "ternary", path: "/repo/app/routes/ternary.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { request.x ? await requireUser(request) : await requireSession(request); await db.user.deleteMany({}); return null; }
`},
	{name: "ternary-one", path: "/repo/app/routes/ternary-one.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { request.x ? await requireUser(request) : null; await db.user.deleteMany({}); return null; }
`},
	{name: "switch-default-auth", path: "/repo/app/routes/switch-default-auth.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { switch (request.k) { case 'a': await requireUser(request); break; default: await requireUser(request); } await db.user.deleteMany({}); return null; }
`},
	{name: "switch-no-default", path: "/repo/app/routes/switch-no-default.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { switch (request.k) { case 'a': await requireUser(request); break; case 'b': await requireUser(request); break; } await db.user.deleteMany({}); return null; }
`},
	{name: "switch-write-in-case", path: "/repo/app/routes/switch-write-in-case.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { switch (request.k) { case 'a': await db.user.deleteMany({}); break; default: break; } return null; }
`},
	{name: "switch-fallthrough", path: "/repo/app/routes/switch-fallthrough.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { switch (request.k) { case 'a': case 'b': await requireUser(request); default: await db.user.deleteMany({}); } return null; }
`},
	{name: "try-auth", path: "/repo/app/routes/try-auth.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { try { await requireUser(request); } catch (e) { throw e; } await db.user.deleteMany({}); return null; }
`},
	{name: "try-catch-swallow", path: "/repo/app/routes/try-catch-swallow.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { try { await requireUser(request); } catch (e) { console.log(e); } await db.user.deleteMany({}); return null; }
`},
	{name: "try-finally-write", path: "/repo/app/routes/try-finally-write.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { try { await requireUser(request); } finally { await db.user.deleteMany({}); } return null; }
`},
	{name: "for-loop", path: "/repo/app/routes/for-loop.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { for (const id of request.ids) { await requireUser(request); await db.user.deleteMany({}); } return null; }
`},
	{name: "for-continue", path: "/repo/app/routes/for-continue.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { for (let i = 0; i < 3; i++) { if (i === 1) continue; await requireUser(request); } await db.user.deleteMany({}); return null; }
`},
	{name: "while-loop", path: "/repo/app/routes/while-loop.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { while (request.more) { await requireUser(request); } await db.user.deleteMany({}); return null; }
`},
	{name: "do-while-cond-auth", path: "/repo/app/routes/do-while-cond-auth.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { do { request.n++; } while (isAdmin(request)); await db.user.deleteMany({}); return null; }
`},
	{name: "do-while-body-auth", path: "/repo/app/routes/do-while-body-auth.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { do { await requireUser(request); } while (request.more); await db.user.deleteMany({}); return null; }
`},
	{name: "do-break", path: "/repo/app/routes/do-break.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { do { if (request.x) break; await requireUser(request); } while (request.more); await db.user.deleteMany({}); return null; }
`},
	{name: "labeled-continue", path: "/repo/app/routes/labeled-continue.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { outer: do { do { if (request.x) continue outer; await requireUser(request); } while (request.a); } while (request.b); await db.user.deleteMany({}); return null; }
`},
	{name: "logical-and-auth", path: "/repo/app/routes/logical-and-auth.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { (await requireUser(request)) && request.x; await db.user.deleteMany({}); return null; }
`},
	{name: "logical-or-write", path: "/repo/app/routes/logical-or-write.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { request.x || (await requireUser(request)); await db.user.deleteMany({}); return null; }
`},
	{name: "logical-assign", path: "/repo/app/routes/logical-assign.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { let u = null; u ??= await requireUser(request); await db.user.deleteMany({}); return null; }
`},
	{name: "bool-auth-if", path: "/repo/app/routes/bool-auth-if.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { if (!isAdmin(request)) { return null; } await db.user.deleteMany({}); return null; }
`},
	{name: "bool-auth-throw", path: "/repo/app/routes/bool-auth-throw.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { if (!isAdmin(request)) { throw new Error('x'); } await db.user.deleteMany({}); return null; }
`},
	{name: "transaction-callback", path: "/repo/app/routes/transaction-callback.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await prisma.$transaction(async (tx) => { await tx.user.deleteMany({}); }); return null; }
`},
	{name: "transaction-guarded", path: "/repo/app/routes/transaction-guarded.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await requireUser(request); await prisma.$transaction(async (tx) => { await tx.user.deleteMany({}); }); return null; }
`},
	{name: "drizzle", path: "/repo/app/routes/drizzle.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await db.update(users).set({ a: 1 }).where(eq(users.id, 1)); return null; }
`},
	{name: "knex-del", path: "/repo/app/routes/knex-del.tsx", finding: true, source: `import { json } from '@remix-run/node';
import knex from 'knex';
export async function action({ request }) { await knex('t').where({ id: 1 }).del(); return null; }
`},
	{name: "where-write", path: "/repo/app/routes/where-write.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await prisma.user.update({ where: { id: 1 }, data: {} }); return null; }
`},
	{name: "map-delete-not-write", path: "/repo/app/routes/map-delete-not-write.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { const m = new Map(); m.delete('a'); return null; }
`},
	{name: "foreach-callback", path: "/repo/app/routes/foreach-callback.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { request.ids.forEach(async (id) => { await db.user.deleteOne({ id }); }); return null; }
`},
	{name: "array-from", path: "/repo/app/routes/array-from.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { Array.from(request.ids, (id) => db.user.deleteOne({ id })); return null; }
`},
	{name: "promise-then", path: "/repo/app/routes/promise-then.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { requireUser(request).then(() => db.user.deleteOne({})); return null; }
`},
	{name: "queue-microtask", path: "/repo/app/routes/queue-microtask.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { queueMicrotask(() => { db.user.deleteOne({}); }); return null; }
`},
	{name: "default-param", path: "/repo/app/routes/default-param.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function w(a = db.user.deleteMany({})) { return a; }
export async function action({ request }) { await w(); return null; }
`},
	{name: "default-param-given", path: "/repo/app/routes/default-param-given.tsx", finding: false, source: `import { json } from '@remix-run/node';
async function w(a = db.user.deleteMany({})) { return a; }
export async function action({ request }) { await w(1); return null; }
`},
	{name: "object-param", path: "/repo/app/routes/object-param.tsx", finding: false, source: `import { json } from '@remix-run/node';
async function w({ a = db.user.deleteMany({}) }) { return a; }
export async function action({ request }) { await w({ a: 1 }); return null; }
`},
	{name: "object-param-missing", path: "/repo/app/routes/object-param-missing.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function w({ a = db.user.deleteMany({}) }) { return a; }
export async function action({ request }) { await w({ b: 1 }); return null; }
`},
	{name: "object-param-proto", path: "/repo/app/routes/object-param-proto.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function w({ toString = db.user.deleteMany({}) }) { return toString; }
export async function action({ request }) { await w({ x: 1 }); return null; }
`},
	{name: "class-new", path: "/repo/app/routes/class-new.tsx", finding: true, source: `import { json } from '@remix-run/node';
class Svc { constructor() { db.user.deleteMany({}); } }
export async function action() { new Svc(); return null; }
`},
	{name: "class-field-init", path: "/repo/app/routes/class-field-init.tsx", finding: true, source: `import { json } from '@remix-run/node';
class Svc { x = db.user.deleteMany({}); constructor() {} }
export async function action() { new Svc(); return null; }
`},
	{name: "wrapper-identity", path: "/repo/app/routes/wrapper-identity.tsx", finding: true, source: `import { json } from '@remix-run/node';
const wrap = (fn) => fn;
export const action = wrap(async ({ request }) => { await db.user.deleteMany({}); return null; });
`},
	{name: "wrapper-opaque", path: "/repo/app/routes/wrapper-opaque.tsx", finding: false, source: `import { json } from '@remix-run/node';
export const action = withAuth(async ({ request }) => { await db.user.deleteMany({}); return null; });
`},
	{name: "const-arrow", path: "/repo/app/routes/const-arrow.tsx", finding: true, source: `import { json } from '@remix-run/node';
export const action = async ({ request }) => { await db.user.deleteMany({}); return null; };
`},
	{name: "export-specifier", path: "/repo/app/routes/export-specifier.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function act({ request }) { await db.user.deleteMany({}); return null; }
export { act as action };
`},
	{name: "generator-helper", path: "/repo/app/routes/generator-helper.tsx", finding: false, source: `import { json } from '@remix-run/node';
async function* g() { await db.user.deleteMany({}); }
export async function action() { g(); return null; }
`},
	{name: "async-helper-sync-call", path: "/repo/app/routes/async-helper-sync-call.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function h() { await db.user.deleteMany({}); }
export async function action() { h(); return null; }
`},
	{name: "optional-call", path: "/repo/app/routes/optional-call.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { await requireUser?.(request); await db.user.deleteMany({}); return null; }
`},
	{name: "module-let-value", path: "/repo/app/routes/module-let-value.tsx", finding: true, source: `import { json } from '@remix-run/node';
let helper = async () => { await db.user.deleteMany({}); };
export async function action() { await helper(); return null; }
`},
	{name: "module-let-reassigned", path: "/repo/app/routes/module-let-reassigned.tsx", finding: true, source: `import { json } from '@remix-run/node';
let helper = async () => {};
helper = async () => { await db.user.deleteMany({}); };
export async function action() { await helper(); return null; }
`},
	{name: "object-method", path: "/repo/app/routes/object-method.tsx", finding: true, source: `import { json } from '@remix-run/node';
const svc = { async wipe() { await db.user.deleteMany({}); } };
export async function action() { await svc.wipe(); return null; }
`},
	{name: "object-method-escaped", path: "/repo/app/routes/object-method-escaped.tsx", finding: false, source: `import { json } from '@remix-run/node';
const svc = { async wipe() { await db.user.deleteMany({}); } };
const other = svc;
export async function action() { await svc.wipe(); return null; }
`},
	{name: "middleware-export", path: "/repo/app/routes/middleware-export.tsx", finding: true, source: `import { json } from '@remix-run/node';
import { redirect } from 'react-router';
export const middleware = [authMw];
export async function action({ request }) { await db.user.deleteMany({}); return null; }
`},
	{name: "recursive-helper", path: "/repo/app/routes/recursive-helper.tsx", finding: true, source: `import { json } from '@remix-run/node';
async function a(n) { if (n) await a(n - 1); await db.user.deleteMany({}); }
export async function action() { await a(3); return null; }
`},
	{name: "catch-write", path: "/repo/app/routes/catch-write.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { try { await requireUser(request); } catch { await db.user.deleteMany({}); } return null; }
`},
	{name: "await-auth-conditional-write", path: "/repo/app/routes/await-auth-conditional-write.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { const user = await requireUser(request); if (user.admin) { await db.user.deleteMany({}); } return null; }
`},
	{name: "svelte-locals-guard", path: "/repo/src/routes/svelte-locals-guard/+page.server.ts", finding: false, source: `export const actions = { default: async ({ locals }) => { if (!locals.user) { throw error(401); } await db.user.deleteMany({}); } };`},
	{name: "svelte-no-guard", path: "/repo/src/routes/svelte-no-guard/+page.server.ts", finding: true, source: `export const actions = { default: async ({ locals }) => { await db.user.deleteMany({}); } };`},
	{name: "svelte-locals-alias", path: "/repo/src/routes/svelte-locals-alias/+page.server.ts", finding: false, source: `export const actions = { default: async (event) => { const { user } = event.locals; await db.user.deleteMany({}); } };`},
	{name: "svelte-locals-helper", path: "/repo/src/routes/svelte-locals-helper/+page.server.ts", finding: false, source: `async function check(l) { if (!l.session) { throw error(401); } }
export const actions = { default: async ({ locals }) => { await check(locals); await db.user.deleteMany({}); } };`},
	{name: "svelte-locals-write-target", path: "/repo/src/routes/svelte-locals-write-target/+page.server.ts", finding: true, source: `export const actions = { default: async ({ locals }) => { locals.user = null; await db.user.deleteMany({}); } };`},
	{name: "svelte-nullish-check", path: "/repo/src/routes/svelte-nullish-check/+page.server.ts", finding: false, source: `export const actions = { default: async ({ locals }) => { if (locals.user == null) { throw error(401); } await db.user.deleteMany({}); } };`},
	{name: "svelte-typeof-check", path: "/repo/src/routes/svelte-typeof-check/+page.server.ts", finding: false, source: `export const actions = { default: async ({ locals }) => { const session = locals.session; if (typeof session === 'undefined') { throw error(401); } await db.user.deleteMany({}); } };`},
	{name: "array-hole", path: "/repo/app/routes/array-hole.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { const [, body] = request.parts; await db.user.deleteMany({ where: { body } }); return null; }
`},
	{name: "array-hole-guarded", path: "/repo/app/routes/array-hole-guarded.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { const [, user] = await Promise.all([request.text(), requireUser(request)]); await db.user.deleteMany({ where: { user } }); return null; }
`},
	{name: "array-nested-holes", path: "/repo/app/routes/array-nested-holes.tsx", finding: false, source: `import { json } from '@remix-run/node';
export async function action({ request }) { const [, [, inner], , ...rest] = request.parts; await requireUser(request); await db.user.deleteMany({ where: { inner, rest } }); return null; }
`},
	{name: "array-hole-rest", path: "/repo/app/routes/array-hole-rest.tsx", finding: true, source: `import { json } from '@remix-run/node';
export async function action({ request }) { const [, ...rest] = request.parts; await db.user.deleteMany({ where: { rest } }); await requireUser(request); return null; }
`},
}

// routeAction finds the action the route rule hands to hasUnguardedWrite: the Remix `action` export, or the SvelteKit
// `actions.default` handler.
func routeAction(t *testing.T, routeCase routeActionCase, file *ast.SourceFile, program *compiler.Program) ActionFunction {
	t.Helper()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	exports := RouteExports(file)
	if strings.HasSuffix(routeCase.path, "+page.server.ts") {
		value, found := exports.Get("actions")
		if !found {
			t.Fatalf("%s: no actions export", routeCase.name)
		}
		object := ResolveRouteValue(value, typeChecker, true, nil)
		property, unknown := coresyntaxast.EffectiveProperty(object, "default", nil, 0)
		if property == nil || unknown || !ast.IsPropertyAssignment(property) {
			t.Fatalf("%s: no default action", routeCase.name)
		}
		return ResolveRouteValue(property.Initializer(), typeChecker, true, nil)
	}
	value, found := exports.Get("action")
	if !found {
		t.Fatalf("%s: no action export", routeCase.name)
	}
	return ResolveRouteValue(value, typeChecker, true, nil)
}

func TestHasUnguardedWriteMatchesTypeScript(t *testing.T) {
	files := map[string]string{}
	var roots []string
	for _, routeCase := range routeActionCases {
		files[routeCase.path] = routeCase.source
		roots = append(roots, routeCase.path)
	}
	fileSystem := bundled.WrapFS(vfstest.FromMap(files, true))
	host := compiler.NewCompilerHost("/repo", fileSystem, bundled.LibPath(), nil, nil)
	options := tsoptions.NewParsedCommandLine(
		&core.CompilerOptions{Lib: []string{"lib.es2022.d.ts"}, StrictNullChecks: core.TSTrue, Strict: core.TSTrue, AllowJs: core.TSTrue},
		roots,
		tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"},
	)
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	for _, routeCase := range routeActionCases {
		file := program.GetSourceFile(routeCase.path)
		action := routeAction(t, routeCase, file, program)
		if !RouteActionValuesActionFunction(action) {
			if routeCase.finding {
				t.Errorf("%s: the action did not resolve to a function, but the TypeScript engine reports a finding", routeCase.name)
			}
			continue
		}
		result := HasUnguardedWrite(action, typeChecker)
		if reported := result.Unguarded || result.BudgetExhausted; reported != routeCase.finding {
			t.Errorf("%s: HasUnguardedWrite = %+v, the TypeScript engine reports a finding: %v", routeCase.name, result, routeCase.finding)
		}
	}
}

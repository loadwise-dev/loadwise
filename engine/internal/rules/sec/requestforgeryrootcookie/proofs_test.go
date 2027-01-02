package requestforgeryrootcookie_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	_ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/depsexposure"
	. "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/requestforgeryrootcookie"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const proofTypes = `declare module 'express' { interface Req { query: any; body: any } interface Res { cookie(name: string, value: any, options?: object): void } export type Request = Req; export type Response = Res; export default function express(): { get(path: string, handler: (req: Req, res: Res) => any): void; get(path: string, guard: any, handler: (req: Req, res: Res) => any): void; route(options: object): void }; }
declare module 'axios' { interface Client { get(url: string, options?: object): Promise<any>; post(url: string, data?: any, options?: object): Promise<any>; create(options?: object): Client } const axios: Client; export default axios; }
declare module 'fastify' { interface FastifyReply { cookie(name: string, value: any): void } export type { FastifyReply }; }`

const proofHead = `import express from 'express';
import axios from 'axios';
import type { Request, Response } from 'express';
const app = express();
declare function allowed(url: unknown): boolean; declare function agents(url: string): object;
declare const store: { save(value: unknown): void };
`

// securityCheck builds the context a scan hands these checks; their registration lives in a package of its own.
func securityCheck(check func(*ast.Node, *model.SecurityRuleContext)) func(*rule.Context, *ast.Node) {
	return func(context *rule.Context, node *ast.Node) {
		check(node, &model.SecurityRuleContext{
			Context:     context,
			Taint:       *taintcall.CreateTaint(context.Program.TS),
			LibraryCall: func(call *ast.Node) *model.LibraryCall { return securitybindings.LibraryCall(call, context) },
		})
	}
}

// checkProof runs check over source and expects the proof exactly on lines marked `// proven`.
func checkProof(t *testing.T, check func(*rule.Context, *ast.Node), proofRule, reason, source string) {
	t.Helper()
	sec.LinkFileTestSourceReason(func(*rule.Context) string { return "" })
	project := testprogram.New(t, map[string]string{"types.d.ts": proofTypes, "app.ts": proofHead + source})
	checks := map[rule.Hook][]*rule.Entry{sec.HookCall: {{Hook: sec.HookCall, Name: "proof", Rules: []string{proofRule}, Node: check}}}
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "app.ts"), "sec")
	sec.AnalyzeWith(checks)(context)
	proven := map[int]bool{}
	for _, finding := range context.Findings() {
		if finding.String("ruleId") == proofRule && finding.String("confidenceReason") == reason && finding.String("contextualReason") == "" {
			proven[finding.Line()] = true
		}
	}
	for index, line := range strings.Split(proofHead+source, "\n") {
		if proven[index+1] != strings.HasSuffix(line, "// proven") {
			t.Errorf("line %d %q: proven = %t", index+1, line, proven[index+1])
		}
	}
}

func TestUncheckedRequestHostProof(t *testing.T) {
	checkProof(t, securityCheck(CheckRequestUrl), "ssrf-request-url", evidence.UncheckedRequestHost, `
app.get('/a', async (req, res) => { await fetch(req.query.url) }) // proven
app.get('/b', async (req, res) => { if (req.body.url !== undefined) { const url = req.body.url; if (url.match(/x/)) store.save(1); await fetch(url) } }) // proven
app.get('/c', async (req, res) => { const { region } = req.query; let zone; if (region === 'us') { zone = 'com' } else { zone = region }
  await fetch('https://api.example.' + zone) // proven
})
app.get('/j', async (req, res) => { const { code, host } = req.query; if (host && typeof host !== 'string') return; const query = String(code)
  await fetch(`+"`"+`https://${host}/token?${query}`+"`"+`) // proven
})
app.get('/d', async (req, res) => { const url = req.query.url; if (!allowed(url)) return; await fetch(url) })
app.get('/e', async (req, res) => { if (!allowed(req.body.url)) return; await fetch(req.body.url) })
app.get('/f', async (req, res) => { const url = req.query.url; if (url.startsWith('https://api.example.com/')) await fetch(url) })
app.get('/g', async (req, res) => { const url = req.query.url; await fetch(url, { ...agents(url) }) })
app.get('/h', async (req, res) => { const url = req.query.url; await fetch(url, { dispatcher: agents('') } as any) })
function base(host: string) { return 'https://api.' + host }
app.get('/k', async (req, res) => { const host = req.query.host; await fetch(base(host)) // proven
  await fetch(base(host) + '/x') // proven
})
async function load(url: string) { await fetch(url) }
app.get('/i', async (req, res) => { await load(req.query.url) })
`)
}

// Every check here keeps the caller from picking the host, so none of these requests is proven.
func TestUncheckedRequestHostProofDeclinesSafeCode(t *testing.T) {
	checkProof(t, securityCheck(CheckRequestUrl), "ssrf-request-url", evidence.UncheckedRequestHost, `
const HOSTS: Record<string, string> = { eu: 'https://eu.example.com' }; const HOST = 'https://api.example.com';
app.get('/path', async (req, res) => { await fetch('https://api.example.com/' + req.query.path) })
app.get('/query', async (req, res) => { await fetch(`+"`${HOST}/items?id=${req.query.id}`"+`) })
app.get('/configured', async (req, res) => { await fetch(process.env.API_URL + '/items/' + req.params.id) })
app.get('/map', async (req, res) => { await fetch(HOSTS[req.query.region]) })
app.get('/map2', async (req, res) => { const base = HOSTS[req.query.region] ?? HOST; await fetch(base + '/items?q=' + req.query.q) })
app.get('/receiver', async (req, res) => { const url = req.query.url; const trusted = url.startsWith(HOST + '/'); if (!trusted) return; await fetch(url) })
app.get('/derived', async (req, res) => { const url = req.query.url; const host = url.split('/')[2]; if (host !== 'api.example.com') return; await fetch(url) })
app.get('/closure', async (req, res) => { const url = req.query.url; const isOwn = () => url.startsWith(HOST + '/'); if (!isOwn()) return; await fetch(url) })
app.get('/flag', async (req, res) => { const url = req.query.url; let own = false; for (const host of Object.values(HOSTS)) if (url.startsWith(host + '/')) own = true; if (!own) return; await fetch(url) })
app.get('/switch', async (req, res) => { const url = req.query.url; switch (url) { case HOST: await fetch(url) } })
app.get('/ternary', async (req, res) => { const url = req.query.url; await fetch(url === HOST ? url : HOST) })
app.get('/and', async (req, res) => { const url = req.query.url; url === HOST && await fetch(url) })
app.get('/pick', async (req, res) => { const url = req.query.url; let target = HOST; if (url === 'https://b.example.com') target = url; await fetch(target) })
app.get('/reset', async (req, res) => { let url = req.query.url; if (!url.startsWith(HOST + '/')) url = HOST; await fetch(url) })
app.get('/inline', async (req, res) => { await fetch(assertOwn(req.query.url)) })
function assertOwn(url: string) { if (!url.startsWith(HOST)) throw new Error('no'); return url }
app.get('/body', async (req, res) => { const url = req.body.url; if (!allowed(req.body)) return; await fetch(url) })
app.get('/optional', async (req, res) => { if (!allowed(req.query?.url)) return; await fetch(req.query.url) })
app.get('/request', async (req, res) => { validateRequest(req); await fetch(req.query.url) })
declare function validateRequest(req: unknown): void; declare function ownHostOnly(req: any, res: any, next: any): void;
app.get('/parsed', async (req, res) => { const target = new URL(req.query.url); if (target.hostname !== 'api.example.com') return; await fetch(target.href) })
app.get('/parsed2', async (req, res) => { const target = new URL(req.query.url); target.host = 'api.example.com'; target.protocol = 'https:'; await fetch(target) })
app.get('/parsed3', async (req, res) => { const { protocol, hostname } = new URL(req.query.url); if (protocol !== 'https:' || hostname !== 'api.example.com') return; await fetch(req.query.url) })
app.get('/guarded', ownHostOnly, async (req, res) => { await fetch(req.query.url) })
app.route({ url: '/schema', schema: { query: { url: { enum: [HOST] } } }, handler: async (req: Request, res: Response) => { await fetch(req.query.url) } })
app.get('/named', ownHostOnly, named)
async function named(req: Request, res: Response) { await fetch(req.query.url) }
async function dispatch(req: Request, res: Response) { if (!allowed(req.query.url)) return; await inner(req, res) }
async function inner(req: Request, res: Response) { await fetch(req.query.url) }
const filtered = axios.create({ httpsAgent: agents(''), httpAgent: agents('') });
app.get('/client', async (req, res) => { await filtered.get(req.query.url) })
app.get('/options', async (req, res) => { await axios.get(req.query.url, agents('')) })
app.get('/member', async (req, res) => { const host = req.query.host; if (!(host in HOSTS)) return; await fetch('https://' + host + '/x') })
app.get('/nomatch', async (req, res) => { const url = req.query.url; if (url.match(/^https:\/\/api\.example\.com\//) === null) return; await fetch(url) })
app.get('/letters', async (req, res) => { const shop = req.query.shop.replace(/[^a-z0-9-]/g, ''); await fetch(`+"`https://${shop}.example.com/x`"+`) })
app.get('/port', async (req, res) => { const port = Number(req.query.port); await fetch(`+"`http://localhost:${port}/health`"+`) })
app.get('/encoded', async (req, res) => { await fetch('https://' + encodeURIComponent(req.query.shop) + '.example.com/x') })
app.get('/schema2', async (req, res) => { const { url } = schema.parse(req.query); await fetch(url) })
app.get('/schema3', async (req, res) => { const result = schema.safeParse(req.body); if (!result.success) return; await fetch(req.body.url) })
declare const schema: { parse(value: unknown): any; safeParse(value: unknown): any };
app.get('/denied', async (req, res) => { const url = req.query.url; let address = ''; try { address = new URL(url).hostname } catch { return } if (address !== 'api.example.com') return; await fetch(url) })
app.get('/awaited', async (req, res) => { const url = req.query.url; await allowed(new URL(url).hostname); await fetch(url) })
app.get('/late', async (req, res) => { const { url } = req.query; if (url) { if (!url.startsWith(HOST + '/')) { throw new Error('no') } await fetch(url) } })
async function clientSide(request: { query: { url: string } }) { return fetch(request.query.url) }
app.get('/proxy', async (req, res) => { await axios.get(req.query.url, { proxy: { host: 'egress' } }) })
`)
}

// Small rewrites of a real forgery stay proven.
func TestUncheckedRequestHostProofKeepsVariations(t *testing.T) {
	checkProof(t, securityCheck(CheckRequestUrl), "ssrf-request-url", evidence.UncheckedRequestHost, `
app.get('/parsed', async (req, res) => { const target = new URL(req.query.url); await fetch(target) }) // proven
app.get('/logged', async (req, res) => { const url = req.body.url; console.log('loading', url); await fetch(url) }) // proven
app.get('/scheme', async (req, res) => { let url = req.query.url; if (!url.startsWith('http')) url = 'https://' + url; await fetch(url) }) // proven
app.get('/alias', async (req, res) => { const region = req.query.region; const zone = region === 'us' ? 'com' : region; await fetch('https://api.example.' + zone) }) // proven
app.get('/default', async (req, res) => { let url = req.query.url; if (!url) url = 'https://api.example.com'; await fetch(url) }) // proven
app.get('/param', async (req, res) => { const host = req.params.host; await fetch(`+"`https://${host}/status`"+`) }) // proven
app.get('/signed-in', requireAuth, async (req, res) => { await fetch(req.query.url) }) // proven
declare const requireAuth: any;
app.get('/wellformed', async (req, res) => { const { url } = req.query; try { new URL(url) } catch { return } await fetch(url) }) // proven
app.get('/wrapped', requireAuth((req: Request, res: Response) => fetch(req.query.url))) // proven
app.get('/empty', async (req, res) => { if (!req.body.url || req.body.url === '') return; await fetch(req.body.url, { method: 'POST', headers: { a: 'b' } }) }) // proven
app.get('/post', async (req, res) => { await axios.post(req.body.callback, { done: true }) }) // proven
app.get('/post2', async (req, res) => { const result = store; await axios.post(req.body.callback, result) }) // proven
app.get('/twice', async (req, res) => { const url = req.query.url; const first = await fetch(url); if (!first.ok) return; // proven
  await fetch(url) // proven
})
`)
}

func TestBareCredentialCookieProof(t *testing.T) {
	checkProof(t, cookieCheck(t), "cookie-missing-security-flags", evidence.BareCredentialCookie, `
declare const token: string;
app.get('/a', (req, res) => { res.cookie('token', token) }) // proven
app.get('/b', (req, res) => { res.cookie('token', token, { httpOnly: false }) })
app.get('/c', (req, res) => { res.cookie('session_status', 'active') })
app.get('/d', (req, res) => { res.cookie('csrfToken', token) })
app.get('/e', (req, res) => { res.cookie('theme', req.query.theme) })
`)
}

func TestBareCredentialCookieProofDeclinesSafeCode(t *testing.T) {
	checkProof(t, cookieCheck(t), "cookie-missing-security-flags", evidence.BareCredentialCookie, `
import type { FastifyReply } from 'fastify';
declare const token: string; declare const session: { language: string; access: string }; declare const expiry: number; declare const cartToken: string;
const CLEARED = '';
app.get('/locale', (req, res) => { res.cookie('locale', session.language) })
app.get('/consent', (req, res) => { res.cookie('access_consent', String(req.query.consent)) })
app.get('/marker', (req, res) => { res.cookie('isAuth', token ? '1' : '0') })
app.get('/auth', (req, res) => { res.cookie('auth', !!token) })
app.get('/expiry', (req, res) => { res.cookie('token_expiry', expiry) })
app.get('/level', (req, res) => { res.cookie('access_level', session.access) })
app.get('/expires', (req, res) => { res.cookie('session_expires', req.query.at) })
app.get('/cart', (req, res) => { res.cookie('cart_token', cartToken) })
app.get('/clear', (req, res) => { res.cookie('token', CLEARED) })
app.get('/csrf', (req, res) => { const token = (req as any).csrfToken(); res.cookie('token', token) })
app.get('/csrf2', (req, res) => { res.cookie('token', (req as any).csrfToken()) })
app.get('/csrf3', (req, res) => { const csrfToken = req.query.x; res.cookie('request_token', csrfToken) })
async function adonis({ response }: any) { response.cookie('token', token) }
async function fastify(req: unknown, res: FastifyReply) { res.cookie('token', token) }
async function reply(req: unknown, reply: any) { reply.cookie('token', token) }
`)
}

func TestBareCredentialCookieProofKeepsVariations(t *testing.T) {
	checkProof(t, cookieCheck(t), "cookie-missing-security-flags", evidence.BareCredentialCookie, `
declare const user: { id: string; refreshToken: string }; declare function sign(user: object): string; declare const jwt: string;
const SESSION_COOKIE = 'session_id';
app.get('/a', (req, res) => { res.cookie('access_token', sign(user)) }) // proven
app.get('/b', (req, res) => { res.cookie('refreshToken', user.refreshToken) }) // proven
app.get('/c', (req, res) => { res.cookie(SESSION_COOKIE, user.id) }) // proven
app.get('/d', (req, res) => { (res as any).status(200).cookie('jwt', jwt).send() }) // proven
function login(req: Request, res: Response) { res.cookie('sid', user.id) } // proven
function loose(req: any, res: any) { res.cookie('token', sign(user)) } // proven
function untyped(req, res) { res.cookie('token', sign(user)) } // proven
`)
}

func cookieCheck(t *testing.T) func(*rule.Context, *ast.Node) {
	t.Helper()
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	entries := rule.Entries(sec.HookCall)
	return entries[slices.IndexFunc(entries, func(entry *rule.Entry) bool { return entry.Name == "exposure/cookies#checkCall" })].Node
}

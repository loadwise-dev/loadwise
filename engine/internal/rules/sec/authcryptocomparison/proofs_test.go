package authcryptocomparison_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

const expressTypes = `export interface Request { body: any; query: Record<string, string> }
export interface Response { send(body: unknown): Response }
export interface Router { get(path: string, handler: (req: Request, res: Response) => unknown): Router }
declare function express(): Router; export default express;`

const proofTypes = `declare module 'jsonwebtoken' { export function sign(payload: any, key: any, options?: object): string; export function verify(token: string, key: any, options?: any): any; }
declare module 'sdk' { export const SELF_TOKEN: any; }
declare module 'crypto' { export function createHash(name: string): { update(value: any): any; digest(encoding: string): string }; }
declare const process: { env: Record<string, string> };`

const proofHead = `import { sign, verify } from 'jsonwebtoken';
import { createHash } from 'crypto';
declare const token: string; declare const secret: string; declare const user: { id: string; token: string };
`

// check runs the registered check over source and returns its unsuppressed findings of proofRule by line.
func check(t *testing.T, name string, hook rule.Hook, proofRule, source, manifest string) map[int]*rule.Finding {
	t.Helper()
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	project := testprogram.New(t, map[string]string{"types.d.ts": proofTypes, "node_modules/express/index.d.ts": expressTypes, "package.json": manifest, "app.ts": proofHead + source})
	checks := map[rule.Hook][]*rule.Entry{}
	for _, entry := range rule.Entries(hook) {
		if entry.Name == name {
			checks[hook] = append(checks[hook], entry)
		}
	}
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "app.ts"), "sec")
	sec.AnalyzeWith(checks)(context)
	found := map[int]*rule.Finding{}
	for _, finding := range context.Findings() {
		if finding.String("ruleId") == proofRule {
			found[finding.Line()] = finding
		}
	}
	return found
}

// checkProof expects the proof exactly on lines marked `// proven`.
func checkProof(t *testing.T, name string, proofRule, reason, source string) {
	t.Helper()
	checkProofIn(t, `{"dependencies":{"jsonwebtoken":"^8.5.1"}}`, name, proofRule, reason, source)
}

func checkProofIn(t *testing.T, manifest, name, proofRule, reason, source string) {
	t.Helper()
	found := check(t, name, sec.HookCall, proofRule, source, manifest)
	for index, line := range strings.Split(proofHead+source, "\n") {
		finding := found[index+1]
		proven := finding != nil && finding.String("confidenceReason") == reason && finding.String("contextualReason") == ""
		if proven != strings.HasSuffix(line, "// proven") {
			t.Errorf("line %d %q: proven = %t", index+1, line, proven)
		}
	}
}

func TestUnexpiringSubjectTokenProof(t *testing.T) {
	checkProof(t, "auth-crypto/jwt#checkJwtSign", "jwt-sign-without-expiry", evidence.UnexpiringSubjectToken, `
export const a = sign({ id: user.id }, secret) // proven
export const b = sign({ mail: user.id, name: 'y' }, secret, { algorithm: 'HS256' }) // proven
export const c = sign({ external_id: user.id }, secret) // proven
export const d = sign({ purpose: 'download', file: 'a' }, secret)
export const e = sign({ id: user.id }, secret, { expiresIn: '1h' })
export const f = sign({ id: user.id, createdAt: 1 }, secret)
declare const file: { id: string }; declare const days: number | undefined; declare const until: number | undefined; declare const defaults: object;
declare const db: { tokens: { create(row: object): Promise<void> } }; declare const response: { json(body: object): void };
export const downloadLink = sign({ id: file.id }, secret)
export const service = sign({ sub: 'billing-service' }, secret)
export const withClaim = sign({ id: user.id, exp: 1 }, secret)
export const maybeClaim = sign({ id: user.id, exp: days ? days : undefined }, secret)
export const ownClaim = sign({ id: user.id, expiresAt: until }, secret)
export const revocable = sign({ id: user.id, jti: 'x' }, secret)
export const spreadOptions = sign({ id: user.id }, secret, { ...defaults })
export const optionalExpiry = sign({ id: user.id }, secret, { expiresIn: days ? '1d' : undefined })
export const typed = sign({ id: user.id, type: 'refresh' }, secret)
export const apiToken = sign({ id: user.id }, secret)
export function createPersonalAccessToken() { return sign({ id: user.id }, secret) }
export function chosenByCaller() {
  const options: any = { algorithm: 'HS256' }
  if (days) options.expiresIn = days
  return sign({ id: user.id }, secret, options)
}
export async function stored() {
  const issued = sign({ id: user.id }, secret)
  await db.tokens.create({ data: { value: issued } })
  user.token = sign({ id: user.id }, secret)
}
export function login() {
  const issued = sign({ id: user.id }, secret) // proven
  response.json({ token: issued })
}
`)
}

func TestUnpinnedPublicKeyProof(t *testing.T) {
	checkProof(t, "auth-crypto/jwt#checkJwtVerify", "jwt-verify-without-algorithms", evidence.UnpinnedPublicKey, `
declare const publicKey: string; declare function getKey(header: object, done: Function): void; declare function readFileSync(path: string): string;
export const a = verify(token, publicKey) // proven
export const b = verify(token, getKey) // proven
export const c = verify(token, secret)
export const d = verify(token, readFileSync('key'))
export const e = verify(token, publicKey, { algorithms: ['RS256'] })
`)
	// Version 9 only accepts the algorithms that fit the key. A range or catalog entry may resolve to it.
	for _, declared := range []string{"^9.0.0", ">=8.0.0", "8 || 9", "catalog:", "*", "latest"} {
		checkProofIn(t, `{"dependencies":{"jsonwebtoken":"`+declared+`"}}`, "auth-crypto/jwt#checkJwtVerify", "jwt-verify-without-algorithms", evidence.UnpinnedPublicKey, `
declare const publicKey: string
export const a = verify(token, publicKey)
`)
	}
	for _, declared := range []string{"8", "0.4.0", "~7.1", "8.x"} {
		checkProofIn(t, `{"dependencies":{"jsonwebtoken":"`+declared+`"}}`, "auth-crypto/jwt#checkJwtVerify", "jwt-verify-without-algorithms", evidence.UnpinnedPublicKey, `
declare const publicKey: string
export const a = verify(token, publicKey) // proven
`)
	}
}

func TestBrokenPasswordDigestProof(t *testing.T) {
	checkProof(t, "auth-crypto/hashing#checkWeakPasswordHash", "weak-password-hash", evidence.BrokenPasswordDigest, `
const hash = (value: string) => createHash('md5').update(value).digest('hex')
declare const password: string; declare const config: string;
export const a = createHash('md5').update(password).digest('hex') // proven
export const b = createHash('SHA-1').update(password).digest('hex') // proven
export const c = hash(password) // proven
export const d = createHash('sha256').update(password).digest('hex')
export const passwordCacheKey = createHash('md5').update(config).digest('hex')
declare const email: string; declare const cache: { get(key: string): string }; declare const bcrypt: { hash(value: string, cost: number): Promise<string> }; declare const row: { legacy: string };
export const avatar = 'https://gravatar.com/avatar/' + createHash('md5').update(email).digest('hex')
export const poolKey = createHash('md5').update(config + password).digest('hex')
export const session = cache.get('login:' + createHash('md5').update(password).digest('hex'))
export const derived = createHash('md5').update(process.env.ADMIN_PASSWORD).digest('hex')
export async function upgrade() {
  if (row.legacy !== createHash('md5').update(password).digest('hex')) return null
  return bcrypt.hash(password, 12)
}
`)
	checkProof(t, "auth-crypto/hashing#checkWeakPasswordHash", "weak-password-hash", evidence.BrokenPasswordDigest, `
declare const password: string; declare function request(url: string): Promise<string>;
export async function isBreached() {
  const digest = createHash('sha1').update(password).digest('hex').toUpperCase()
  const suffixes = await request('https://api.pwnedpasswords.com/range/' + digest.slice(0, 5))
  return suffixes.split('\\n').some((line) => line.startsWith(digest.slice(5, 40)))
}
`)
}

func TestComparisonsThatAuthenticateNothing(t *testing.T) {
	source := `
const CURRENT_USER_TOKEN = '@me'
import { SELF_TOKEN } from 'sdk';
declare const column: { fallback: string }; const SHORT_PASSWORD = 'hunter2'
declare const stored: { secret: string } | undefined;
export function replace(secret: string) {
  if (stored?.secret === secret) return { secret }
  return stored ? { secret, previous: stored.secret } : { secret }
}
export function check(secret: string) {
  if (stored?.secret === secret) return { secret } // reported
  return null
}
export function verdict(secret: string) {
  if (stored?.secret === secret) return { secret, valid: true } // reported
  return { secret, valid: false }
}
import express from 'express';
const app = express();
app.get('/a', (req, res) => req.body.value === CURRENT_USER_TOKEN)
app.get('/d', (req, res) => req.body.value.split(',').filter((entry: string) => entry.trim() !== SELF_TOKEN))
app.get('/e', (req, res) => req.body.value.split(',').map((entry: string) => { if (entry === SELF_TOKEN) return SELF_TOKEN; return 'x' }))
app.get('/f', (req, res) => req.body.value.split(',').some((entry: string) => entry === SELF_TOKEN)) // reported
app.get('/g', (req, res) => column.fallback.includes(SELF_TOKEN) ? 'redacted' : req.body.value === SELF_TOKEN) // reported
app.get('/h', (req, res) => req.body.value === SHORT_PASSWORD) // reported
app.get('/b', (req, res) => { replace(req.body.secret); check(req.body.secret); verdict(req.body.secret) })
app.get('/c', (req, res) => req.body.secret === process.env.API_SECRET) // reported
`
	found := check(t, "auth-crypto/comparison#checkSecretComparison", sec.HookBinary, "secret-compared-non-constant-time", source, "{}")
	for index, line := range strings.Split(proofHead+source, "\n") {
		if (found[index+1] != nil) != strings.HasSuffix(line, "// reported") {
			t.Errorf("line %d %q: reported = %t", index+1, line, found[index+1] != nil)
		}
	}
}

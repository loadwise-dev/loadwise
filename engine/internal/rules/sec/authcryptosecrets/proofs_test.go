package authcryptosecrets_test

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

const proofTypes = `declare module 'https' { export class Agent { constructor(options: object) } export function get(url: string, options: object): void }
declare module 'pg' { export class Pool { constructor(options: object) } }
declare module 'ai' { export function streamText(options: object): any; }
declare module 'next/cache' { export function revalidatePath(path: string): void; export function revalidateTag(tag: string): void; }
declare module 'vm2' { export class NodeVM { constructor(options?: object) } }
declare module 'vm' { export function runInNewContext(code: string, context?: object): any; }
declare module 'env' { const env: { isProduction: boolean; SECURE: string }; export default env; }
declare const process: { env: Record<string, string> };`

// checkProof runs the registered check over source and expects the proof exactly on lines marked `// proven`.
func checkProof(t *testing.T, name string, hook rule.Hook, proofRule, reason, source string) {
	t.Helper()
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	project := testprogram.New(t, map[string]string{"types.d.ts": proofTypes, "node_modules/express/index.d.ts": expressTypes, "app.ts": source})
	checks := map[rule.Hook][]*rule.Entry{}
	for _, entry := range rule.Entries(hook) {
		if entry.Name == name {
			checks[hook] = append(checks[hook], entry)
		}
	}
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "app.ts"), "sec")
	sec.AnalyzeWith(checks)(context)
	proven := map[int]bool{}
	for _, finding := range context.Findings() {

		if finding.String("ruleId") == proofRule && finding.String("confidenceReason") == reason && finding.String("contextualReason") == "" {
			proven[finding.Line()] = true
		}
	}
	for index, line := range strings.Split(source, "\n") {
		if proven[index+1] != strings.HasSuffix(line, "// proven") {
			t.Errorf("line %d %q: proven = %t", index+1, line, proven[index+1])
		}
	}
}

func TestUnconditionalTLSBypassProof(t *testing.T) {
	checkProof(t, "auth-crypto/transport-and-ciphers#checkTlsProperty", sec.HookPropertyAssignment, "tls-verification-disabled", evidence.UnconditionalTLSBypass, `import env from 'env';
declare const url: string; declare const base: object; declare const options: { selfSigned: boolean; ca?: string; mode: string };
const noSsl = env.SECURE === 'off'
export const a = { ssl: { rejectUnauthorized: false } } // proven
export const b = { ssl: env.isProduction && !noSsl ? { rejectUnauthorized: false } : false } // proven
export const c = { tls: url.startsWith('rediss://') ? { rejectUnauthorized: false } : undefined }
export const d = { tls: (process.env.URL || '').startsWith('rediss://') ? { rejectUnauthorized: false } : undefined } // proven
export const e = { ssl: options.ca ? { ca: options.ca } : { rejectUnauthorized: false } }
export const f = { ...base, rejectUnauthorized: false }
export const spread = { ...{ rejectUnauthorized: false }, ...base }
export function g() {
  if (options.mode === 'strict') return { rejectUnauthorized: true }
  return { rejectUnauthorized: false }
}
import { Agent, get } from 'https'; import { Pool } from 'pg';
export const pool = new Pool({ host: process.env.DB_HOST, ssl: { rejectUnauthorized: false } }) // proven
export const remote = new Pool({ connectionString: 'postgres://db.example.com/app', ssl: { rejectUnauthorized: false } }) // proven
export const local = new Pool({ host: 'localhost', ssl: { rejectUnauthorized: false } })
export const localUrl = new Pool({ connectionString: 'postgres://app:pw@127.0.0.1:5432/app', ssl: { rejectUnauthorized: false } })
export const container = new Pool({ host: 'postgres', ssl: { rejectUnauthorized: false } })
export const socket = new Agent({ socketPath: '/var/run/docker.sock', rejectUnauthorized: false })
get('https://localhost:8443/health', { rejectUnauthorized: false })
get('https://api.example.com/health', { rejectUnauthorized: false }) // proven
const localAgent = new Agent({ rejectUnauthorized: false })
get('https://localhost:8443/ready', { agent: localAgent })
export const pinned = new Agent({ rejectUnauthorized: false, checkServerIdentity: () => undefined })
export const optIn = process.env.DB_TLS_INSECURE === '1' ? { rejectUnauthorized: false } : {}
export const optOut = process.env.DB_VERIFY_CERT === 'true' ? {} : { rejectUnauthorized: false }
export const required = (process.env.DATABASE_URL || '').includes('sslmode=require') ? { rejectUnauthorized: false } : {}
export const development = process.env.NODE_ENV !== 'production' ? { rejectUnauthorized: false } : {}
export const production = process.env.NODE_ENV === 'production' ? { rejectUnauthorized: false } : {} // proven
export function h() {
  switch (options.mode) { case 'none': return { rejectUnauthorized: false } }
}
`)
}

func TestManuallyVerifiedPeerIsNotProven(t *testing.T) {
	checkProof(t, "auth-crypto/transport-and-ciphers#checkTlsProperty", sec.HookPropertyAssignment, "tls-verification-disabled", evidence.UnconditionalTLSBypass, `
declare function connect(options: object): { getPeerCertificate(): { raw: string }; destroy(): void }; declare const pin: string;
export function open(host: string) {
  const socket = connect({ host, rejectUnauthorized: false })
  if (socket.getPeerCertificate().raw !== pin) socket.destroy()
  return socket
}
`)
}

func TestServerActionProofs(t *testing.T) {
	for reason, source := range map[string]string{
		evidence.AnonymousModelSpend: `'use server'
import { streamText } from 'ai';
declare const ratelimit: { limit(key: string): Promise<void> }; declare function save(value: unknown): void;
export async function spend(prompt: string) { (async () => { streamText({ prompt }) })() } // proven
export async function limited(prompt: string) { await ratelimit.limit('a'); streamText({ prompt }) }
export async function write(value: string) { save(value) }
declare function assertMember(): void; declare function getViewer(): Promise<{ id: string } | null>; declare const provider: (options: object) => string; declare function guard(run: (prompt: string) => Promise<void>): typeof run;
export async function asserted(prompt: string) { assertMember(); streamText({ prompt }) }
export async function viewer(prompt: string) { const person = await getViewer(); if (!person) return; streamText({ prompt }) }
export async function developmentOnly(prompt: string) { if (process.env.NODE_ENV === 'production') return; streamText({ prompt }) }
export async function ownKey(prompt: string, apiKey: string) { streamText({ prompt, model: provider({ apiKey }) }) }
export async function validated(prompt: string) { if (!prompt) return; console.log('run'); streamText({ prompt }) } // proven
export const wrapped = guard(async (prompt: string) => { 'use server'; streamText({ prompt }) })
export function Page() { async function run(prompt: string) { 'use server'; streamText({ prompt }) } return run }
`,
	} {
		checkProof(t, "phase5-rules#checks.SourceFile", sec.HookSourceFile, "server-action-missing-auth", reason, source)
	}
}

func TestVmProofs(t *testing.T) {
	checkProof(t, "phase5-rules#checks.NewExpression", sec.HookNew, "vm-sandbox-escape", evidence.Vm2Sandbox, `import { NodeVM } from 'vm2';
export const sandbox = new NodeVM() // proven
import type { NodeVM as SandboxType } from 'vm2';
export let typed: SandboxType | undefined
`)
	checkProof(t, "phase5-rules#checks.CallExpression", sec.HookCall, "vm-sandbox-escape", evidence.UntrustedVmCode, `import express from 'express';
import { runInNewContext } from 'vm';
declare const stored: string;
const app = express();
app.get('/a', (req, res) => runInNewContext(req.body.code)) // proven
app.get('/b', () => runInNewContext(stored))
app.get('/c', (req, res) => runInNewContext('safeEval(input)', { input: req.body.code })) // proven
app.get('/d', (req, res) => runInNewContext('input.length + 1', { input: req.body.code }))
app.get('/e', () => runInNewContext('1 + 1'))
app.get('/f', () => runInNewContext('input', { input: stored }))
`)
}

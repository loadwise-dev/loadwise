import assert from 'node:assert/strict';
import test from 'node:test';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { lint, withProgram } from '../performance/helpers.js';
import type { Finding } from '../../lib/shared/types.js';

function casts(source: string): Finding[] {
  return withProgram(source, {}, analyzeFile).filter(({ ruleId }) => ruleId === 'unchecked-json-cast');
}

function parses(source: string): Finding[] {
  return lint(`declare const process: any;\n${source}`).filter(({ ruleId }) => ruleId === 'json-parse-unguarded');
}

test('an unchecked request-body cast whose field reaches a string method is confirmed', () => {
  const [finding] = casts(
    'export function create(req: any) { const order = req.body as { id: string }; return order.id.trim(); }',
  );
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.equal(finding.confidence, 'confirmed');
  assert.match(finding.confidenceReason ?? '', /request body/);
});

test('a string method on a field read straight off the cast is confirmed unless the field is checked', () => {
  const direct = casts('export function key(req: any) { return (req.body as { id?: string })?.id?.trim(); }');
  assert.equal(direct[0]?.confidence, 'confirmed');
  const checked = casts(
    'export function key(req: any) { const order = req.body as { id: string }; if (typeof order.id === "string") return order.id.trim(); }',
  );
  assert.ok(checked[0]);
  assert.equal(checked[0].confidence, undefined);
});

test('an unchecked request-body cast with no string use keeps its default level unconfirmed', () => {
  const [finding] = casts(
    'export function create(req: any) { const order = req.body as { id: string }; return order.id; }',
  );
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.equal(finding.confidence, undefined);
});

test('a cast of a fetch response or parsed text is not confirmed', () => {
  const [response] = casts(
    'export async function read(response: Response) { return (await response.json()) as { id: string }; }',
  );
  assert.ok(response?.contextualReason);
  assert.equal(response?.confidence, undefined);
  const [generic] = casts('export function read<T>(req: any) { return req.body as T; }');
  assert.ok(generic?.contextualReason);
  assert.equal(generic?.confidence, undefined);
});

test('a parse of request data in an unprotected handler is confirmed', () => {
  const [finding] = parses('export async function h(req: any, res: any) { res.json(JSON.parse(req.query.filter)); }');
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.equal(finding.confidence, 'confirmed');
});

test('a parse of request data outside a handler, or handled by the framework, is not confirmed', () => {
  const [helper] = parses('export function decode(req: any) { return JSON.parse(req.body.payload); }');
  assert.ok(helper);
  assert.equal(helper.confidence, undefined);
  const [syncExpress] = parses('export function h(req: any, res: any) { res.json(JSON.parse(req.query.filter)); }');
  // The framework turns the throw into a 500; the settings withdraw the recorded confirmation.
  assert.ok(syncExpress?.contextualReason);
});

test('a parse of an environment variable is contextual wherever it runs', () => {
  const [inHandler] = parses(
    'export async function h(req: any, res: any) { res.json(JSON.parse(process.env.FLAGS ?? "{}")); }',
  );
  assert.match(inHandler?.contextualReason ?? '', /environment variable/);
  assert.equal(inHandler?.confidence, undefined);
  const [inHelper] = parses('export function flags() { return JSON.parse(process.env.FLAGS ?? "{}"); }');
  assert.match(inHelper?.contextualReason ?? '', /environment variable/);
});

test('a parse of a fetched body keeps its default level without confirmation', () => {
  const [finding] = parses(
    'export async function load(url: string) { const response = await fetch(url); return JSON.parse(await response.text()); }',
  );
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.equal(finding.confidence, undefined);
});

test('a guard further up the expression or a write of its own value withdraws confirmation', () => {
  const declared = 'export function key(req: any) { const obj = req.body as { id: string }; ';
  const guarded = casts(`${declared}return typeof obj.id === 'string' && obj.id.trim().length > 0; }`);
  assert.ok(guarded[0]);
  assert.equal(guarded[0].confidence, undefined);
  const overwritten = casts(`${declared}obj.id = 'safe'; return obj.id.trim(); }`);
  assert.ok(overwritten[0]);
  assert.equal(overwritten[0].confidence, undefined);
  const otherField = casts(`${declared}(obj as any).name = 'safe'; return obj.id.trim(); }`);
  assert.equal(otherField[0]?.confidence, 'confirmed');
});

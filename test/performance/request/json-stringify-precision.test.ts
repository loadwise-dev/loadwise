import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint, withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { Finding, ProgramAdapter } from '../../../lib/shared/types.js';
import type { SourceFile } from 'typescript';
import { assertLinearTime } from '../../shared/linear-time.js';

function stringifyFindings(source: string): Finding[] {
  return lint(source).filter((finding) => finding.ruleId === 'json-stringify-in-loop');
}

function cloneFindingsInFile(fileName: string, source: string): Finding[] {
  return withProgram('', { [fileName]: source }, (program: ProgramAdapter) => {
    const target = program.getSourceFiles?.().find((file: SourceFile) => file.fileName.endsWith(fileName));
    assert.ok(target);
    return analyzeFile(program, target).filter((finding) => finding.ruleId === 'json-roundtrip-clone');
  });
}

const retryLoop = (body: string) => `
  declare function send(payload: object): Promise<void>;
  declare function pause(ms: number): Promise<void>;
  declare function report(text: string): void;
  export async function run(payload: object) {
    const maxRetries = 3;
    for (let attempt = 0; attempt <= maxRetries; attempt++) {
      try {
        return await send(payload);
      } catch (error) {
        ${body}
      }
    }
  }`;

test('serialization after the retry guard of a retry loop runs once', () => {
  const guarded = retryLoop(`
        if (attempt < maxRetries) {
          await pause(100);
          continue;
        }
        report(JSON.stringify(payload));`);
  assert.equal(stringifyFindings(guarded).length, 0);
});

test('serialization in a retry loop without a final-attempt guard is still reported', () => {
  assert.equal(stringifyFindings(retryLoop(`await pause(100); report(JSON.stringify(payload));`)).length, 1);
  const otherLimit = retryLoop(`
        if (attempt < 1) {
          continue;
        }
        report(JSON.stringify(payload));`);
  assert.equal(stringifyFindings(otherLimit).length, 1);
});

test('serialization in a catch block that always leaves the loop runs once', () => {
  const leaving = `
    declare function fetchOne(id: string): Promise<{ data: unknown }>;
    export async function run(ids: string[]) {
      for (const id of ids) {
        try {
          await fetchOne(id);
        } catch (error: any) {
          const body = JSON.stringify(error.data || {});
          if (body.length > 10) throw new Error(body);
          return body;
        }
      }
    }`;
  assert.equal(stringifyFindings(leaving).length, 0);
  const continuing = leaving.replace('return body;', 'continue;');
  assert.equal(stringifyFindings(continuing).length, 1);
});

test('a small constant literal serialized in a loop is contextual advice', () => {
  const findings = stringifyFindings(`
    export function strip(items: { security?: unknown }[]) {
      for (const item of items) {
        if (JSON.stringify(item.security) === JSON.stringify([{ token: [] }])) delete item.security;
      }
    }`);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
  const growing = stringifyFindings(`
    export function run(items: object[], settings: object) {
      for (const item of items) JSON.stringify({ settings, item: 1 }) + JSON.stringify(settings);
    }`);
  assert.ok(growing.some((finding) => !finding.contextualReason));
});

test('a value built from a dequeued item depends on the iteration', () => {
  const dequeued = stringifyFindings(`
    export function drain(queue: { payload: object }[]) {
      const sizes: number[] = [];
      while (queue.length) {
        const item = queue.shift();
        if (!item) continue;
        const body = JSON.stringify({ type: 'error', payload: item.payload });
        sizes.push(body.length);
      }
      return sizes;
    }`);
  assert.equal(dequeued.length, 1);
  assert.ok(dequeued[0].contextualReason);
  const shared = stringifyFindings(`
    export function drain(queue: unknown[], settings: object) {
      const sizes: number[] = [];
      while (queue.length) {
        const item = queue.shift();
        if (!item) continue;
        sizes.push(JSON.stringify(settings).length);
      }
      return sizes;
    }`);
  assert.equal(shared.length, 1);
  assert.equal(shared[0].contextualReason, undefined);
});

test('item values behind a template, a spread or a cheap fallback arm are per-item', () => {
  const template = stringifyFindings(`
    export function run(names: string[]) {
      return names.map((name) => ({ output: JSON.stringify({ error: \`Function "\${name}" not found\` }) }));
    }`);
  assert.equal(template.length, 0);
  const sharedTemplate = stringifyFindings(`
    export function run(names: string[], label: string) {
      return names.map((name) => ({ output: JSON.stringify({ error: \`Function "\${label}" not found\` }), name }));
    }`);
  assert.equal(sharedTemplate.length, 1);
  const fallback = stringifyFindings(`
    export function run(items: { input?: object }[]) {
      const out: { text: string }[] = [];
      for (const item of items) {
        const input = item.input && typeof item.input === 'object' ? item.input : {};
        out.push({ text: JSON.stringify(input, null, 2) });
      }
      return out;
    }`);
  assert.equal(fallback.filter((finding) => !finding.contextualReason).length, 0);
  const sharedTernary = stringifyFindings(`
    export function run(items: { input?: object }[], settings: object, flag: boolean) {
      const out: { text: string }[] = [];
      for (const item of items) {
        const input = flag ? settings : {};
        out.push({ text: JSON.stringify(input, null, 2) });
      }
      return out;
    }`);
  assert.equal(sharedTernary.length, 1);
  assert.equal(sharedTernary[0].contextualReason, undefined);
});

test('serialization feeding a hash or base64 encoder of an item is contextual', () => {
  const encoded = stringifyFindings(`
    declare function hashContent(text: string): string;
    export function run(rows: { data: { a: number } }[]) {
      return rows.map((row) => hashContent(JSON.stringify({ a: row.data })));
    }`);
  assert.equal(encoded.length, 1);
  assert.ok(encoded[0].contextualReason);
});

test('a JSON round-trip clone in a test source is not reported, in application code it is', () => {
  const source = `export function run(items: object[]) { return items.map((item) => JSON.parse(JSON.stringify(item))); }`;
  assert.equal(cloneFindingsInFile('clone.test.ts', source).length, 0);
  assert.equal(cloneFindingsInFile('clone.ts', source).length, 1);
});

test('deeply nested invariant conditionals are analysed without repeated walks', () => {
  // Exponential re-walking of each true arm doubles the work at every level of nesting.
  const nestedSource = (depth: number) => {
    let nested = 'settings';
    for (let level = 0; level < depth; level++) nested = `(flag ? ${nested} : {})`;
    return `
    export function run(items: unknown[], settings: object, flag: boolean) {
      const out: string[] = [];
      for (const item of items) {
        const value = ${nested};
        out.push(JSON.stringify(value));
      }
      return out;
    }`;
  };
  assert.equal(stringifyFindings(nestedSource(24)).length, 1);
  assertLinearTime((scale) => {
    stringifyFindings(nestedSource(Math.round(24 * scale)));
  }, 'nested conditional walk');
});

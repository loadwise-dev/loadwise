import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { attachVerifiedPrivateTypes } from '../../../lib/shared/fix/fix-private-types.js';
import type { Finding } from '../../../lib/shared/types.js';
import { tempDirectory } from '../temp-project.js';

const source = [
  'export interface ResponseData { value: string }',
  'export function read(): ResponseData { return { value: "ok" }; }',
  'export type Options = { mode: string };',
  'export function consume(options: Options): string { return options.mode; }',
].join('\n');

// The findings `maint` reports for the two types only their own file uses.
function privateTypeFindings(): Finding[] {
  return [
    { exportName: 'ResponseData', line: 1 },
    { exportName: 'Options', line: 3 },
  ].map(({ exportName, line }) => ({
    ruleId: 'unused-export',
    severity: 'low',
    file: 'src/store.ts',
    line,
    message: `${exportName} is only used in this file.`,
    exportName,
    suggestedRecipe: 'verified-private-types',
  }));
}

function application(context: TestContext, extra: Readonly<Record<string, string>> = {}) {
  const directory = tempDirectory(context, 'loadwise-type-proof-');
  for (const [name, text] of Object.entries({
    'package.json': '{"private":true}',
    'tsconfig.json': '{"compilerOptions":{"target":"es2022","skipLibCheck":true,"types":[]},"include":["src"]}',
    'src/store.ts': source,
    'src/index.ts':
      'import {read, consume} from "./store"; export class Api { result() { return read(); } } consume({mode:"safe"});',
    ...extra,
  })) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), text);
  }
  return { directory, findings: attachVerifiedPrivateTypes(privateTypeFindings(), directory) };
}

const fixOf = (findings: readonly Finding[], exportName: string) =>
  findings.find((finding) => finding.exportName === exportName)?.fix;

test('verifies a batch of private type edits in memory and excludes unnameable declaration returns', (context) => {
  const { directory, findings } = application(context);
  assert.equal(fixOf(findings, 'ResponseData'), undefined);
  const fix = fixOf(findings, 'Options');
  assert.ok(fix);
  assert.equal(fix.requiresReview, true);
  assert.equal(fix.safety, 'unsafe');
  assert.deepEqual(fix.changes, [
    {
      file: 'src/store.ts',
      line: 3,
      before: 'export type Options = { mode: string };',
      after: 'type Options = { mode: string };',
    },
  ]);
  assert.equal(fs.readFileSync(path.join(directory, 'src/store.ts'), 'utf8'), source);
});

test('a private package.json saved with a byte order mark still allows compiler-backed fixes', (context) => {
  const { findings } = application(context, { 'package.json': '\uFEFF{"private":true}' });
  assert.ok(fixOf(findings, 'Options'));
});

test('an invalid baseline, a published package or project references prevent compiler-backed fixes', (context) => {
  const messages: string[] = [];
  context.mock.method(console, 'error', (message: string) => void messages.push(message));
  const unverified: Readonly<Record<string, string>>[] = [
    { 'src/broken.ts': 'export const failure: string = 3;' },
    { 'package.json': '{"private":true,"exports":"./src/index.ts"}' },
    { 'tsconfig.json': '{"files":[],"references":[{"path":"./tsconfig.app.json"}]}', 'tsconfig.app.json': '{}' },
  ];
  for (const extra of unverified) {
    const { findings } = application(context, extra);
    assert.ok(!findings.some((finding) => finding.fix));
  }
  const unverifiable =
    'Private type verification requires a private single application with a readable TypeScript configuration.';
  assert.equal(messages.length, 3);
  assert.match(messages[0], /^Private type verification skipped: baseline TypeScript check returned TS2322\. /);
  assert.deepEqual(messages.slice(1), [unverifiable, unverifiable]);
});

import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import type { Node, SourceFile } from 'typescript';
import test from 'node:test';
import { findingBaseIds } from '../../../lib/shared/reporting/finding-ids.js';
import { assignFindingIds } from '../../../lib/shared/reporting/declared-finding-ids.js';
import { assignFindingIds as assignMaintFindingIds } from '../../../lib/maintainability/cli/finding-ids.js';
import type { Finding } from '../../../lib/shared/types.js';
import os from 'node:os';
import type { TestContext } from 'node:test';

function tempProject(context: TestContext, files: Readonly<Record<string, string>>): string {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-finding-ids-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [name, text] of Object.entries(files)) fs.writeFileSync(path.join(root, name), text);
  return root;
}

const rule = 'http-call-without-timeout';
const call = 'return await fetch(u);';
const fn = (name: string) => [`export async function ${name}(u: string) {`, `  ${call}`, '}'];
const sha = (parts: string[]) => crypto.createHash('sha1').update(parts.join('\0')).digest('hex').slice(0, 12);

// The flagged lines of `file`, in order, as findings with absolute paths.
function findingsOn(root: string, file: string, text = call): Finding[] {
  const lines = fs.readFileSync(path.join(root, file), 'utf8').split('\n');
  return lines.flatMap((line: string, index: number) =>
    line.trim() === text ? [{ ruleId: rule, message: rule, file: path.join(root, file), line: index + 1 }] : [],
  );
}

const ids = (findings: Finding[]) => findings.map(({ id }: Finding) => id);

test('a finding on a unique line keeps the id that hashes rule, file and line text', (context) => {
  const root = tempProject(context, { 'b.ts': fn('a').join('\n') });
  const [finding] = assignFindingIds(findingsOn(root, 'b.ts'), root);
  assert.equal(finding.id, sha([rule, 'b.ts', call]));
  const [maint] = assignMaintFindingIds([{ ...finding, file: 'b.ts', id: undefined }], root);
  assert.equal(maint.id, finding.id);
});

test('configured edits change the selection ID without changing the baseline fingerprint', (context) => {
  const root = tempProject(context, { 'b.ts': fn('a').join('\n') });
  const [finding] = findingsOn(root, 'b.ts');
  const original = [{ ...finding, fixSelectionKey: 'budget=100' }];
  const updated = [{ ...finding, fixSelectionKey: 'budget=200' }];
  assert.notDeepEqual(ids(assignFindingIds(original, root)), ids(assignFindingIds(updated, root)));
  assert.deepEqual(findingBaseIds(original, root), findingBaseIds([finding], root));
  assert.deepEqual(findingBaseIds(updated, root), findingBaseIds([finding], root));
});

test('identical lines in differently named functions keep their ids when a copy is added above', (context) => {
  const root = tempProject(context, { 'b.ts': [...fn('a'), ...fn('b')].join('\n') });
  const before = assignFindingIds(findingsOn(root, 'b.ts'), root);
  const base = sha([rule, 'b.ts', call]);
  assert.deepEqual(ids(before), [sha([base, 'a']), sha([base, 'b'])]);
  fs.writeFileSync(path.join(root, 'b.ts'), [...fn('z'), ...fn('a'), ...fn('b')].join('\n'));
  const after = assignFindingIds(findingsOn(root, 'b.ts'), root);
  assert.deepEqual(ids(after), [sha([base, 'z']), ...ids(before)]);
});

test('declaration names include enclosing classes, methods and variables', (context) => {
  const source = [
    'class Client {',
    '  async get(u: string) {',
    `    ${call}`,
    '  }',
    '  load = async (u: string) => {',
    `    ${call}`,
    '  };',
    '}',
    'const handlers = {',
    '  run: async (u: string) => {',
    `    ${call}`,
    '  },',
    '};',
  ].join('\n');
  const root = tempProject(context, { 'c.ts': source });
  const base = sha([rule, 'c.ts', call]);
  assert.deepEqual(ids(assignFindingIds(findingsOn(root, 'c.ts'), root)), [
    sha([base, 'Client', 'get']),
    sha([base, 'Client', 'load']),
    sha([base, 'handlers', 'run']),
  ]);
});

test('identical lines the declaration names cannot tell apart keep ordinal suffixes', (context) => {
  const same = ['export async function a(u: string) {', `  ${call}`, `  ${call}`, '}'].join('\n');
  const root = tempProject(context, { 'b.ts': same, 'c.vue': `${call}\n${call}\n` });
  const base = sha([rule, 'b.ts', call]);
  assert.deepEqual(ids(assignFindingIds(findingsOn(root, 'b.ts'), root)), [base, `${base}-2`]);
  const vue = sha([rule, 'c.vue', call]);
  assert.deepEqual(ids(assignFindingIds(findingsOn(root, 'c.vue'), root)), [vue, `${vue}-2`]);

  fs.writeFileSync(path.join(root, 'b.ts'), [same, ...fn('b')].join('\n'));
  const mixed = assignFindingIds(findingsOn(root, 'b.ts'), root);
  assert.deepEqual(ids(mixed), [sha([base, 'a']), `${sha([base, 'a'])}-2`, sha([base, 'b'])]);
});

test('maintainability ids tell identical lines apart the same way', (context) => {
  const root = tempProject(context, { 'b.ts': [...fn('a'), ...fn('b')].join('\n') });
  const relative = findingsOn(root, 'b.ts').map((finding: Finding) => ({ ...finding, file: 'b.ts' }));
  const base = sha([rule, 'b.ts', call]);
  assert.deepEqual(ids(assignMaintFindingIds(relative, root)), [sha([base, 'a']), sha([base, 'b'])]);
});

test('visits top-level declarations at most once per declaration when assigning duplicate ids', (context) => {
  const declarationCount = 128;
  const names = Array.from({ length: declarationCount }, (_, index) => `handler${index}`);
  const source = names.flatMap(fn).join('\n');
  const root = tempProject(context, { 'many.ts': source });
  const prototype: Node = Object.getPrototypeOf(
    ts.createSourceFile('many.ts', source, ts.ScriptTarget.Latest).statements[0],
  );
  const getStart = prototype.getStart;
  let declarationVisits = 0;
  context.mock.method(prototype, 'getStart', function (this: Node, sourceFile?: SourceFile, includeJsDoc?: boolean) {
    if (ts.isFunctionDeclaration(this)) declarationVisits++;
    return getStart.call(this, sourceFile, includeJsDoc);
  });
  const base = sha([rule, 'many.ts', call]);
  assert.deepEqual(
    ids(assignFindingIds(findingsOn(root, 'many.ts'), root)),
    names.map((name) => sha([base, name])),
  );
  assert.equal(declarationVisits, declarationCount);
});

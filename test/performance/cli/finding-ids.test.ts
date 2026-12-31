import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { assignLineFindingIds } from '../../../lib/shared/reporting/finding-ids.js';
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
  const [finding] = assignLineFindingIds(findingsOn(root, 'b.ts'), root);
  assert.equal(finding.id, sha([rule, 'b.ts', call]));
});

test('configured edits change the selection ID', (context) => {
  const root = tempProject(context, { 'b.ts': fn('a').join('\n') });
  const [finding] = findingsOn(root, 'b.ts');
  const original = [{ ...finding, fixSelectionKey: 'budget=100' }];
  const updated = [{ ...finding, fixSelectionKey: 'budget=200' }];
  assert.notDeepEqual(ids(assignLineFindingIds(original, root)), ids(assignLineFindingIds(updated, root)));
});

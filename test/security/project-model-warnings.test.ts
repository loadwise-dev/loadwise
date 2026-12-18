import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from './helpers.js';
import { flushModelWarnings } from '../../lib/security/project-model-warnings.js';
import { packagePath } from '../../lib/shared/package-root.js';
import type { RulePolicy } from '../../lib/shared/types.js';

const root = packagePath('test/performance/virtual-project');
const files = { 'lib/urls.ts': 'export function toTenantPath(target: string) { return target.trim(); }' };
const source = [
  "import { toTenantPath } from './lib/urls';",
  'declare const target: string;',
  'toTenantPath(target);',
].join('\n');

function scan(models: Record<string, unknown[]>, completeScan: boolean, code = source): string[] {
  const policy: RulePolicy = { projectDirectory: root, completeScan, security: { models } };
  lint(code, files, policy);
  // The same declarations seen by a second program must not repeat the warning.
  lint(code, files, { ...policy, security: { models } });
  const lines: string[] = [];
  flushModelWarnings((line) => lines.push(line));
  return lines;
}

const used = { module: './lib/urls', export: 'toTenantPath', kinds: ['redirect'] };

test('a declaration that matches a call produces no warning', () => {
  assert.deepEqual(scan({ sanitizers: [used] }, true), []);
});

test('a module that does not exist is warned about even on a scoped scan', () => {
  const lines = scan(
    { sanitizers: [used, { module: './lib/missing', export: 'toTenantPath', kinds: ['redirect'] }] },
    false,
  );
  assert.deepEqual(lines, [
    'security.models.sanitizers[1] (./lib/missing#toTenantPath) matched nothing in this scan; check the module path and export name.',
  ]);
});

test('an export the module does not define is warned about', () => {
  const lines = scan({ rateLimiters: [{ module: './lib/urls', export: 'misspelled' }] }, false);
  assert.equal(lines.length, 1);
  assert.match(lines[0], /^security\.models\.rateLimiters\[0\] \(\.\/lib\/urls#misspelled\) matched nothing/);
});

test('a declaration no call uses is warned about on a full scan only', () => {
  const unused = { module: './lib/urls', export: 'toTenantPath', kinds: ['redirect'] };
  const unusedSource = "import './lib/urls';\nexport const value = 1;";
  assert.equal(scan({ sanitizers: [unused] }, true, unusedSource).length, 1);
  assert.deepEqual(scan({ sanitizers: [unused] }, false, unusedSource), []);
});

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { evaluateCommonJs } from '../types/evaluated-module.js';
import { packageManifest } from '../../lib/shared/package-root.js';
import { exampleFor as performanceExample } from '../../lib/editor/performance-examples.js';
import { exampleFor as reliabilityExample } from '../../lib/editor/reliability-examples.js';
import { exampleFor as securityExample } from '../../lib/editor/security-examples.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const run = (...args: string[]) =>
  spawnSync(process.execPath, [cli, ...args], {
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_CRASH_REPORTS: '0', LOADWISE_SENTRY_DSN: '' },
  });

test('CLI explains a rule, identifies an unknown rule and prints the installed version', () => {
  const example = run('explain', 'array-repeated-membership');
  assert.equal(example.status, 0, example.stderr);
  assert.match(example.stdout, /new Set/);
  for (const args of [[], ['unknown-rule'], ['constructor'], ['one', 'two']]) {
    const invalid = run('explain', ...args);
    assert.equal(invalid.status, 2);
    assert.match(invalid.stderr, /Usage:|Unknown rule/);
  }
  const version = run('--version');
  assert.equal(version.status, 0);
  assert.equal(version.stdout.trim(), packageManifest.version);
});

test('polyglot editor examples use the finding language', () => {
  for (const [rule, language, getExample, illustration] of [
    ['go-string-concat-in-loop', 'go', performanceExample, /strings.Builder/],
    ['php-eloquent-query-in-loop', 'php', performanceExample, /Order::query/],
    ['ruby-active-record-query-in-loop', 'ruby', performanceExample, /Order\.where/],
    ['python-bare-except', 'python', reliabilityExample, /except ValueError:/],
    ['csharp-ef-from-sql-raw', 'csharp', securityExample, /FromSqlInterpolated/],
  ] as const) {
    const example = getExample(rule, language, '');
    assert.equal(example?.language, language);
    assert.match(example.code, illustration);
    assert.equal(getExample(rule, 'typescript', ''), undefined);
  }
});

test('the pool example discards a connection after failed rollback and preserves the first error', async () => {
  const example = reliabilityExample('pg-transaction-on-pool', 'typescript');
  assert.ok(example);
  const { run } = evaluateCommonJs<{
    run: (pool: unknown, updateOrders: (client: unknown) => Promise<void>) => Promise<void>;
  }>(`exports.run = async (pool, updateOrders) => {\n${example.code}\n};`);

  for (const scenario of ['commit', 'rollback', 'failed rollback']) {
    const statements: string[] = [];
    const failedUpdate = new Error('Update failed');
    const client = {
      async query(statement: string) {
        // Record completion to catch a release while COMMIT or ROLLBACK is still pending.
        await Promise.resolve();
        statements.push(statement);
        if (statement === 'ROLLBACK' && scenario === 'failed rollback') throw new Error('Rollback failed');
      },
      release(discard = false) {
        statements.push(discard ? 'DISCARD' : 'RELEASE');
      },
    };
    const result = run({ connect: () => Promise.resolve(client) }, (active) => {
      assert.equal(active, client);
      statements.push('UPDATE');
      return scenario === 'commit' ? Promise.resolve() : Promise.reject(failedUpdate);
    });
    if (scenario === 'commit') await result;
    else await assert.rejects(result, (error: unknown) => error === failedUpdate);
    const end = scenario === 'commit' ? 'COMMIT' : 'ROLLBACK';
    const release = scenario === 'failed rollback' ? 'DISCARD' : 'RELEASE';
    assert.deepEqual(statements, ['BEGIN', 'UPDATE', end, release]);
  }
});

test('the Prisma loop read example stays off dependent writes', () => {
  const example = (message: string) => performanceExample('prisma-query-in-loop', 'typescript', message);
  const writes = 'This map can start many Prisma creates concurrently. Consider limiting active callbacks.';
  assert.equal(example(writes), undefined);
  assert.match(example('Prisma findUnique() runs once per iteration.')?.code ?? '', /findMany/);
});

test('the ORM save example uses the declared Sequelize key', () => {
  const example = performanceExample('orm-load-then-save', 'javascript', '');
  const where =
    /User\.update\([^,]+,\s*\{\s*where:\s*\{\s*\[Op\.and\]:\s*\[\s*\{\s*\[User\.primaryKeyAttribute\]: id\s*\},\s*changed\s*\]\s*\}\s*\}\s*\)/;
  assert.match(example?.code ?? '', /import \{ Op \} from 'sequelize';/);
  assert.match(example?.code ?? '', where);
});

test('explain renders the HTML example for accessibility rules', () => {
  const output = run('explain', 'a11y-img-missing-alt');
  assert.equal(output.status, 0);
  assert.match(output.stdout, /Example change[\s\S]*<img[^>]+alt=/);
  assert.match(output.stdout, /image submit button.*action/);
  const button = run('explain', 'a11y-button-missing-type');
  assert.equal(button.status, 0);
  assert.match(button.stdout, /Example change[\s\S]*<button type="button" onclick="save\(\)">/);
});

test('explain lists registered rules by checker and case-insensitive text', () => {
  const result = run('explain', '--list', '--checker', 'rel', '--search', 'PostgreSQL');
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /migration-index-not-concurrent/);
  assert.match(result.stdout, /\(Reliability, default impact \w+\)/);
  assert.ok(result.stdout.trim().split('\n').length > 1);
  assert.doesNotMatch(result.stdout, /array-repeated-membership/);
  const exact = run('explain', '--list', '--checker', 'performance', '--search', 'array-repeated-membership');
  assert.equal(exact.status, 0, exact.stderr);
  assert.match(exact.stdout.trim(), /^array-repeated-membership \(Performance, default impact \w+\)$/);
  const none = run('explain', '--list', '--search', 'unregistered-audit-example');
  assert.equal(none.status, 0, none.stderr);
  assert.match(none.stdout, /No matching rules/);
  const invalid = run('explain', '--list', '--checker', 'unknown-checker');
  assert.equal(invalid.status, 2);
  assert.match(invalid.stderr, /^Invalid checker/);
  assert.doesNotMatch(invalid.stderr, /Unexpected Loadwise error/);
});

test('explain treats arguments supplied to boolean flags as ordinary usage errors', () => {
  for (const flag of ['--list=false', '--help=value']) {
    const invalid = run('explain', flag);
    assert.equal(invalid.status, 2, flag);
    assert.match(invalid.stderr, /Option '(?:-h, )?--(?:list|help)' does not take an argument/, flag);
    assert.doesNotMatch(invalid.stderr, /Unexpected Loadwise error|crash report/i, flag);
  }
});

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { tempDirectory } from '../shared/temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('a generated Drizzle migration repeats a visible and editable source index', (context) => {
  const root = tempDirectory(context, 'loadwise-drizzle-');
  function write(name: string, text: string) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), text);
  }
  function check(...flags: string[]) {
    return spawnSync(process.execPath, [bin, 'check', '--only', 'perf', ...flags], {
      cwd: root,
      encoding: 'utf8',
      windowsHide: true,
      timeout: 60_000,
    });
  }
  function indexes(...flags: string[]) {
    const result = check('--json', ...flags);
    assert.equal(result.status, 1, result.stderr);
    const report: { performance: { findings: Finding[] } } = JSON.parse(result.stdout);
    return report.performance.findings.filter((finding) => finding.ruleId === 'index-redundant-prefix');
  }

  write('package.json', '{"scripts":{"migrate":"node migrate.mjs"},"dependencies":{"drizzle-orm":"1"}}');
  write('tsconfig.json', '{"compilerOptions":{"strict":true},"files":["schema.ts"]}');
  write(
    'schema.ts',
    `import { sqliteTable, unique as index, text } from 'drizzle-orm/sqlite-core';
export const accounts = sqliteTable('accounts', { id: text('id').primaryKey() }, t => [
  index('uq_id').on(t.id),
]);`,
  );
  const [constraint] = indexes();
  assert.ok(constraint);
  assert.equal(constraint.fix, undefined);

  write(
    'schema.ts',
    `import { sqliteTable, index, text } from 'drizzle-orm/sqlite-core';
export const accounts = sqliteTable('accounts', { userId: text('user_id'), team: text('team') }, t => [
  index('by_team').on(t.userId, t.team), index('by_user').on(t.userId),
]);`,
  );
  const custom = indexes()[0];
  assert.equal(custom.fix?.safety, 'unsafe');
  assert.equal(custom.fix?.requiresReview, true);
  assert.doesNotMatch(custom.fix.note ?? '', /drizzle-kit|generate|drop/i);
  assert.match(custom.fix.note ?? '', /project's database/i);
  assert.ok(typeof custom.suggestion === 'string');
  assert.doesNotMatch(custom.suggestion, /drizzle-kit|generate|drop/i);

  write('package.json', '{"scripts":{"generate":"drizzle-kit generate"},"dependencies":{"drizzle-orm":"1"}}');
  write('drizzle.config.ts', "export default {dialect:'sqlite', schema:'./schema.ts', out:'./migrations'};");
  const written = check('--write-baseline');
  assert.equal(written.status, 0, written.stderr);
  const migration = 'migrations/0003_accounts.sql';
  write(
    migration,
    'CREATE INDEX by_team ON accounts (user_id, team);--> statement-breakpoint\nCREATE INDEX by_user ON accounts (user_id);',
  );
  write(
    'migrations/meta/_journal.json',
    '{"dialect":"sqlite","entries":[{"idx":3,"tag":"0003_accounts","breakpoints":true}]}',
  );
  write(
    'migrations/meta/0003_snapshot.json',
    `{"dialect":"sqlite","tables":{"accounts":{"name":"accounts","indexes":{
      "by_user":{"name":"by_user","columns":["user_id"],"isUnique":false},
      "by_team":{"name":"by_team","columns":["user_id","team"],"isUnique":false}
    }}}}`,
  );
  const visible = indexes();
  assert.deepEqual(
    visible.map((row) => row.file),
    ['schema.ts'],
  );
  const edit = visible[0].fix;
  assert.equal(edit?.safety, 'unsafe');
  assert.equal(edit?.requiresReview, true);
  assert.match(edit.note ?? '', /project's database/i);
  assert.ok(typeof visible[0].suggestion === 'string');
  assert.match(visible[0].suggestion, /new migration/);
  const change = edit.changes.find((row) => row.before.includes("index('by_user')"));
  assert.ok(change);
  assert.match(change.before, /index\('by_user'\)/);
  assert.doesNotMatch(change.after, /index\('by_user'\)/);
  if (change.before.includes("index('by_team')")) assert.match(change.after, /index\('by_team'\)/);
  const all = indexes('--all-findings');
  assert.equal(all.length, 2);
  assert.match(all.find((row) => row.file === migration)?.contextualReason ?? '', /schema\.ts:3/);
  assert.deepEqual(
    indexes('--baseline').map((row) => row.file),
    [migration],
  );
});

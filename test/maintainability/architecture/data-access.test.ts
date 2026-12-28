import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { spawnSync } from 'node:child_process';
import type { Finding } from '../../../lib/shared/types.js';

test('the CLI loads dataAccess from the config file and fails the default contract check', (context) => {
  const root = tempDirectory(context, 'maintainability-access-cli-');
  fs.mkdirSync(path.join(root, 'data'));
  fs.writeFileSync(
    path.join(root, 'app.ts'),
    "import { Pool } from 'pg';\nimport { pool } from './data/db';\nexport const pools = [Pool, pool];\n",
  );
  fs.writeFileSync(path.join(root, 'data', 'db.ts'), "import { Pool } from 'pg';\nexport const pool = Pool;\n");
  fs.writeFileSync(
    path.join(root, 'policy.json'),
    JSON.stringify({ dataAccess: { modules: ['pg'], allowIn: ['data'] } }),
  );
  const cli = path.join(import.meta.dirname, '..', '..', '..', 'bin', 'loadwise.js');
  const run = spawnSync(process.execPath, [cli, 'maint', root, '--config', path.join(root, 'policy.json'), '--json'], {
    encoding: 'utf8',
  });
  assert.equal(run.status, 1, run.stderr);
  assert.deepEqual(
    JSON.parse(run.stdout).findings.map((finding: Finding) => [finding.file, finding.ruleId]),
    [['app.ts', 'data-access-boundary']],
  );
});

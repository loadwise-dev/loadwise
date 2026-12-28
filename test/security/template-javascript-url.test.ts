import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { tempProject } from '../shared/temp-project.js';

test('tracked components are checked for URL bindings even when the raw HTML rule is off', (context) => {
  const root = tempProject(
    context,
    { 'Profile.vue': '<template>\n  <a :href="profile.website">Site</a>\n</template>' },
    { isolate: false, prefix: 'loadwise-js-url-' },
  );
  spawnSync('git', ['-C', root, 'init', '-q']);
  spawnSync('git', ['-C', root, 'add', '-f', '.']);
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({ rules: { 'template-raw-html-binding': 'off' } }),
  );
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const run = spawnSync(process.execPath, [bin, 'sec', '--json', '--include-contextual'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.ok(run.stdout, run.stderr);
  const { findings }: { findings: Finding[] } = JSON.parse(run.stdout);
  assert.deepEqual(
    findings.map(({ ruleId, line }) => `${ruleId}:${line}`),
    ['template-javascript-url:2'],
  );
});

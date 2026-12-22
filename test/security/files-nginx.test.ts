import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { test } from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import { cliPath, secReport } from './helpers.js';

test('the project scan reads Nginx files and attaches the example', (context) => {
  const { findings } = secReport(context, { 'deploy/nginx/site.conf': 'server {\n  autoindex on;\n}\n' });
  const finding = findings.find(({ ruleId }) => ruleId === 'web-server-directory-listing');
  assert.equal(finding?.line, 2);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'nginx');
});

test('folders above the scanned project do not make its .conf files web-server config', (context) => {
  const root = tempProject(context, { 'nginx/app/settings/app.conf': 'autoindex on;\n' });
  const run = spawnSync(process.execPath, [cliPath, 'sec', '--json'], {
    cwd: path.join(root, 'nginx', 'app'),
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.doesNotMatch(run.stdout, /web-server-/);
});

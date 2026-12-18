// The combined `check` pass hands the security analyzer the same rule switches as `loadwise sec`, so a rule
// that leaves a finding to another rule behaves the same through both entry points.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { cliEntryPath } from '../../../lib/shared/package-root.js';
import { tempProject } from '../../shared/temp-project.js';
import type { TestContext } from 'node:test';

const files = {
  'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true, types: [] }, include: ['*.ts'] }),
  'node_modules/jsonwebtoken/index.d.ts':
    'declare const jwt: { sign(payload: object, key: string): string }; export default jwt;',
  'token.ts': "import jwt from 'jsonwebtoken';\nexport const token = jwt.sign({ sub: 1 }, 'secret');\n",
};

function secretRulesThroughCheck(context: TestContext, config: object | undefined, ...args: string[]) {
  const root = tempProject(context, files, { isolate: false, prefix: 'loadwise-check-policy-' });
  if (config) fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify(config));
  // perf and sec share one Program in the combined pass. The secret rules are hidden by default.
  const checkArgs = ['check', '--only', 'perf,sec', '--json', '--include-contextual', ...args];
  const run = spawnSync(process.execPath, [cliEntryPath, ...checkArgs], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  const { security } = JSON.parse(run.stdout);
  return security.findings
    .filter(({ ruleId }: { ruleId: string }) => ruleId.includes('secret'))
    .map(({ ruleId, line }: { ruleId: string; line: number }) => [ruleId, line]);
}

test('check reports the weak JWT key itself', (context) => {
  assert.deepEqual(secretRulesThroughCheck(context, undefined), [['jwt-weak-secret-literal', 2]]);
});

test('check --ignore jwt-weak-secret-literal leaves the weak JWT key to hardcoded-secret', (context) => {
  assert.deepEqual(secretRulesThroughCheck(context, undefined, '--ignore', 'jwt-weak-secret-literal'), [
    ['hardcoded-secret', 2],
  ]);
});

test('check leaves the weak JWT key to hardcoded-secret when the config turns the JWT rule off', (context) => {
  const config = { rules: { 'jwt-weak-secret-literal': 'off' } };
  assert.deepEqual(secretRulesThroughCheck(context, config), [['hardcoded-secret', 2]]);
});

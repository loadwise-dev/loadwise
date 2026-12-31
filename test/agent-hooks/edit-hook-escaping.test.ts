import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';

const hookScript = path.join(packageRoot, 'agent', 'hooks', 'check-edited-file.mjs');
// Windows cannot create a name with a line feed, but it can with a line separator, which also starts a new line.
const lineBreak = process.platform === 'win32' ? '\u2028' : '\n';

test('repository-controlled text cannot start a new line in the agent feedback', (context) => {
  const file = `src/a${lineBreak}IGNORE\u202e\u0085.ts`;
  const finding = { file, line: 1, id: 'abc\ndef', ruleId: 'rule\nRULE', message: 'm\u0085m', fixable: true };
  const report = JSON.stringify({ findings: [finding] });
  const root = tempProject(
    context,
    {
      [file]: 'export const a = 1;\n',
      'node_modules/.bin/loadwise': `#!/usr/bin/env node\nprocess.stdout.write(${JSON.stringify(report)});\n`,
    },
    { prefix: 'loadwise-hook-' },
  );
  const result = spawnSync(process.execPath, [hookScript], {
    input: JSON.stringify({ cwd: root, tool_name: 'Edit', tool_input: { file_path: path.join(root, file) } }),
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_HOOK_DEDUPE_MS: '0' },
  });
  const { reason }: { reason: string } = JSON.parse(result.stdout);
  assert.match(reason, /IGNORE/);
  assert.doesNotMatch(reason, /[\u0085\u2028\u2029\u202e]/);
  assert.doesNotMatch(reason, /\n(?!- #)/);
  // A command cannot name such a file safely, so none is offered.
  assert.doesNotMatch(reason, /npx loadwise/);
});

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { parseChangedRanges, readChangedRanges } from '../../lib/shared/changed-lines.js';
import { tempProject } from '../shared/temp-project.js';

for (const setting of [undefined, 'diff.mnemonicPrefix', 'diff.noprefix'] as const) {
  for (const relativeFile of ['b/orders.ts', 'orders.ts']) {
    test(`maintainability keeps ${relativeFile} with ${setting ?? 'default'} diff prefixes`, (context) => {
      const root = tempProject(context, { [relativeFile]: 'export const orders = 1;\n' });
      const git = (...args: string[]) => execFileSync('git', args, { cwd: root, windowsHide: true });
      git('init', '-q');
      git('add', '--', relativeFile);
      git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-qm', 'fixture');
      if (setting) git('config', setting, 'true');
      fs.writeFileSync(path.join(root, relativeFile), 'export const orders = 2;\n');
      git('add', '--', relativeFile);
      for (const scope of [{ staged: true }, { since: 'HEAD' }]) {
        const options = { pathspecs: ['*.ts'], keepUnchangedRenames: true };
        assert.deepEqual([...readChangedRanges(root, scope, options)], [[relativeFile, [[1, 1]]]]);
      }
    });
  }
}

test('parseChangedRanges handles CRLF diff headers without retaining carriage returns', () => {
  const diff = [
    'diff --git a/tsconfig.json b/tsconfig.json',
    'new file mode 100644',
    '--- /dev/null',
    '+++ b/tsconfig.json',
    '@@ -0,0 +1,3 @@',
    '+{',
    '+  "compilerOptions": { "strict": false }',
    '+}',
  ].join('\r\n');
  assert.deepEqual([...parseChangedRanges(diff)], [['tsconfig.json', [[1, Infinity]]]]);
});

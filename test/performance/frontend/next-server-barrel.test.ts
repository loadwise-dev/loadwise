import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { analyzeSources } from '../../../lib/performance/projects.js';
import { tempProject } from '../../shared/temp-project.js';

const config = JSON.stringify({
  compilerOptions: { target: 'ES2022', jsx: 'preserve', types: [] },
  include: ['**/*.tsx'],
});

test('frontend-barrel-heavy-import skips Next Server Component routes, not client routes or components', (context) => {
  const page = "import _ from 'lodash';\nexport default async function Page() { return <p>{_.upperFirst('x')}</p>; }\n";
  const root = tempProject(context, {
    'tsconfig.json': config,
    'package.json': '{"dependencies":{"next":"*"}}',
    'node_modules/lodash/index.d.ts': 'declare const _: { upperFirst(text: string): string }; export default _;',
    'app/page.tsx': page,
    'app/shop/layout.tsx': page,
    'app/client/page.tsx': `'use client';\n${page}`,
    'app/shop/card.tsx': page,
  });
  const output = analyzeSources({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  assert.deepEqual(
    output.findings
      .filter(({ ruleId }) => ruleId === 'frontend-barrel-heavy-import')
      .map(({ file }) => path.relative(root, file ?? '').replaceAll('\\', '/'))
      .sort(),
    ['app/client/page.tsx', 'app/shop/card.tsx'],
  );
});

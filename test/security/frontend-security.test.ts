import { spawnSync } from 'node:child_process';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { cliPath, parseSecReport } from './helpers.js';
import { tempProject } from '../shared/temp-project.js';

test('react-dangerously-set-inner-html: untyped automatic-runtime JSX counts as React when the project depends on it', (context) => {
  const view =
    'export const View = ({ html }: { html: string }) => <div dangerouslySetInnerHTML={{ __html: html }} />;\n';
  const tsconfig = JSON.stringify({ compilerOptions: { jsx: 'react-jsx', strict: false, noEmit: true } });
  const scan = (manifest: object) => {
    const project = tempProject(
      context,
      { 'package.json': JSON.stringify(manifest), 'tsconfig.json': tsconfig, 'view.tsx': view },
      { prefix: 'loadwise-app-' },
    );
    const run = spawnSync(process.execPath, [cliPath, 'sec', '--json', '--include-contextual', 'view.tsx'], {
      cwd: project,
      encoding: 'utf8',
      windowsHide: true,
    });
    const { findings } = parseSecReport(run.stdout);
    return findings.filter(({ ruleId }) => ruleId === 'react-dangerously-set-inner-html').length;
  };
  assert.equal(scan({ private: true, dependencies: { react: '^18.3.0' } }), 1);
  assert.equal(scan({ private: true, dependencies: { 'solid-js': '^1.8.0' } }), 0);
});

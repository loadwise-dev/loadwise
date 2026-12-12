import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { test } from 'node:test';
import { cliEntryPath, packageRoot } from '../../lib/shared/package-root.js';

const guard =
  'data:text/javascript,' +
  encodeURIComponent(`
  import { registerHooks } from 'node:module';
  registerHooks({resolve(specifier, context, next) {
    if (specifier === 'typescript') throw new Error('TypeScript loaded during startup');
    return next(specifier, context);
  }});
`);

for (const flag of ['--help', '--version', 'import']) {
  test(flag + ' does not initialize TypeScript', () => {
    const args =
      flag === 'import'
        ? [
            '--input-type=module',
            '-e',
            `
        const { scan } = await import('./dist/lib/shared/node-scan.js');
        const result = await scan({directory:'package.json'});
        if (result.status !== 'invalid-input') throw new Error(result.status);
        const clean = await scan({directory: 'examples/clean',checkers:['perf']});
        if (clean.status !== 'complete' || clean.exitCode !== 0) throw new Error(clean.notes);
      `,
          ]
        : [cliEntryPath, flag];
    const result = spawnSync(process.execPath, ['--import', guard, ...args], { cwd: packageRoot, encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
    assert.doesNotMatch(result.stderr, /TypeScript loaded during startup/);
  });
}

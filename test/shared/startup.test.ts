import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import nodeModule from 'node:module';
import { test } from 'node:test';
import { dispatch } from '../../lib/shared/cli-dispatch.js';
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

test('checker dispatch enables a cold compile cache before import and respects help and cache settings', async (context) => {
  const previous = process.env.NODE_DISABLE_COMPILE_CACHE;
  context.after(() => {
    if (previous === undefined) delete process.env.NODE_DISABLE_COMPILE_CACHE;
    else process.env.NODE_DISABLE_COMPILE_CACHE = previous;
  });
  delete process.env.NODE_DISABLE_COMPILE_CACHE;
  const events: string[] = [];
  let cacheDirectory: string | undefined;
  context.mock.method(nodeModule, 'getCompileCacheDir', () => cacheDirectory);
  context.mock.method(nodeModule, 'enableCompileCache', () => {
    events.push('enable');
    cacheDirectory = packageRoot;
    return { status: nodeModule.constants.compileCacheStatus.ENABLED, directory: cacheDirectory };
  });
  // The commands below are refused before they scan or watch anything.
  async function startup(...args: string[]) {
    await assert.rejects(dispatch(args));
    return events.splice(0);
  }
  for (const command of ['perf', 'rel', 'a11y']) {
    cacheDirectory = undefined;
    assert.deepEqual(await startup(command, '--watch', '--yes'), ['enable']);
    assert.deepEqual(await startup(command, '--watch', '--yes'), []);
  }
  cacheDirectory = undefined;
  assert.deepEqual(await startup('perf', '--watch', '--version'), []);
  process.env.NODE_DISABLE_COMPILE_CACHE = '1';
  assert.deepEqual(await startup('perf', '--watch', '--yes'), []);
});

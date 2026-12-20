import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { loadPolicy } from '../../lib/maintainability/project.js';
import { scanChangedFiles } from '../../lib/maintainability/scan-changed.js';
import { scan } from '../../lib/maintainability/scan.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';

const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
const invalidLimit = { name: 'CliUsageError', message: 'LOADWISE_MAINT_WORKERS must be a positive integer.' };

for (const engine of ['js', 'go']) {
  test(`${engine} validates the worker limit on full scans and changed-file fallbacks`, async (context) => {
    const original = process.env;
    context.after(() => {
      process.env = original;
    });
    process.env = { ...original, LOADWISE_ENGINE: engine, LOADWISE_MAINT_WORKERS: 'bogus' };
    const root = tempProject(context, { 'index.js': 'export const value = 1;\n' });
    const policy = loadPolicy();
    await assert.rejects(scan(root, policy), invalidLimit);
    await assert.rejects(scanChangedFiles(root, policy, ['index.js'], { parallelFrom: 1 }), invalidLimit);

    const skip =
      engine === 'go' && !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary) && 'Go engine is not built';
    await context.test('small changed scans ignore the limit and empty values use the default', { skip }, async () => {
      const changed = await scanChangedFiles(root, policy, ['index.js'], { mayEnableRule: () => false });
      assert.equal(changed.scannedFiles, 1);
      process.env.LOADWISE_MAINT_WORKERS = '';
      assert.equal((await scan(root, policy)).scannedFiles, 1);
    });
  });
}

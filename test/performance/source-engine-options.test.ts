import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { parseArgs } from 'node:util';
import { sourceCheckOptions, validateSourceOptions } from '../../lib/performance/analysis/source-options.js';
import { plannedScanEngine } from '../../lib/performance/engine/go-engine.js';
import { packagePath } from '../../lib/shared/package-root.js';
import type { CheckerResult } from '../../types/scan.js';

test('the public checker result type and JSON schema accept Go reports', () => {
  const report: CheckerResult = { findings: [], engine: 'go' };
  const schema = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.checker.schema.json'), 'utf8'));
  assert.ok(schema.properties.engine.enum.includes(report.engine));
});

for (const command of ['perf', 'rel', 'a11y'] as const) {
  function parseEngine(...args: string[]) {
    const { values, positionals } = parseArgs({ args, options: sourceCheckOptions, allowPositionals: true });
    return validateSourceOptions(values, positionals, {}, command).engine;
  }

  test(`${command} inherits Go only when no engine is requested`, (context) => {
    const previous = process.env.LOADWISE_ENGINE;
    context.after(() => {
      if (previous === undefined) delete process.env.LOADWISE_ENGINE;
      else process.env.LOADWISE_ENGINE = previous;
    });
    for (const engine of ['js', 'auto', 'native', '--native']) {
      assert.equal(parseEngine('--engine', 'go'), 'js');
      assert.equal(plannedScanEngine(), 'go');
      assert.equal(parseEngine(), 'auto');
      assert.equal(plannedScanEngine(), 'go');
      if (engine === '--native') assert.equal(parseEngine('--native'), 'native');
      else assert.equal(parseEngine(`--engine=${engine}`), engine);
      assert.equal(plannedScanEngine(), 'js', engine);
    }
    assert.throws(() => parseEngine('--engine', 'other'), /--engine must be auto, native, js or go/);
    assert.equal(parseEngine('--engine', 'go', '--watch'), 'js');
    assert.equal(plannedScanEngine(), 'go');
    assert.equal(parseEngine('--engine', 'js', '--watch'), 'js');
    assert.equal(plannedScanEngine(), 'js');
    assert.throws(() => parseEngine('--engine', 'go', '--only', 'unknown'), /--only is only valid with --fix/);
    assert.equal(plannedScanEngine(), 'js');
  });
}

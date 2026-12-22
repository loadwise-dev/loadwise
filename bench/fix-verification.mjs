import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { spawnSync } from 'node:child_process';
import { performance } from 'node:perf_hooks';
import { createRequire } from 'node:module';
import { createTempDirectory, removeTempDirectory } from '../dist/test/shared/temp-project.js';

const localImplementation = fileURLToPath(new URL('../dist/lib/shared/fix.js', import.meta.url));
const scenarios = ['clean', 'formatted', 'earlier-file-error'];
const backgroundModuleCount = 32;
const cleanBatchSize = 8;

function finding(id, ...changes) {
  return { id, file: changes[0].file, ruleId: 'benchmark-fix', message: id, fix: { changes } };
}

function fixture(root, scenario) {
  const config = path.join(root, 'tsconfig.json');
  fs.writeFileSync(config, JSON.stringify({ compilerOptions: { strict: true, types: [] } }));
  for (let index = 0; index < backgroundModuleCount; index++) {
    fs.writeFileSync(path.join(root, `module-${index}.ts`), `export const item = { value: ${index} };\n`);
  }
  if (scenario !== 'earlier-file-error') {
    return Array.from({ length: cleanBatchSize }, (_, index) => {
      const file = `edit-${index}.ts`;
      fs.writeFileSync(path.join(root, file), 'export const value = 1;\n');
      return finding(file, { file, line: 1, before: 'export const value = 1;', after: 'export const value={key:2}' });
    });
  }
  fs.writeFileSync(path.join(root, 'route.ts'), "import { read } from './reader.js';\nexport const value = read();\n");
  fs.writeFileSync(path.join(root, 'reader.ts'), "export function read() {\n  const label = 'old';\n  return 1;\n}\n");
  fs.writeFileSync(path.join(root, 'helper.ts'), "export function label() {\n  return 'old';\n}\n");
  return [
    finding(
      'prepare',
      {
        file: 'route.ts',
        line: 2,
        before: 'export const value = read();',
        after: 'export const value: number = read();',
      },
      {
        file: 'reader.ts',
        line: 2,
        before: "  const label = 'old';\n  return 1;",
        after: "  try {\n    const label = 'old';\n    return 1;\n  } finally {}",
      },
      {
        file: 'helper.ts',
        line: 2,
        before: "  return 'old';",
        after: "  try {\n    return 'old';\n  } finally {}",
      },
    ),
    finding('safe-reader', {
      file: 'reader.ts',
      line: 2,
      before: "  const label = 'old';",
      after: "  const label = 'new';",
    }),
    finding('safe-helper', { file: 'helper.ts', line: 2, before: "  return 'old';", after: "  return 'new';" }),
    finding('break-route', { file: 'reader.ts', line: 3, before: '  return 1;', after: "  return 'wrong';" }),
  ];
}

async function measure(scenario, implementation) {
  const { applyBulkFixes } = await import(pathToFileURL(implementation).href);
  const requireFromImplementation = createRequire(implementation);
  const root = createTempDirectory('loadwise-fix-verification-bench-');
  try {
    const fixes = fixture(root, scenario);
    const format = scenario === 'formatted';
    if (format) {
      const prettierShim = path.join(root, 'node_modules', 'prettier');
      fs.mkdirSync(prettierShim, { recursive: true });
      fs.writeFileSync(path.join(prettierShim, 'package.json'), '{"name":"prettier","main":"index.js"}');
      fs.writeFileSync(
        path.join(prettierShim, 'index.js'),
        `module.exports = require(${JSON.stringify(requireFromImplementation.resolve('prettier'))});`,
      );
    }
    const started = performance.now();
    const outcome = applyBulkFixes(fixes, root, { format });
    const milliseconds = performance.now() - started;
    const applied = outcome.applied.map(({ id }) => id);
    const refusals = outcome.refused.map(({ finding: { id }, reason }) => ({
      id,
      reason: reason.replaceAll(root, '.'),
    }));
    const outputs = outcome.updates.map(({ file, after }) => [path.relative(root, file), after]);
    assert.deepEqual(
      applied,
      fixes.map(({ id }) => id).filter((id) => id !== 'break-route'),
    );
    if (scenario === 'earlier-file-error') {
      assert.equal(refusals.length, 1);
      assert.match(refusals[0].reason, /route\.ts.*earlier staged edit.*TS2322/);
    } else assert.deepEqual(refusals, []);
    if (format) assert.match(outputs[0][1], /value = \{ key: 2 \}/);
    return {
      scenario,
      milliseconds,
      peakRssKiB: process.resourceUsage().maxRSS,
      behavior: { applied, refusals, outputs },
    };
  } finally {
    removeTempDirectory(root);
  }
}

const [mode, first, second] = process.argv.slice(2);
if (mode === '--scenario') {
  if (!scenarios.includes(first)) throw new Error(`Expected --scenario ${scenarios.join('|')}`);
  console.log(JSON.stringify(await measure(first, path.resolve(second ?? localImplementation))));
} else {
  if (mode && (mode !== '--baseline' || !first || second))
    throw new Error('Expected --baseline <path to built lib/shared/fix.js>');
  const run = (scenario, implementation) => {
    const child = spawnSync(
      process.execPath,
      [fileURLToPath(import.meta.url), '--scenario', scenario, implementation],
      { encoding: 'utf8', timeout: 90_000 },
    );
    if (child.error) throw child.error;
    assert.equal(child.status, 0, child.stderr);
    return JSON.parse(child.stdout);
  };
  const results = scenarios.map((scenario) => {
    const current = run(scenario, localImplementation);
    const baseline = first ? run(scenario, path.resolve(first)) : undefined;
    if (baseline) assert.deepEqual(current.behavior, baseline.behavior);
    const { behavior: _current, ...currentStats } = current;
    if (!baseline) return { current: currentStats };
    const { behavior: _baseline, ...baselineStats } = baseline;
    return { current: currentStats, baseline: baselineStats };
  });
  console.log(JSON.stringify({ node: process.version, results }, null, 2));
}

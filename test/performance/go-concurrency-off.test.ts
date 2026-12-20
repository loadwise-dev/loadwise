import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { selectGoEngine } from '../../lib/performance/engine/go-engine.js';
import type { ProgramJob } from '../../lib/performance/parallel/program-job.js';
import { describePolicy } from '../../lib/performance/parallel/worker-policy.js';
import {
  accessibilityAnalyzer,
  analyzeSources,
  performanceAnalyzers,
  reliabilityAnalyzer,
  reliabilityAnalyzers,
} from '../../lib/performance/projects.js';
import { analyzeFile as analyzeSecurityFile } from '../../lib/security/analyze.js';
import { packagePath } from '../../lib/shared/package-root.js';
import type { SourceAnalyzer } from '../../lib/performance/types/source-analyzer.js';
import { tempProject } from '../shared/temp-project.js';

const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
const skip = !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary) && 'Go engine is not built';

function serialGo(context: TestContext) {
  for (const key of ['LOADWISE_ENGINE', 'LOADWISE_CONCURRENCY', 'LOADWISE_INTERNAL_ENGINE_SESSION']) {
    const previous = process.env[key];
    context.after(() => {
      if (previous === undefined) delete process.env[key];
      else process.env[key] = previous;
    });
  }
  selectGoEngine();
  process.env.LOADWISE_CONCURRENCY = 'off';
  // One spawnSync call per request, which the tests read.
  process.env.LOADWISE_INTERNAL_ENGINE_SESSION = '0';
}

test('Go with concurrency off still rejects a policy built in code', (context) => {
  serialGo(context);
  const root = tempProject(context, { 'app.ts': 'export const value = 1;\n' });
  const files = [path.join(root, 'app.ts')];
  assert.throws(() => analyzeSources({ files, policy: { isRuleEnabled: () => true } }), {
    message: '--engine go requires supported analyzers and a policy loaded from settings.',
  });
});

interface ProgramRequest {
  concurrency: number;
  pillars: string[];
  jobs: ProgramJob[];
}

const securityAnalyzer: SourceAnalyzer = { pillar: 'security', analyzeFile: analyzeSecurityFile };
// `loadwise sec` alone, and the shared source pass `check` runs (`perf --with rel,sec,a11y`).
const sharedSourcePass = [...performanceAnalyzers, reliabilityAnalyzer, securityAnalyzer, accessibilityAnalyzer];

for (const analyzers of [
  performanceAnalyzers,
  reliabilityAnalyzers,
  [accessibilityAnalyzer],
  [securityAnalyzer],
  sharedSourcePass,
]) {
  const pillars = analyzers.map(({ pillar }) => pillar);
  test(`Go concurrency off scans the ${pillars.join('/')} programs one at a time, in order`, { skip }, (context) => {
    serialGo(context);
    const config = JSON.stringify({
      compilerOptions: { allowJs: true, types: [] },
      files: ['globals.d.ts', 'chosen.ts', 'other.ts'],
    });
    const root = tempProject(context, {
      'first/tsconfig.json': config,
      'first/globals.d.ts': 'declare const label: string;\n',
      'first/chosen.ts': 'export const first = label;\n',
      'first/other.ts': 'const bad = ;\n',
      'second/tsconfig.json': config,
      'second/globals.d.ts': 'declare const count: number;\n',
      'second/chosen.ts': 'export const second = count;\n',
      'second/other.ts': 'const bad = ;\n',
    });
    const project = ['first', 'second'].map((folder) => path.join(root, folder, 'tsconfig.json'));
    const spawn = context.mock.method(childProcess, 'spawnSync');
    syncBuiltinESMExports();
    context.after(() => {
      spawn.mock.restore();
      syncBuiltinESMExports();
    });
    const result = analyzeSources({
      project,
      files: [],
      analyzers,
      onlyFiles: (file) => path.basename(file) === 'chosen.ts',
      policy: describePolicy({}, { settingsDirectory: root }),
    });
    assert.equal(result.scannedFiles, project.length);
    assert.equal(result.skippedFiles, undefined);

    const requests = spawn.mock.calls.flatMap(({ arguments: [, args, options] }) => {
      if (args?.[0] !== 'scan' || typeof options?.input !== 'string') return [];
      const request: ProgramRequest = JSON.parse(options.input);
      return request.jobs ? [request] : [];
    });
    // Each program goes out as the main-thread scan would build it, so its notes print in the same place.
    assert.equal(requests.length, project.length);
    for (const [index, request] of requests.entries()) {
      assert.equal(request.concurrency, 1);
      assert.deepEqual(request.pillars, pillars);
      assert.equal(request.jobs.length, 1);
      const [job] = request.jobs;
      const folder = path.dirname(project[index]);
      const chosen = path.join(folder, 'chosen.ts');
      assert.equal(job.config, project[index]);
      assert.deepEqual(
        job.roots.map((file) => path.resolve(file)),
        [path.join(folder, 'globals.d.ts'), chosen],
      );
      assert.deepEqual(
        job.inputs.map((file) => path.resolve(file)),
        [chosen],
      );
    }
  });
}

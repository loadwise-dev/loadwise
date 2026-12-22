import assert from 'node:assert/strict';
import { once } from 'node:events';
import { registerHooks } from 'node:module';
import test from 'node:test';
import { isMainThread, Worker } from 'node:worker_threads';
import ts from 'typescript';
import { analyzersFor } from '../../lib/performance/parallel/worker-analyzers.js';

if (isMainThread) {
  test('planning and worker selection keep JS rules deferred until the selected analyzers run', async () => {
    // Exercise the worker loader with an empty module cache even when other tests share this process.
    const worker = new Worker(new URL(import.meta.url));
    const [exitCode] = await once(worker, 'exit');
    assert.equal(exitCode, 0);
  });
} else {
  const requests: string[] = [];
  const missingModule = new Error('failed to load the reliability analyzer');
  let blockReliability = true;
  registerHooks({
    resolve(specifier, parent, nextResolve) {
      if (parent.parentURL?.includes('/performance/program-scan.') && specifier.endsWith('/analyze.js')) {
        requests.push(specifier);
        if (blockReliability && specifier === '../reliability/analyze.js') throw missingModule;
      }
      return nextResolve(specifier, parent);
    },
  });
  test('the worker loads each analyzer on first use', async () => {
    const { performanceAnalyzers, reliabilityAnalyzers, accessibilityAnalyzer, scanProgram } =
      await import('../../lib/performance/projects.js');
    const selected = await analyzersFor(['performance', 'reliability', 'accessibility']);
    assert.equal(selected[0], performanceAnalyzers[0]);
    assert.equal(selected[0], reliabilityAnalyzers[0]);
    assert.equal(selected[1], reliabilityAnalyzers[1]);
    assert.equal(selected[2], accessibilityAnalyzer);
    assert.deepEqual(
      selected.map((analyzer) => ({ ...analyzer }).pillar),
      ['performance', 'reliability', 'accessibility'],
    );
    assert.deepEqual(requests, []);

    const options = { noLib: true, types: [], jsx: ts.JsxEmit.Preserve };
    const host = ts.createCompilerHost(options);
    const source = ts.createSourceFile(
      'Logo.tsx',
      'export const Logo = () => <img src="logo.png" />;',
      ts.ScriptTarget.Latest,
      true,
    );
    host.getSourceFile = (filename) => (filename === source.fileName ? source : undefined);
    const program = ts.createProgram([source.fileName], options, host);
    const direct = { ...accessibilityAnalyzer }.analyzeFile(program, source);
    assert.deepEqual(
      direct.map((finding) => finding.ruleId),
      ['a11y-img-missing-alt'],
    );
    assert.deepEqual(requests, ['../accessibility/analyze.js']);
    assert.throws(() => scanProgram({ program, analyzers: reliabilityAnalyzers, skippedFiles: [] }), missingModule);
    blockReliability = false;
    scanProgram({ program, analyzers: reliabilityAnalyzers });
    const shared = scanProgram({ program, analyzers: selected });
    assert.ok(
      shared.findings.some(
        (finding) => finding.pillar === 'accessibility' && finding.ruleId === 'a11y-img-missing-alt',
      ),
    );
    assert.deepEqual(requests, [
      '../accessibility/analyze.js',
      './analyze.js',
      '../reliability/analyze.js',
      '../reliability/analyze.js',
    ]);
  });
}

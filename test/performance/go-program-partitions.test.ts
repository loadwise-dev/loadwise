import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { runInGoEngine } from '../../lib/performance/engine/go-engine.js';
import { planGoPrograms, runGoPrograms } from '../../lib/performance/engine/go-programs.js';
import { detachPlans } from '../../lib/performance/parallel/finding-plans.js';
import type { ProgramJob } from '../../lib/performance/parallel/program-job.js';
import type { ProgramWorkerSettings } from '../../lib/performance/parallel/program-messages.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { resetCoverageNotes } from '../../lib/shared/reporting/coverage-notes.js';
import { tempProject } from '../shared/temp-project.js';

const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
const skip = !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary) && 'Go engine is not built';
const resources = { cpus: 8, freeMemoryBytes: 16 * 1024 ** 3 };
const settings: ProgramWorkerSettings = {
  pillars: ['performance', 'reliability'],
  reviewFixes: true,
  separatesAnalyzerSkips: true,
  sqlParser: false,
  watchesReads: false,
};

function reader(caught: string) {
  return `import { readFileSync } from 'node:fs';
export async function read(filename: string) {
  try {
    return readFileSync(filename);
  } catch (${caught}) {
    throw new Error('read failed');
  }
}
`;
}

function project(context: TestContext): ProgramJob {
  const compilerOptions = {
    target: 'ES2022',
    module: 'NodeNext',
    jsx: 'preserve',
    strict: true,
    types: ['missing-loadwise-types'],
  };
  // Each part needs at least 256 inputs. Put findings in reverse filename order and the email route in part two.
  const fillers = Array.from({ length: 512 }, (_, index) => [`module-${index}.ts`, 'export {};\n']);
  const sources: Record<string, string> = {
    'src/z-first.ts': "import 'redis'; import 'pg';\n" + reader('firstFailure'),
    'z-invalid.ts': 'const bad = ;\n',
    ...Object.fromEntries(fillers),
    'a-second.ts': "import 'pg'; import 'mysql2';\n" + reader('secondFailure'),
    'a-invalid.ts': '\nconst bad = ;\n',
    'WelcomeEmail.tsx': 'export const WelcomeEmail = () => null;\n',
    'templates.ts': "export { WelcomeEmail } from './WelcomeEmail';\n",
    'registry.ts': "import { WelcomeEmail } from './templates';\nexport const templates = [WelcomeEmail];\n",
  };
  const root = tempProject(context, { 'tsconfig.json': JSON.stringify({ compilerOptions }), ...sources });
  const inputs = Object.keys(sources).map((name) => path.join(root, name));
  return {
    index: 7,
    config: path.join(root, 'tsconfig.json'),
    inputs,
    roots: inputs,
    settings: {},
    virtualScripts: [],
    sharesLibs: false,
    recordsSchemaToolingFiles: true,
    enablesSchemaTooling: false,
    recordsEmails: true,
    sourceBytes: Object.values(sources).reduce((bytes, text) => bytes + Buffer.byteLength(text), 0),
  };
}

test(
  'real Go partitions preserve program diagnostics, facts, finding order and attached plans',
  { skip },
  (context) => {
    context.after(resetCoverageNotes);
    const job = project(context);
    const run = (scan: () => ReturnType<typeof runInGoEngine>) => {
      resetCoverageNotes();
      const results = scan();
      assert.deepEqual([...results.keys()], [job.index]);
      const result = results.get(job.index);
      assert.equal(result?.kind, 'outcome', result?.kind === 'error' ? result.message : undefined);
      return { ...result, attached: detachPlans(result.outcome.findings) };
    };

    const full = run(() => runInGoEngine([job], 1, settings));
    const { outcome, stderr, attached } = full;
    assert.equal(outcome.scanned.length, job.inputs.length - 2);
    assert.deepEqual(outcome.unresolvedPackages, ['redis', 'pg', 'mysql2']);
    assert.equal(outcome.emailRoutes.length, 1);
    assert.equal(path.basename(outcome.emailRoutes[0][0]), 'WelcomeEmail.tsx');
    assert.ok(outcome.emailRoutes[0][1]?.includes('registry.ts'));
    assert.equal(outcome.skippedFiles.length, 2);
    assert.match(outcome.skippedFiles[0].reason, /z-invalid\.ts\(1,13\)/);
    assert.match(outcome.skippedFiles[1].reason, /a-invalid\.ts\(2,13\)/);
    assert.deepEqual(stderr, [
      'Note: type libraries not installed (missing-loadwise-types); analysis continued without them.',
      ...outcome.skippedFiles.map(({ reason }) => `Note: ${reason} Skipped that file, which does not parse.`),
    ]);
    assert.ok(outcome.findings.some(({ ruleId }) => ruleId === 'node-sync-fs-in-async'));
    assert.deepEqual(
      attached.map(([index, { errorCause }]) => {
        const finding = outcome.findings[index];
        assert.equal(finding.ruleId, 'error-rethrown-without-cause');
        return [path.basename(finding.file ?? ''), errorCause?.edit.text.match(/cause: (\w+)/)?.[1]];
      }),
      [
        ['a-second.ts', 'secondFailure'],
        ['z-first.ts', 'firstFailure'],
      ],
    );

    for (const workers of [1, 2]) {
      const plan = planGoPrograms([job], workers, settings, resources);
      assert.equal(plan.workers, workers);
      assert.equal(plan.jobs.length, workers);
      assert.deepEqual(
        run(() => runGoPrograms([job], workers, settings, resources)),
        full,
      );
    }

    // Repeating the first input across the split would report its findings twice. Keep the compiler's deduplication.
    const repeated = { ...job, inputs: [...job.inputs, job.inputs[0]] };
    assert.equal(planGoPrograms([repeated], 2, settings, resources).jobs.length, 1);
    assert.deepEqual(
      run(() => runGoPrograms([repeated], 2, settings, resources)),
      full,
    );
  },
);

test('Go partitions preserve both explicit roots of a directory alias', { skip }, (context) => {
  context.after(resetCoverageNotes);
  const job = project(context);
  const original = job.inputs[0];
  const directory = path.dirname(original);
  const link = path.join(path.dirname(directory), 'alias');
  try {
    fs.symlinkSync(directory, link, process.platform === 'win32' ? 'junction' : 'dir');
  } catch (error) {
    if (error instanceof Error && 'code' in error && (error.code === 'EPERM' || error.code === 'ENOTSUP'))
      return context.skip('Directory links are unavailable');
    throw error;
  }
  const alias = path.join(link, path.basename(original));
  assert.equal(fs.realpathSync.native(alias), fs.realpathSync.native(original));
  const inputs = [...job.inputs, alias];
  const linked = { ...job, roots: inputs, inputs };
  const plan = planGoPrograms([linked], 2, settings, resources);
  assert.equal(plan.jobs.length, 2);
  assert.ok(plan.jobs[0].inputs.includes(original));
  assert.ok(plan.jobs[1].inputs.includes(alias));

  resetCoverageNotes();
  const full = runInGoEngine([linked], 1, settings).get(job.index);
  assert.equal(full?.kind, 'outcome');
  // Explicit roots identify source files by their compiler paths, even when the underlying file is the same.
  const reads = full.outcome.findings.filter(({ ruleId }) => ruleId === 'node-sync-fs-in-async');
  assert.deepEqual(
    reads.flatMap(({ file }) => (file && path.basename(file) === path.basename(original) ? [path.resolve(file)] : [])),
    [alias, original],
  );
  resetCoverageNotes();
  assert.deepEqual(runGoPrograms([linked], 2, settings, resources).get(job.index), full);
});

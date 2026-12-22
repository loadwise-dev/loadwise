import assert from 'node:assert/strict';
import childProcess, { type SpawnSyncOptions } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { mock, test } from 'node:test';
import { checkStandaloneInGoEngine, runInGoEngine, runScanKind } from '../../lib/performance/engine/go-engine.js';
import { collectObservations } from '../../lib/shared/analysis/scan-cache-observations.js';
import { watchesSourceReads } from '../../lib/shared/analysis/scan-cache-sources.js';
import { isOutsideSourceSignal, sourceWatchSpawn } from '../../lib/shared/system/source-observation.js';

const probeFlag = '--probe-go-inputs';
const outsideSchema = path.join(os.tmpdir(), `go-observations-${process.pid}`, 'custom.schema');
const scans = ['program', 'standalone', 'maint', 'markup'] as const;
type Scan = (typeof scans)[number];
// Real directories distinguish a listing (membership) from a directory probe (identity only).
const directories: Record<Scan, string> = {
  program: 'engine',
  standalone: 'analysis',
  maint: 'collections',
  markup: 'frontend',
};
const invalidInputs = [
  undefined, // Older protocol 3 engines have no aggregate field.
  null,
  { files: [], listings: [] }, // A partial aggregate does not certify directory probes.
  { files: [], probes: [] },
  { files: 'file.ts', listings: [], probes: [] },
  { files: [null], listings: [], probes: [] },
  { files: [], listings: [''], probes: [] },
  { files: [], listings: [42], probes: [] },
  { files: [], listings: [], probes: 'folder' },
  { files: [], listings: [], probes: [''] },
  { files: [], listings: [], probes: [42] },
];

const ambiguousCompletions = ['premature', 'duplicate', 'conflicting', 'misplaced'] as const;
type Completion = (typeof ambiguousCompletions)[number];

function repliesFor(result: object, observedInputs: unknown, completion?: Completion) {
  const done = { kind: 'done', observedInputs };
  const otherInputs = { files: [path.join(import.meta.dirname, 'other.ts')], listings: [], probes: [] };
  switch (completion) {
    case 'premature':
      return [done, result];
    case 'duplicate':
      return [result, done, done];
    case 'conflicting':
      return [result, done, { ...done, observedInputs: otherInputs }];
    case 'misplaced':
      return [{ ...result, observedInputs: otherInputs }, done];
    default:
      return [result, done];
  }
}

function checkScan(scan: Scan, watched: boolean) {
  if (scan === 'program') {
    const job = {
      index: 0,
      sourceBytes: 1,
      roots: [],
      inputs: [],
      settings: {},
      virtualScripts: [],
      sharesLibs: false,
      recordsSchemaToolingFiles: false,
      enablesSchemaTooling: false,
      recordsEmails: false,
    };
    const result = runInGoEngine([job], 1, {
      pillars: ['performance', 'reliability', 'accessibility'],
      reviewFixes: false,
      separatesAnalyzerSkips: false,
      sqlParser: false,
      watchesReads: watched,
    });
    assert.equal(result.get(job.index)?.kind, 'outcome');
  } else if (scan === 'standalone') {
    assert.equal(checkStandaloneInGoEngine(['standalone.ts']).length, 1);
  } else {
    assert.deepEqual(runScanKind(scan, {}).result, { findings: [] });
  }
}

function probeEngine(mode: string) {
  const watched = mode !== 'unwatched';
  assert.equal(watchesSourceReads(), watched);
  let observedInputs: unknown;
  let completion: Completion | undefined;
  mock.method(childProcess, 'spawnSync', (_binary: string, args: string[], options: SpawnSyncOptions) => {
    assert.deepEqual(args, ['scan']);
    const request = JSON.parse(String(options.input));
    assert.equal(request.version, 4);
    assert.equal(request.omitInputs, true);
    assert.equal(request.watchInputs, watched ? true : undefined);
    const result = request.scans
      ? { kind: 'scan', scan: request.scans[0].kind, result: { findings: [] } }
      : request.standalone
        ? { kind: 'standalone', standalone: [{ file: 'standalone.ts' }] }
        : {
            kind: 'outcome',
            outcome: { index: 0, groups: [], scanned: [], skippedFiles: [], analyzerSkips: {} },
          };
    const output = [{ kind: 'hello', version: 4 }, ...repliesFor(result, observedInputs, completion)]
      .map((reply) => JSON.stringify(reply))
      .join('\n');
    return { status: 0, stdout: output, stderr: '' };
  });
  syncBuiltinESMExports();
  if (mode === 'outside') {
    // Even a failed FileExists for a configured schema can change a later scan.
    observedInputs = { files: [outsideSchema], listings: [], probes: [] };
    checkScan('program', watched);
    return;
  }
  for (const scan of scans) {
    if (mode === 'ambiguous') {
      observedInputs = { files: [path.join(import.meta.dirname, 'first.ts')], listings: [], probes: [] };
      for (completion of ambiguousCompletions) {
        if (scan === 'standalone' && completion !== 'misplaced')
          assert.throws(() => checkScan(scan, watched), /stopped early|invalid standalone reply/);
        else checkScan(scan, watched);
      }
      continue;
    }
    if (mode === 'malformed') {
      for (observedInputs of invalidInputs) checkScan(scan, watched);
      continue;
    }
    if (watched) {
      observedInputs = { files: [], listings: [], probes: [] };
      checkScan(scan, watched);
      observedInputs = {
        files: [path.join(import.meta.dirname, scan + '.ts')],
        listings: [path.join(import.meta.dirname, directories[scan])],
        probes: [path.join(import.meta.dirname, scan + '.probe'), path.join(import.meta.dirname, 'datastores')],
      };
    }
    checkScan(scan, watched);
  }
}

// The watcher installs process-wide hooks and reports to a parent over IPC. Keep both the hooks and the
// engine mock in a child, using the same preload and observation collector as a cached scan.
async function collectProbe(mode: 'watched' | 'malformed' | 'ambiguous' | 'outside' | 'unwatched') {
  const topLevel = mode === 'unwatched' ? '' : import.meta.dirname;
  const watch = sourceWatchSpawn({ topLevel, keyedFiles: [], onOutsideSource() {} });
  const child = childProcess.spawn(process.execPath, [...watch.execArgv, import.meta.filename, probeFlag, mode], {
    env: {
      ...process.env,
      ...watch.env,
      LOADWISE_ENGINE_BINARY: process.execPath,
      LOADWISE_INTERNAL_ENGINE_SESSION: '0',
    },
    stdio: ['ignore', 'ignore', 'inherit', 'ipc'],
    windowsHide: true,
  });
  const seen = new Map<string, string>();
  let refusals = 0;
  await new Promise<void>((resolve, reject) => {
    child.on('message', (message) => {
      if (isOutsideSourceSignal(message)) refusals++;
      if (!collectObservations(message, seen)) reject(new Error('Inconsistent Go input observations'));
    });
    child.on('error', reject);
    child.on('close', (code) => (code === 0 ? resolve() : reject(new Error(`Go input probe exited with ${code}`))));
  });
  return { seen, refusals };
}

if (process.argv[2] === probeFlag) {
  probeEngine(process.argv[3]);
} else {
  test('watched Go scans distinguish files, directory listings and probes in the done reply', async () => {
    const { seen, refusals } = await collectProbe('watched');
    assert.equal(refusals, 0);
    assert.ok(seen.has('datastores/'), 'a directory probe only depends on its identity');
    assert.equal(seen.has('datastores'), false);
    for (const scan of scans) {
      assert.ok(seen.has(scan + '.ts'), scan);
      assert.ok(seen.has(directories[scan]), scan);
      assert.ok(seen.has(scan + '.probe'), scan);
    }
  });

  test('an unkeyed outside custom.schema file vetoes caching regardless of extension', async () => {
    const { refusals } = await collectProbe('outside');
    assert.equal(refusals, 1);
  });

  test('missing or malformed Go observations keep scan results but veto report storage', async () => {
    const { refusals } = await collectProbe('malformed');
    assert.equal(refusals, scans.length * invalidInputs.length);
  });

  test('only one terminal done reply may supply the aggregate inputs for a watched request', async () => {
    const { refusals, seen } = await collectProbe('ambiguous');
    assert.equal(refusals, scans.length * ambiguousCompletions.length);
    assert.equal(seen.has('first.ts'), false);
    assert.equal(seen.has('other.ts'), false);
  });

  test('unwatched Go scans omit the watch flag and accept a plain done reply', async () => {
    const { seen, refusals } = await collectProbe('unwatched');
    assert.equal(refusals, 0);
    assert.equal(seen.size, 0);
  });
}

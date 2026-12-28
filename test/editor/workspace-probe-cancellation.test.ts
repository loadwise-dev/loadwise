import assert from 'node:assert/strict';
import { getEventListeners } from 'node:events';
import fs from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import { setImmediate } from 'node:timers/promises';
import { createScanSession } from '../../lib/editor/scan-session.js';
import { tempProject } from '../shared/temp-project.js';

for (const invalidated of [false, true]) {
  const description = invalidated
    ? 'a file-set change invalidates a pending workspace probe'
    : 'repeated ordinary saves reuse a pending workspace probe';
  test(description, async (context) => {
    const root = tempProject(context, {});
    const entered = Promise.withResolvers<void>();
    const release = Promise.withResolvers<void>();
    const finished = Promise.withResolvers<void>();
    const expectedScans = invalidated ? 2 : 17;
    context.mock.timers.enable({ apis: ['setTimeout'] });
    const raceReactions = new WeakMap<Promise<unknown>, number>();
    let maxReactions = 0;
    const probeEventTargets = new Set<EventTarget>();
    if (!invalidated) {
      const race = Promise.race.bind(Promise);
      context.mock.method(Promise, 'race', (values: Iterable<unknown>) => {
        const entries = [...values];
        for (const value of entries) {
          if (!(value instanceof Promise)) continue;
          const reactions = (raceReactions.get(value) ?? 0) + 1;
          raceReactions.set(value, reactions);
          maxReactions = Math.max(maxReactions, reactions);
        }
        return race(entries);
      });
      const addEventListener = EventTarget.prototype.addEventListener;
      context.mock.method(
        EventTarget.prototype,
        'addEventListener',
        function (this: EventTarget, ...args: Parameters<EventTarget['addEventListener']>) {
          if (args[0] === 'settled') probeEventTargets.add(this);
          addEventListener.call(this, ...args);
        },
      );
    }
    context.mock.method(fs, 'access', async () => {
      throw new Error('No project configuration');
    });
    let reads = 0;
    context.mock.method(fs, 'readdir', async () => {
      if (++reads === 1) {
        entered.resolve();
        await release.promise;
      }
      return [];
    });
    let scanCount = 0;
    const scan = createScanSession({
      root,
      name: 'workspace probe fixture',
      defaultCli: '',
      settings() {
        scanCount++;
        return { enabled: true, project: '', cli: '', severity: 'default', codeLens: true, useProjectCheckers: false };
      },
      log() {},
      logError(message) {
        assert.fail(message);
      },
      onReports() {},
      onStatus() {
        if (scanCount === expectedScans && !scan.isScanning()) finished.resolve();
      },
    });
    try {
      scan.schedule({ savedSource: 'orders.ts' });
      context.mock.timers.runAll();
      await entered.promise;
      for (let expectedScan = 2; expectedScan <= expectedScans; expectedScan++) {
        scan.schedule({ savedSource: 'orders.ts', filesAddedOrRemoved: invalidated });
        context.mock.timers.runAll();
        await setImmediate();
        assert.equal(scanCount, expectedScan, 'a new scan starts while the old directory read is blocked');
        assert.equal(reads, invalidated ? 2 : 1);
      }
      if (invalidated) assert.equal(scan.isScanning(), false, 'the replacement probe finished independently');
      assert.ok(
        maxReactions <= 1,
        'canceled saves accumulated ' + maxReactions + ' Promise.race reactions on one unresolved discovery',
      );
      const [probeEvents] = probeEventTargets;
      if (!invalidated) {
        assert.equal(probeEventTargets.size, 1);
        assert.ok(probeEvents);
        assert.equal(getEventListeners(probeEvents, 'settled').length, 1);
      }
      release.resolve();
      await finished.promise;
      if (probeEvents) assert.equal(getEventListeners(probeEvents, 'settled').length, 0);
    } finally {
      scan.dispose();
      release.resolve();
    }
  });
}

for (const [scenario, description] of Object.entries({
  initial: 'a save during the initial workspace read keeps its replacement deadline',
  replacement: 'a save during the replacement workspace read lets that scan finish',
  newKind: 'a new file kind starts fresh discovery without waiting on the invalidated replacement read',
})) {
  test(description, async (context) => {
    const cancelBeforeProbe = scenario !== 'initial';
    const root = tempProject(context, {});
    const entered = Promise.withResolvers<void>();
    const release = Promise.withResolvers<void>();
    context.mock.timers.enable({ apis: ['setTimeout'] });
    let reads = 0;
    context.mock.method(fs, 'readdir', async () => {
      if (++reads === 1) {
        entered.resolve();
        await release.promise;
      }
      return [];
    });
    let scans = 0;
    const completed: number[] = [];
    const session = createScanSession({
      root,
      name: 'autosave during discovery',
      defaultCli: '',
      settings: () => ({
        enabled: true,
        project: '',
        cli: '',
        severity: 'default',
        codeLens: true,
        useProjectCheckers: false,
      }),
      log() {},
      logError: assert.fail,
      onReports() {},
      onStatus() {
        if (!session.isScanning()) return;
        scans++;
        if (cancelBeforeProbe && scans === 1) session.schedule({ sourceEditsOnly: true });
      },
      onSuccess: () => completed.push(scans),
    });
    context.after(() => {
      release.resolve();
      session.dispose();
    });
    const first = session.scanNow();
    if (cancelBeforeProbe) {
      await first;
      context.mock.timers.runAll();
    }
    await entered.promise;
    if (scenario === 'newKind') {
      session.schedule({ savedSource: 'new.ts', sourceEditsOnly: true });
      context.mock.timers.runAll();
      await setImmediate();
      assert.equal(reads, 2);
      assert.deepEqual(completed, [3]);
      return;
    }
    session.schedule({ sourceEditsOnly: true });
    release.resolve();
    await setImmediate();
    if (!cancelBeforeProbe) {
      const autosaveIntervalMs = 100;
      context.mock.timers.tick(autosaveIntervalMs);
      session.schedule({ sourceEditsOnly: true });
      context.mock.timers.tick(autosaveIntervalMs);
      await setImmediate();
    }
    assert.deepEqual(completed, [2]);
  });
}

test('repeated invalidations keep only one independent replacement probe outstanding', async (context) => {
  const root = tempProject(context, {});
  const blocked = [Promise.withResolvers<void>(), Promise.withResolvers<void>()];
  const entered = [Promise.withResolvers<void>(), Promise.withResolvers<void>()];
  context.mock.timers.enable({ apis: ['setTimeout'] });
  context.mock.method(fs, 'access', async () => {
    throw new Error('No project configuration');
  });
  let reads = 0;
  context.mock.method(fs, 'readdir', async () => {
    const index = reads++;
    entered[index]?.resolve();
    await blocked[index]?.promise;
    return [];
  });
  const session = createScanSession({
    root,
    name: 'workspace probe fixture',
    defaultCli: '',
    settings: () => ({
      enabled: true,
      project: '',
      cli: '',
      severity: 'default',
      codeLens: true,
      useProjectCheckers: false,
    }),
    log() {},
    logError(message) {
      assert.fail(message);
    },
    onReports() {},
    onStatus() {},
  });
  function invalidate() {
    session.schedule({ filesAddedOrRemoved: true });
    context.mock.timers.runAll();
  }
  try {
    invalidate();
    await entered[0].promise;
    invalidate();
    await entered[1].promise;
    for (let count = 0; count < 3; count++) {
      invalidate();
      await setImmediate();
      assert.equal(reads, 2, 'an invalidated scan does not start a third directory read');
    }
    blocked[0].resolve();
    await setImmediate();
    assert.equal(reads, 3, 'only the newest requested probe starts when a slot frees');
    assert.equal(session.isScanning(), false);
  } finally {
    session.dispose();
    for (const release of blocked) release.resolve();
  }
});

test('mixed-language workspaces refresh polyglot security before Kotlin-capable reliability', async (context) => {
  const root = tempProject(context, {
    'loadwise.config.json': '{"checkers":["sec","rel"]}',
    'sample.py': 'print("sample")',
    'sample.kt': 'fun sample() = Unit',
  });
  // Answers both a folder check and a single checker command.
  const names = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'];
  const report = Object.fromEntries(names.map((name) => [name, { findings: [] }]));
  const cliDirectory = tempProject(context, {
    'scanner.cjs': `process.stdout.write(${JSON.stringify(JSON.stringify({ ...report, findings: [] }))});`,
  });
  const completed: string[] = [];
  const session = createScanSession({
    root,
    name: 'mixed workspace',
    defaultCli: '',
    settings: () => ({
      enabled: true,
      project: '',
      cli: path.join(cliDirectory, 'scanner.cjs'),
      severity: 'default',
      codeLens: true,
      useProjectCheckers: true,
    }),
    log(message) {
      if (message.includes('-polyglot')) completed.push(message);
    },
    logError(message) {
      assert.fail(message);
    },
    onReports() {},
    onStatus() {},
  });
  try {
    await session.scanNow();
    assert.deepEqual(completed, [
      'mixed workspace / loadwise sec-polyglot — 0 finding(s)',
      'mixed workspace / loadwise perf-polyglot-reliability — 0 finding(s)',
    ]);
  } finally {
    session.dispose();
  }
});

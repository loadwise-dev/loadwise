import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import { setImmediate } from 'node:timers/promises';
import { createProjectCheckerReader } from '../../lib/editor/project-policy.js';
import { createScanSession } from '../../lib/editor/scan-session.js';
import { tempProject } from '../shared/temp-project.js';

const packPath = 'team.loadwise-rules.json';
const ruleId = 'project-team--no-legacy';
const pack = JSON.stringify({
  version: 1,
  namespace: 'team',
  rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Use the supported package.' }],
});

test('a cancelled inherited editor policy read closes its file and fresh checks see the new parent', async (context) => {
  const root = tempProject(context, {
    'loadwise.config.json': '{"extends":"shared.json"}',
    'shared.json': '{"checkers":["sec"]}',
  });
  const inherited = await fs.realpath(path.join(root, 'shared.json'));
  const originalOpen = fs.open;
  const entered = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  const closed = Promise.withResolvers<void>();
  let first = true;
  const opens = context.mock.method(fs, 'open', async (...args: Parameters<typeof originalOpen>) => {
    const file = await originalOpen(...args);
    if (args[0] !== inherited || !first) return file;
    first = false;
    const close = file.close.bind(file);
    context.mock.method(file, 'close', async () => {
      await close();
      closed.resolve();
    });
    entered.resolve();
    await release.promise;
    return file;
  });
  const read = createProjectCheckerReader(root);
  const controller = new AbortController();
  const cancelled = assert.rejects(read(controller.signal), { name: 'AbortError' });
  try {
    await entered.promise;
    controller.abort();
    await cancelled;
    await fs.writeFile(inherited, '{"checkers":["maint"]}');
  } finally {
    release.resolve();
  }
  await closed.promise;
  assert.deepEqual(await read(new AbortController().signal), ['maint']);
  assert.equal(opens.mock.calls.filter(({ arguments: [name] }) => name === inherited).length, 2);
});

test('a cancelled policy read does not delay a scan with project checkers disabled', async (context) => {
  const root = tempProject(context, { 'loadwise.config.json': '{"checkers":["sec"]}' });
  const filename = path.join(root, 'loadwise.config.json');
  const open = fs.open;
  const entered = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  const closed = Promise.withResolvers<void>();
  const opens = context.mock.method(fs, 'open', async (...args: Parameters<typeof open>) => {
    const file = await open(...args);
    if (args[0] !== filename) return file;
    const close = file.close.bind(file);
    context.mock.method(file, 'close', async () => {
      await close();
      closed.resolve();
    });
    entered.resolve();
    await release.promise;
    return file;
  });
  // Model a workspace without source files so the followup has no unrelated asynchronous I/O.
  context.mock.method(fs, 'access', async () => {
    throw new Error('No project configuration');
  });
  context.mock.method(fs, 'readdir', async () => []);
  let useProjectCheckers = true;
  const scan = createScanSession({
    root,
    name: 'policy fixture',
    defaultCli: '',
    settings: () => ({ enabled: true, project: '', cli: '', severity: 'default', codeLens: true, useProjectCheckers }),
    log() {},
    logError(message) {
      assert.fail(message);
    },
    onReports() {},
    onStatus() {},
  });
  const stale = scan.scanNow();
  await entered.promise;
  useProjectCheckers = false;
  const followup = scan.scanNow();
  let followupFinished = false;
  void followup.then(
    () => {
      followupFinished = true;
    },
    () => {},
  );
  try {
    // Drain the scan's resolved promises while the obsolete file open remains blocked.
    await setImmediate();
    assert.ok(followupFinished, 'the new scan waited for obsolete policy I/O');
    assert.equal(opens.mock.calls.filter(({ arguments: [file] }) => file === filename).length, 1);
  } finally {
    release.resolve();
    await Promise.all([closed.promise, stale, followup]);
    scan.dispose();
  }
});

test('a second opted-in scan waits for the cancelled file request and reads fresh settings', async (context) => {
  const root = tempProject(context, { 'loadwise.config.json': '{"checkers":["sec"]}' });
  const filename = path.join(root, 'loadwise.config.json');
  const open = fs.open;
  const entered = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  let requests = 0;
  context.mock.method(fs, 'open', async (...args: Parameters<typeof open>) => {
    const file = await open(...args);
    if (args[0] === filename && ++requests === 1) {
      entered.resolve();
      await release.promise;
    }
    return file;
  });
  const reader = createProjectCheckerReader(root);
  const controller = new AbortController();
  const first = reader(controller.signal);
  await entered.promise;
  controller.abort();
  const followup = reader(new AbortController().signal);
  try {
    await assert.rejects(first, { name: 'AbortError' });
    await setImmediate();
    assert.equal(requests, 1);
    await fs.writeFile(filename, '{"checkers":["maint"]}');
  } finally {
    release.resolve();
    await followup;
  }
  assert.deepEqual(await followup, ['maint']);
  assert.equal(requests, 2);
});

test('editor project policy reads loadwise.config.jsonc unless a loadwise.config.json takes precedence', async (context) => {
  const root = tempProject(context, { 'loadwise.config.jsonc': '{ "checkers": ["sec"] } // security only' });
  const reader = createProjectCheckerReader(root);
  const read = () => reader(new AbortController().signal);
  assert.deepEqual(await read(), ['sec']);
  await fs.writeFile(path.join(root, 'loadwise.config.json'), '{"checkers":["perf"]}');
  assert.deepEqual(await read(), ['perf']);
});

test('editor project policy validates custom rule IDs against the declared pack', async (context) => {
  const settings = { checkers: ['maint'], rulePacks: [packPath], rules: { [ruleId]: 'off' } };
  const root = tempProject(context, { 'loadwise.config.json': JSON.stringify(settings), [packPath]: pack });
  const filename = path.join(root, 'loadwise.config.json');
  const reader = createProjectCheckerReader(root);
  const read = () => reader(new AbortController().signal);
  assert.deepEqual(await read(), ['maint']);

  const unknownRule = { 'project-team--missing': 'off' };
  await fs.writeFile(filename, JSON.stringify({ ...settings, rules: unknownRule }));
  await assert.rejects(read(), /unknown rule id "project-team--missing" in rules/i);
  await fs.writeFile(filename, JSON.stringify({ ...settings, overrides: [{ files: ['*.ts'], rules: unknownRule }] }));
  await assert.rejects(read(), /unknown rule id "project-team--missing" in overrides/i);

  await fs.writeFile(filename, JSON.stringify(settings));
  await fs.unlink(path.join(root, packPath));
  await assert.rejects(read(), /Cannot find rule pack/);
});

test('editor project policy rejects oversized packs before opening them', async (context) => {
  const settings = { checkers: ['maint'], rulePacks: [packPath] };
  const root = tempProject(context, { 'loadwise.config.json': JSON.stringify(settings), [packPath]: pack });
  const filename = await fs.realpath(path.join(root, packPath));
  await fs.truncate(filename, 1024 * 1024 + 1);
  const open = fs.open;
  context.mock.method(fs, 'open', async (...args: Parameters<typeof open>) => {
    assert.notEqual(args[0], filename);
    return open(...args);
  });
  await assert.rejects(createProjectCheckerReader(root)(new AbortController().signal), /at most 1 MiB/);
});

test('editor project policy closes packs that grow between inspection and open', async (context) => {
  const settings = { checkers: ['maint'], rulePacks: [packPath] };
  const root = tempProject(context, { 'loadwise.config.json': JSON.stringify(settings), [packPath]: pack });
  const filename = await fs.realpath(path.join(root, packPath));
  const open = fs.open;
  let closed = false;
  context.mock.method(fs, 'open', async (...args: Parameters<typeof open>) => {
    if (args[0] === filename) await fs.truncate(filename, 1024 * 1024 + 1);
    const file = await open(...args);
    if (args[0] === filename) {
      context.mock.method(file, 'read', () => assert.fail('oversized pack was read'));
      const close = file.close.bind(file);
      context.mock.method(file, 'close', async () => {
        await close();
        closed = true;
      });
    }
    return file;
  });
  await assert.rejects(createProjectCheckerReader(root)(new AbortController().signal), /at most 1 MiB/);
  assert.equal(closed, true);
});

test('editor project policy rejects a file that differs from the checked pack', async (context) => {
  const settings = { checkers: ['maint'], rulePacks: [packPath] };
  const root = tempProject(context, {
    'loadwise.config.json': JSON.stringify(settings),
    [packPath]: pack,
    'other.json': pack,
  });
  const filename = await fs.realpath(path.join(root, packPath));
  const open = fs.open;
  let closed = false;
  context.mock.method(fs, 'open', async (...args: Parameters<typeof open>) => {
    if (args[0] !== filename) return open(...args);
    const file = await open(path.join(root, 'other.json'), args[1], args[2]);
    context.mock.method(file, 'read', () => assert.fail('unexpected pack file was read'));
    const close = file.close.bind(file);
    context.mock.method(file, 'close', async () => {
      await close();
      closed = true;
    });
    return file;
  });
  await assert.rejects(
    createProjectCheckerReader(root)(new AbortController().signal),
    /rule pack changed while opening/i,
  );
  assert.equal(closed, true);
});

test('a cancelled editor pack read closes the file and skips the remaining stale pack paths', async (context) => {
  const nextPackPath = 'next.loadwise-rules.json';
  const oldSettings = { checkers: ['sec'], rulePacks: [packPath, nextPackPath] };
  const root = tempProject(context, {
    'loadwise.config.json': JSON.stringify(oldSettings),
    [packPath]: pack,
    [nextPackPath]: pack,
  });
  const filename = await fs.realpath(path.join(root, packPath));
  const nextFilename = await fs.realpath(path.join(root, nextPackPath));
  const open = fs.open;
  const entered = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  const closed = Promise.withResolvers<void>();
  let firstPackOpens = 0;
  const opens = context.mock.method(fs, 'open', async (...args: Parameters<typeof open>) => {
    const file = await open(...args);
    if (args[0] === filename && ++firstPackOpens === 1) {
      const close = file.close.bind(file);
      context.mock.method(file, 'close', async () => {
        await close();
        closed.resolve();
      });
      entered.resolve();
      await release.promise;
    }
    return file;
  });

  const reader = createProjectCheckerReader(root);
  const controller = new AbortController();
  const stale = reader(controller.signal);
  await Promise.race([entered.promise, stale.then(() => assert.fail('policy did not read its packs'))]);
  let followup: Promise<string[] | undefined> | undefined;
  try {
    controller.abort();
    await assert.rejects(stale, { name: 'AbortError' });
    await fs.writeFile(
      path.join(root, 'loadwise.config.json'),
      JSON.stringify({ checkers: ['maint'], rulePacks: [packPath], rules: { [ruleId]: 'warn' } }),
    );
    followup = reader(new AbortController().signal);
    await setImmediate();
    assert.equal(firstPackOpens, 1);
  } finally {
    release.resolve();
    await Promise.all([closed.promise, followup]);
  }
  assert.deepEqual(await followup, ['maint']);
  assert.equal(firstPackOpens, 2);
  assert.ok(opens.mock.calls.every(({ arguments: [file] }) => file !== nextFilename));
});

test('manual scans recheck readiness at the queued start', async (context) => {
  const root = tempProject(context, {});
  let reads = 0;
  let ready = true;
  const scan = createScanSession({
    root,
    name: 'queued settings fixture',
    defaultCli: '',
    settings() {
      reads++;
      return { enabled: false, project: '', cli: '', severity: 'default', codeLens: true, useProjectCheckers: false };
    },
    log() {},
    logError(message) {
      assert.fail(message);
    },
    onReports() {},
    onStatus() {},
  });
  context.after(() => scan.dispose());
  const pending = scan.scanNow(() => ready);
  ready = false;
  assert.equal(await pending, false);
  assert.equal(reads, 0);
  ready = true;
  assert.equal(await scan.scanNow(() => ready), true);
  assert.equal(reads, 1);
});

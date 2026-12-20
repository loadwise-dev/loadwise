import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  createObservedRunReader,
  extraInputs,
  readObservedRun,
} from '../../../lib/shared/analysis/scan-cache-observations.js';
import { tempProject } from '../temp-project.js';

const source = 'generated/client.d.ts';
const contents = 'export const value: number;';

function observations(root: string, names: string[]) {
  const seen = new Map<string, string>();
  for (const name of names) {
    const entry = fs.lstatSync(path.resolve(root, name), { throwIfNoEntry: false });
    if (!entry) seen.set(name, 'missing');
    else if (name.endsWith('/')) seen.set(name, [entry.dev, entry.ino, entry.mode].join(':'));
    else seen.set(name, [entry.dev, entry.ino, entry.mode, entry.size, entry.mtimeMs, entry.ctimeMs].join(':'));
  }
  return seen;
}

function storedRun(root: string, id: string, names: string[]) {
  const inputs = extraInputs(root, new Set(), observations(root, names), Infinity);
  assert.ok(inputs);
  const key = id.repeat(64);
  const filename = path.join(root, key + '.json');
  const report = { code: 0, stdout: id, stderr: '', inputs };
  fs.writeFileSync(filename, JSON.stringify({ kind: 'loadwise-scan-cache/v1', key, report }), { mode: 0o600 });
  return filename;
}

test('a late observation cannot pair an earlier report with an edited ignored file or listing', (context) => {
  const root = tempProject(context, { [source]: contents });
  for (const name of [source, 'generated']) {
    const entry = fs.lstatSync(path.join(root, name));
    const seen = observations(root, [name]);
    const modified = Math.max(entry.mtimeMs, entry.ctimeMs);
    assert.deepEqual(extraInputs(root, new Set(), seen, modified)?.names, [name]);
    assert.equal(extraInputs(root, new Set(), seen, modified - 1), undefined);
  }
});

test('a late missing probe checks the enclosing directory even if a whole subtree disappeared', (context) => {
  const root = tempProject(context, { [source]: contents });
  const directory = path.join(root, 'generated');
  const seen = new Map([[source, 'missing']]);
  fs.unlinkSync(path.join(root, source));
  for (const parent of [directory, root]) {
    if (parent === root) fs.rmdirSync(directory);
    const entry = fs.lstatSync(parent);
    const modified = Math.max(entry.mtimeMs, entry.ctimeMs);
    assert.deepEqual(extraInputs(root, new Set(), seen, modified)?.names, [source]);
    assert.equal(extraInputs(root, new Set(), seen, modified - 1), undefined);
  }
});

test('one launch reuses file contents and keeps directory probes distinct from listings', (context) => {
  const root = tempProject(context, { [source]: contents });
  const missing = 'optional/index.ts';
  const first = storedRun(root, 'a', [source, 'generated/', missing]);
  const second = storedRun(root, 'b', [missing, 'generated', source]);
  const opened = context.mock.method(fs, 'openSync');
  const resolves = context.mock.method(fs.realpathSync, 'native');
  const read = createObservedRunReader();
  assert.equal(read(first, root)?.stdout, 'a');
  assert.equal(read(second, root)?.stdout, 'b');
  const file = path.join(root, source);
  assert.equal(opened.mock.calls.filter((call) => call.arguments[0] === file).length, 1);
  for (const folder of ['generated', 'optional']) {
    const directory = path.join(root, folder);
    assert.equal(resolves.mock.calls.filter((call) => call.arguments[0] === directory).length, 1);
  }

  fs.mkdirSync(path.join(root, 'optional'));
  fs.writeFileSync(path.join(root, missing), contents);
  assert.equal(createObservedRunReader()(first, root), undefined);
  assert.equal(readObservedRun(second, root), undefined);
});

test('new readers, failed comparisons and stores always recheck the contents', (context) => {
  const root = tempProject(context, { [source]: contents });
  const record = storedRun(root, 'a', [source]);
  const file = path.join(root, source);
  const snapshot = () => extraInputs(root, new Set(), observations(root, [source]), Infinity);
  const before = snapshot();
  assert.ok(before);
  assert.ok(createObservedRunReader()(record, root));
  const original = fs.statSync(file).mtime;
  fs.writeFileSync(file, contents.replace('number', 'string'));
  fs.utimesSync(file, original, original);
  const after = snapshot();
  assert.ok(after);
  assert.notEqual(after.digest, before.digest);
  assert.equal(readObservedRun(record, root), undefined);
  const next = createObservedRunReader();
  assert.equal(next(record, root), undefined);
  fs.writeFileSync(file, contents);
  assert.equal(next(record, root)?.stdout, 'a');
});

test('replay resolves a probed and listed parent once but still checks each missing file', (context) => {
  const root = tempProject(context, { [source]: contents });
  const directory = path.join(root, 'generated');
  const missing = 'generated/client.js';
  const first = storedRun(root, 'a', ['generated/', 'generated', 'generated/client.ts']);
  const second = storedRun(root, 'b', ['generated/', missing]);
  const resolves = context.mock.method(fs.realpathSync, 'native');
  const parentLookups = () => resolves.mock.calls.filter((call) => call.arguments[0] === directory).length;
  assert.equal(readObservedRun(first, root)?.stdout, 'a');
  assert.equal(parentLookups(), 1);
  const read = createObservedRunReader();
  assert.equal(read(first, root)?.stdout, 'a');
  assert.equal(read(second, root)?.stdout, 'b');
  assert.equal(parentLookups(), 2);

  const seen = observations(root, ['generated/', missing]);
  const entry = fs.lstatSync(directory);
  const before = Math.max(entry.mtimeMs, entry.ctimeMs) - 1;
  assert.equal(extraInputs(root, new Set(), seen, before), undefined);
  fs.writeFileSync(path.join(root, missing), contents);
  assert.equal(readObservedRun(second, root), undefined);
  assert.equal(createObservedRunReader()(second, root), undefined);
});

test('replay resolves sibling files through one parent lookup and never the files themselves', (context) => {
  const sibling = 'generated/other.d.ts';
  const root = tempProject(context, { [source]: contents, [sibling]: contents });
  const record = storedRun(root, 'a', [source, sibling]);
  const resolves = context.mock.method(fs.realpathSync, 'native');
  const lookups = (target: string) => resolves.mock.calls.filter((call) => call.arguments[0] === target).length;
  assert.equal(readObservedRun(record, root)?.stdout, 'a');
  assert.equal(lookups(path.join(root, 'generated')), 1);
  for (const name of [source, sibling]) assert.equal(lookups(path.join(root, name)), 0);
  // Admission still resolves each file itself, so a late swap cannot hide behind its parent.
  assert.ok(extraInputs(root, new Set(), observations(root, [source, sibling]), Infinity));
  for (const name of [source, sibling]) assert.equal(lookups(path.join(root, name)), 1);
});

test('replay resolves a parent once whether its files are listed before or after it', (context) => {
  const files = ['a', 'b', 'c', 'd', 'e'].map((name) => `generated/${name}.d.ts`);
  const root = tempProject(context, Object.fromEntries(files.map((file) => [file, contents])));
  const directory = path.join(root, 'generated');
  const orders = {
    'files first': [...files, 'generated/missing.ts', 'generated', 'generated/'],
    'directory first': ['generated/', 'generated', ...files, 'generated/missing.ts'],
  };
  for (const [order, names] of Object.entries(orders)) {
    const record = storedRun(root, order[0], names);
    const resolves = context.mock.method(fs.realpathSync, 'native');
    const lookups = (target: string) => resolves.mock.calls.filter((call) => call.arguments[0] === target).length;
    assert.equal(readObservedRun(record, root)?.stdout, order[0], order);
    assert.equal(lookups(directory), 1, order);
    for (const file of files) assert.equal(lookups(path.join(root, file)), 0, order);
    resolves.mock.resetCalls();
    assert.ok(extraInputs(root, new Set(), observations(root, names), Infinity), order);
    for (const file of files) assert.equal(lookups(path.join(root, file)), 1, order);
    assert.ok(lookups(directory) >= 1, order);
    resolves.mock.restore();
  }
});

test('replay rejects identical contents once their parent becomes a link outside the root', (context) => {
  const root = tempProject(context, { [source]: contents, 'generated/other.d.ts': contents });
  const outside = tempProject(context, { 'client.d.ts': contents, 'other.d.ts': contents });
  const record = storedRun(root, 'a', [source, 'generated/other.d.ts']);
  assert.equal(readObservedRun(record, root)?.stdout, 'a');
  fs.rmSync(path.join(root, 'generated'), { recursive: true });
  fs.symlinkSync(outside, path.join(root, 'generated'), 'junction');
  assert.equal(readObservedRun(record, root), undefined);
  assert.equal(createObservedRunReader()(record, root), undefined);
});

test('a validated parent through a link cannot authorize a missing child outside a nested root', (context) => {
  const root = tempProject(context, { ['shared/' + source]: contents });
  const nested = path.join(root, 'nested');
  fs.mkdirSync(nested);
  for (const base of [root, nested]) fs.symlinkSync(path.join(root, 'shared'), path.join(base, 'linked'), 'junction');
  const outer = storedRun(root, 'a', ['nested/linked/generated/', 'nested/linked/generated/missing.ts']);
  const inner = storedRun(root, 'b', ['linked/generated/', 'linked/generated/missing.ts']);
  const read = createObservedRunReader();
  assert.equal(read(outer, root)?.stdout, 'a');
  assert.equal(read(inner, nested), undefined);
  assert.equal(readObservedRun(inner, nested), undefined);
});

test('a path through a link can be local to one launch root and outside a nested one', (context) => {
  const root = tempProject(context, { [source]: contents, 'linked/client.d.ts': contents });
  const nested = path.join(root, 'nested');
  fs.mkdirSync(nested);
  fs.symlinkSync(path.join(root, 'generated'), path.join(nested, 'linked'), 'junction');
  const outer = storedRun(root, 'a', ['nested/linked/client.d.ts']);
  const inner = storedRun(root, 'b', ['linked/client.d.ts']);
  const read = createObservedRunReader();
  assert.equal(read(outer, root)?.stdout, 'a');
  assert.equal(read(inner, nested), undefined);
});

test('a checked absolute path reuses containment only within the same root', (context) => {
  const root = tempProject(context, { [source]: contents });
  const nested = path.join(root, 'nested');
  fs.mkdirSync(nested);
  const file = path.join(root, source);
  const relativeRecord = storedRun(root, 'a', [source]);
  const absoluteRecord = storedRun(root, 'b', [file]);
  const relative = context.mock.method(path, 'relative');
  const checks = (base: string) =>
    relative.mock.calls.filter(({ arguments: [parent, child] }) => parent === base && child === file).length;
  const read = createObservedRunReader();
  assert.equal(read(relativeRecord, root)?.stdout, 'a');
  const initial = checks(root);
  assert.ok(initial > 0);
  assert.equal(read(absoluteRecord, root)?.stdout, 'b');
  assert.equal(checks(root), initial);
  assert.equal(read(absoluteRecord, nested), undefined);
  assert.ok(checks(nested) > 0);
  assert.equal(read(absoluteRecord, root)?.stdout, 'b');
  assert.ok(checks(root) > initial);
});

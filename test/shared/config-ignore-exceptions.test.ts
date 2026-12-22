import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { listFiles } from '../../lib/shared/system/project-files.js';
import { listProjectFiles, searchTrackedText } from '../../lib/security/files/project-files.js';
import { hasInfrastructureFiles, scanProjectFiles } from '../../lib/security/files/index.js';
import { loadSettings } from '../../lib/shared/config.js';
import { createIgnoreMatcher } from '../../lib/shared/system/glob.js';
import { tempDirectory } from './temp-project.js';

test('a leading exclamation mark in a string ignore remains literal', (context) => {
  const directory = tempDirectory(context, 'loadwise-literal-ignore-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), JSON.stringify({ ignore: ['!generated'] }));
  const { isIgnored } = loadSettings({ directory });
  assert.ok(isIgnored);
  assert.equal(isIgnored(directory, '!generated/file.ts'), true);
  assert.equal(isIgnored(directory, 'generated/file.ts'), false);
});

test('an ignored subtree only needs traversal where a later exception can reach it', (context) => {
  const directory = tempDirectory(context, 'loadwise-ignore-exceptions-');
  const ignore = [
    'generated',
    { include: 'generated/reviewed' },
    'generated/reviewed/private',
    'snapshots',
    { include: 'snapshots/{stable,release}/keep.ts' },
    './!literal',
  ];
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), JSON.stringify({ ignore }));
  const { isIgnored } = loadSettings({ directory });
  assert.ok(isIgnored);

  assert.equal(isIgnored(directory, 'generated'), true);
  assert.equal(isIgnored(directory, 'generated', true), false);
  assert.equal(isIgnored(directory, 'generated/other', true), true);
  assert.equal(isIgnored(directory, 'generated/reviewed/doc.ts'), false);
  assert.equal(isIgnored(directory, 'generated/reviewed/private', true), true);
  assert.equal(isIgnored(directory, 'snapshots', true), false);
  assert.equal(isIgnored(directory, 'snapshots/stable/keep.ts'), false);
  assert.equal(isIgnored(directory, 'snapshots/stable/other.ts'), true);
  assert.equal(isIgnored(directory, '!literal'), true);

  fs.writeFileSync(
    path.join(directory, 'loadwise.config.json'),
    JSON.stringify({ ignore: [{ include: 'generated/reviewed' }, 'generated'] }),
  );
  assert.equal(loadSettings({ directory }).isIgnored?.(directory, 'generated', true), true);
});

test('anchored wildcards and brace alternatives prune unreachable subtrees', () => {
  const match = createIgnoreMatcher(['generated', { include: '*/reviewed/**' }]);
  assert.equal(match('generated', true), false);
  assert.equal(match('generated/other', true), true);
  assert.equal(match('generated/reviewed/file.ts'), false);

  const alternative = createIgnoreMatcher(['archive', { include: '{snapshots,review}/kept/*.ts' }]);
  assert.equal(alternative('archive', true), true);
  const spanning = createIgnoreMatcher(['archive', { include: '{archive/review,src}/keep.ts' }]);
  assert.equal(spanning('archive', true), false);
  assert.equal(spanning('archive/review/keep.ts'), false);
});

test('include entries validate exactly one non-empty glob', (context) => {
  const directory = tempDirectory(context, 'loadwise-include-policy-');
  const filename = path.join(directory, 'loadwise.config.json');
  for (const entry of [{ include: '' }, { include: 'kept', extra: true }, { excludes: 'kept' }, null]) {
    fs.writeFileSync(filename, JSON.stringify({ ignore: [entry] }));
    assert.throws(() => loadSettings({ directory }), /ignore must be an array/);
  }
});

test('a narrow exception reaches the same files in directory walks and Git inventories', (context) => {
  const directory = tempDirectory(context, 'loadwise-ignore-inventory-');
  fs.writeFileSync(
    path.join(directory, 'loadwise.config.json'),
    JSON.stringify({ ignore: ['generated', { include: '*/reviewed' }, 'generated/reviewed/hidden.ts'] }),
  );
  const kept = 'generated/reviewed/page.ts';
  for (const name of ['generated/other/file.ts', 'generated/reviewed/hidden.ts', kept]) {
    const filename = path.join(directory, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, 'export const display = "label";');
  }
  const { isIgnored } = loadSettings({ directory });
  assert.ok(isIgnored);
  const ignore = (file: string, subtree?: boolean) => isIgnored(directory, file, subtree);
  const generated = (files: string[]) => files.filter((file) => file.startsWith('generated/'));
  const relative = (file: string) => path.relative(directory, file).split(path.sep).join('/');

  const before = listProjectFiles(directory, ignore);
  assert.equal(before.tracked, false);
  assert.deepEqual(generated(before.files.map(relative)), [kept]);
  assert.deepEqual(generated(listFiles(directory, [], ignore)), [kept]);

  for (const args of [
    ['init', '-q'],
    ['add', '.'],
  ]) {
    const result = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }
  const tracked = listProjectFiles(directory, ignore);
  assert.equal(tracked.tracked, true);
  assert.deepEqual(generated(tracked.files.map(relative)), [kept]);
  assert.ok(tracked.exclusions?.has(':(exclude,literal)generated/other'));
  assert.deepEqual(generated(listFiles(directory, [], ignore)), [kept]);
  const found = searchTrackedText(directory, 'display', tracked.exclusions);
  assert.deepEqual([...(found ?? [])].map(relative), [kept]);
});

test('tracked prefilter pathspecs stay bounded for an ambiguous glob without including ignored results', (context) => {
  const directory = tempDirectory(context, 'loadwise-ignore-budget-');
  const generated = path.join(directory, 'generated');
  fs.mkdirSync(generated);
  const ignoredCount = 180;
  for (let index = 0; index < ignoredCount; index++) {
    fs.writeFileSync(path.join(generated, `file-${index}-${'x'.repeat(100)}.ts`), 'export const sample = 1;');
  }
  const kept = path.join(directory, 'kept.ts');
  fs.writeFileSync(kept, 'export const sample = 1;');
  for (const args of [
    ['init', '-q'],
    ['add', '.'],
  ]) {
    const result = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }
  const match = createIgnoreMatcher(['generated', { include: '**/reviewed.ts' }]);
  const inventory = listProjectFiles(directory, (file, subtree) =>
    match(path.relative(directory, file).split(path.sep).join('/'), subtree),
  );
  assert.deepEqual(inventory.files, [kept]);
  assert.ok(inventory.exclusions && inventory.exclusions.size < ignoredCount);
  const hits = searchTrackedText(directory, 'sample', inventory.exclusions);
  assert.ok(hits);
  assert.deepEqual(
    inventory.files.filter((file) => hits.has(file)),
    [kept],
  );

  const canonical = fs.realpathSync.native;
  let lookups = 0;
  context.mock.method(fs.realpathSync, 'native', (...args: Parameters<typeof canonical>) => {
    if (args[0] === generated) {
      lookups++;
      throw Object.assign(new Error('fixture lookup denied'), { code: 'EACCES' });
    }
    return canonical(...args);
  });
  const incompleteExclusions = listProjectFiles(directory, (file, subtree) =>
    match(path.relative(directory, file).split(path.sep).join('/'), subtree),
  );
  assert.equal(lookups, 1);
  assert.equal(incompleteExclusions.unsafeTrackedDirectories, true);
  assert.deepEqual(incompleteExclusions.unverifiedTrackedFiles, []);
});

test('a tracked parent already excluded from Git prefiltering needs no verification', (context) => {
  const directory = tempDirectory(context, 'loadwise-effective-exclusions-');
  const excludedParents = ['ignored', '.next'].map((segment) => path.join(directory, segment));
  for (const parent of excludedParents) {
    fs.mkdirSync(parent);
    fs.writeFileSync(path.join(parent, 'file.txt'), 'neutral fixture');
  }
  fs.writeFileSync(path.join(directory, 'Dockerfile'), 'FROM scratch\n');
  fs.writeFileSync(path.join(directory, 'Neutral.txt'), 'neutral fixture');
  for (const args of [
    ['init', '-q'],
    ['add', '-f', '.'],
  ]) {
    const result = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }
  const canonical = fs.realpathSync.native;
  let lookups = 0;
  context.mock.method(fs.realpathSync, 'native', (...args: Parameters<typeof canonical>) => {
    if (excludedParents.includes(String(args[0]))) {
      lookups++;
      throw Object.assign(new Error('fixture lookup denied'), { code: 'EACCES' });
    }
    return canonical(...args);
  });
  const match = createIgnoreMatcher(['ignored']);
  const ignored = (file: string, subtree?: boolean) =>
    match(path.relative(directory, file).split(path.sep).join('/'), subtree);
  const inventory = listProjectFiles(directory, ignored);
  assert.deepEqual(inventory.exclusions, new Set([':(exclude,literal).next', ':(exclude,literal)ignored']));
  assert.equal(inventory.unsafeTrackedDirectories, false);
  assert.equal(searchTrackedText(directory, 'neutral', inventory.exclusions)?.size, 1);
  const result = scanProjectFiles([directory], { isIgnored: ignored });
  assert.equal(result.scannedFiles, 1);
  assert.equal(result.skippedFiles, undefined);
  assert.equal(lookups, 0);
});

test('tracked security reads require contained canonical parents and retain shared configuration', (context) => {
  const directory = tempDirectory(context, 'loadwise-ignore-containment-');
  const root = path.join(directory, 'workspace');
  const disputedParent = path.join(root, 'generated', 'reviewed');
  fs.mkdirSync(disputedParent, { recursive: true });
  fs.writeFileSync(path.join(disputedParent, 'Preview.vue'), '<template lang="pug">p Preview</template>');
  fs.writeFileSync(path.join(root, 'Healthy.vue'), '<template><p>Preview</p></template>');
  fs.writeFileSync(path.join(root, 'Neutral.txt'), 'Plain fixture text.');
  fs.writeFileSync(path.join(directory, 'Dockerfile'), 'FROM scratch\n');
  for (const args of [
    ['init', '-q'],
    ['add', '.'],
  ]) {
    const result = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }
  const canonical = fs.realpathSync.native;
  context.mock.method(fs.realpathSync, 'native', (...args: Parameters<typeof canonical>) =>
    args[0] === disputedParent ? path.join(directory, 'outside') : canonical(...args),
  );
  const match = createIgnoreMatcher(['generated', { include: 'generated/reviewed' }]);
  const ignored = (file: string, subtree?: boolean) =>
    match(path.relative(root, file).split(path.sep).join('/'), subtree);
  const inventory = listProjectFiles(root, ignored);
  assert.equal(inventory.unsafeTrackedDirectories, true);
  assert.deepEqual(inventory.files, [path.join(root, 'Healthy.vue'), path.join(root, 'Neutral.txt')]);
  assert.ok(inventory.topLevelFiles.includes(path.join(directory, 'Dockerfile')));
  const scan = scanProjectFiles([root], { isIgnored: ignored });
  // The neutral text is read only when the native prefilter is bypassed.
  assert.equal(scan.scannedFiles, 3);
  assert.equal(scan.skippedFiles?.length, 1);
  assert.match(scan.skippedFiles[0].file, /generated\/reviewed\/Preview\.vue$/);
  assert.match(scan.skippedFiles[0].reason, /parent could not be verified/);
});

test('unverified tracked infrastructure activates Security and reports only in-scope omissions', (context) => {
  const directory = tempDirectory(context, 'loadwise-unverified-tracked-');
  const parent = path.join(directory, 'configs');
  const tracked = path.join(parent, 'Dockerfile');
  fs.mkdirSync(parent);
  fs.writeFileSync(tracked, 'FROM scratch\n');
  for (const args of [
    ['init', '-q'],
    ['add', '.'],
  ]) {
    const result = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }

  const canonical = fs.realpathSync.native;
  let code = 'EACCES';
  context.mock.method(fs.realpathSync, 'native', (...args: Parameters<typeof canonical>) => {
    if (args[0] === parent) throw Object.assign(new Error('fixture lookup denied'), { code });
    return canonical(...args);
  });
  assert.equal(hasInfrastructureFiles(directory), true);
  const scope = (file: string) => file === tracked;
  const scan = scanProjectFiles([directory], { isChangedFile: scope });
  assert.equal(scan.scannedFiles, 0);
  assert.equal(scan.skippedFiles?.length, 1);
  assert.match(scan.skippedFiles[0].file, /configs\/Dockerfile$/);
  assert.match(scan.skippedFiles[0].reason, /parent could not be verified/);
  assert.equal(scanProjectFiles([directory], { isChangedFile: () => false }).skippedFiles, undefined);
  assert.equal(scanProjectFiles([directory], { isIgnored: scope }).skippedFiles, undefined);

  for (const missing of ['ENOENT', 'ENOTDIR']) {
    code = missing;
    assert.equal(hasInfrastructureFiles(directory), false);
    assert.equal(scanProjectFiles([directory]).skippedFiles, undefined);
  }
});

test('overlapping roots clear a parent omission only when one actually reads that path', (context) => {
  const directory = tempDirectory(context, 'loadwise-overlapping-tracked-');
  const nested = path.join(directory, 'package');
  const parent = path.join(nested, 'components');
  const tracked = path.join(parent, 'Preview.vue');
  fs.mkdirSync(parent, { recursive: true });
  fs.writeFileSync(tracked, '<template><p>Preview</p></template>');
  for (const args of [
    ['init', '-q'],
    ['add', '.'],
  ]) {
    const result = spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
  }
  const alternate = path.join(directory, 'shared');
  const readable = path.join(alternate, 'Preview.vue');
  fs.mkdirSync(alternate);
  fs.writeFileSync(readable, '<template><p>Preview</p></template>');
  const canonical = fs.realpathSync.native;
  context.mock.method(fs.realpathSync, 'native', (...args: Parameters<typeof canonical>) =>
    args[0] === parent ? canonical(alternate) : canonical(...args),
  );
  const note = context.mock.method(console, 'error', () => {});
  const inScope = (file: string) => file === tracked;
  for (const roots of [
    [nested, directory],
    [directory, nested],
  ]) {
    const result = scanProjectFiles(roots, { isChangedFile: inScope });
    assert.equal(result.scannedFiles, 1);
    assert.equal(result.skippedFiles, undefined);
  }
  assert.equal(note.mock.callCount(), 0);

  fs.writeFileSync(readable, Buffer.from([0]));
  const binary = scanProjectFiles([nested, directory], { isChangedFile: inScope });
  assert.equal(binary.scannedFiles, 0);
  assert.match(binary.skippedFiles?.[0]?.reason ?? '', /parent could not be verified/);

  fs.writeFileSync(readable, ' '.repeat((1 << 20) + 1));
  const oversized = scanProjectFiles([nested, directory], { isChangedFile: inScope });
  assert.equal(oversized.scannedFiles, 0);
  assert.equal(oversized.skippedFiles?.length, 1);
  assert.match(oversized.skippedFiles?.[0]?.reason ?? '', /exceeds the 1 MiB analysis limit/);

  fs.writeFileSync(readable, '<template lang="pug">div(v-html="preview")</template>');
  const unsupported = scanProjectFiles([nested, directory], { isChangedFile: inScope });
  assert.equal(unsupported.scannedFiles, 1);
  assert.equal(unsupported.skippedFiles?.length, 1);
  assert.match(unsupported.skippedFiles?.[0]?.reason ?? '', /unsupported preprocessor/);
});

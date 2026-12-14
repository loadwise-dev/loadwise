import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { createSharedLibs } from '../../lib/performance/shared-libs.js';

test('registry eviction releases both module formats and the evicted snapshot', () => {
  const libs = createSharedLibs(ts.JSDocParsingMode.ParseNone);
  const filename = '/virtual/node_modules/pkg/index.d.ts';
  const snapshot = ts.ScriptSnapshot.fromString('export declare const x: number;');
  libs.snapshots.set(filename, snapshot);
  const settings = { target: ts.ScriptTarget.ES2022 };
  const formats = [ts.ModuleKind.CommonJS, ts.ModuleKind.ESNext] as const;
  const documents = formats.map((impliedNodeFormat) => {
    const options = {
      languageVersion: settings.target,
      impliedNodeFormat,
      jsDocParsingMode: ts.JSDocParsingMode.ParseNone,
    };
    const first = libs.acquire(filename, settings, snapshot, options);
    assert.equal(libs.acquire(filename, settings, snapshot, options), first);
    return { first, options };
  });
  for (const target of [ts.ScriptTarget.ES2015, ts.ScriptTarget.ES2016]) {
    libs.acquire('/virtual/other.d.ts', { target }, snapshot, target);
  }
  assert.equal(libs.snapshots.has(filename), false);
  // A leaked acquisition would keep the original SourceFile in the registry.
  for (const { first, options } of documents) {
    assert.notEqual(libs.acquire(filename, settings, snapshot, options), first);
  }
});

test('evicting one settings bucket preserves the snapshot until the last user is gone', () => {
  const libs = createSharedLibs(ts.JSDocParsingMode.ParseNone);
  const filename = '/virtual/node_modules/pkg/index.d.ts';
  const incoming = '/virtual/other.d.ts';
  const snapshot = ts.ScriptSnapshot.fromString('export declare const x: number;');
  libs.snapshots.set(filename, snapshot);
  libs.snapshots.set(incoming, snapshot);
  libs.acquire(incoming, { target: ts.ScriptTarget.ES2015 }, snapshot, ts.ScriptTarget.ES2015);
  for (const target of [ts.ScriptTarget.ES2015, ts.ScriptTarget.ES2016]) {
    libs.acquire(filename, { target }, snapshot, target);
  }
  libs.acquire(incoming, { target: ts.ScriptTarget.ES2017 }, snapshot, ts.ScriptTarget.ES2017);
  assert.equal(libs.snapshots.get(filename), snapshot);
  assert.equal(libs.snapshots.get(incoming), snapshot);
  libs.acquire(incoming, { target: ts.ScriptTarget.ES2018 }, snapshot, ts.ScriptTarget.ES2018);
  assert.equal(libs.snapshots.has(filename), false);
});

test('sharedLibs reuses documents for identical settings and evicts LRU buckets beyond two keys', () => {
  const libs = createSharedLibs(ts.JSDocParsingMode.ParseNone);
  const snapshot = ts.ScriptSnapshot.fromString('export declare const x: number;');
  const file = '/virtual/node_modules/pkg/index.d.ts';
  const es2015: ts.CompilerOptions = { target: ts.ScriptTarget.ES2015 };
  const es2016: ts.CompilerOptions = { target: ts.ScriptTarget.ES2016 };
  const es2017: ts.CompilerOptions = { target: ts.ScriptTarget.ES2017 };

  const first = libs.acquire(file, es2015, snapshot, ts.ScriptTarget.ES2015);
  assert.equal(libs.acquire(file, es2015, snapshot, ts.ScriptTarget.ES2015), first);

  libs.acquire(file, es2016, snapshot, ts.ScriptTarget.ES2016);
  libs.acquire(file, es2017, snapshot, ts.ScriptTarget.ES2017);

  // es2015 was the LRU bucket when es2017 was acquired, so re-acquiring es2015 creates a fresh SourceFile.
  const reacquired = libs.acquire(file, es2015, snapshot, ts.ScriptTarget.ES2015);
  assert.notEqual(reacquired, first);
});

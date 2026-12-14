import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { adaptProgram } from '../../../lib/performance/engine/native-checker.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';

const libraryFolder = path.join(import.meta.dirname, '..', '..', '..', 'lib', 'performance');

test('native type lookups reuse awaited and contextual answers within one program', () => {
  const first = ts.factory.createIdentifier('first');
  const second = ts.factory.createIdentifier('second');
  const missing = ts.factory.createIdentifier('missing');
  const promisedType = { flags: ts.TypeFlags.Object };
  const unknownType = { flags: ts.TypeFlags.Unknown };
  const resultType = { flags: ts.TypeFlags.String };
  const calls = { location: 0, awaited: 0, contextual: 0 };
  const native = {
    getTypeAtLocation(node: ts.Node) {
      calls.location++;
      return node === missing ? unknownType : promisedType;
    },
    getAwaitedType(type: object) {
      calls.awaited++;
      return type === unknownType ? undefined : resultType;
    },
    getContextualType(node: ts.Node) {
      calls.contextual++;
      return node === missing ? undefined : resultType;
    },
  };
  const program = { getProject: () => ({ checker: native }) };
  const open = (): ProgramAdapter => Reflect.apply(adaptProgram, undefined, [program]);
  const checker = open().getTypeChecker();
  const type = checker.getTypeAtLocation(first);
  const resolved = checker.getAwaitedType(type);
  assert.equal(resolved?.flags, ts.TypeFlags.String);
  for (const node of [first, first, second, second]) {
    assert.equal(checker.getAwaitedTypeAtLocation?.(node), resolved);
    assert.equal(checker.getContextualType?.(node), resolved);
  }
  for (let attempt = 0; attempt < 2; attempt++) {
    assert.equal(checker.getAwaitedTypeAtLocation?.(missing), undefined);
    assert.equal(checker.getContextualType?.(missing), undefined);
  }
  assert.deepEqual(calls, { location: 3, awaited: 2, contextual: 3 });

  const nextChecker = open().getTypeChecker();
  assert.equal(nextChecker.getAwaitedTypeAtLocation?.(first)?.flags, ts.TypeFlags.String);
  assert.equal(nextChecker.getContextualType?.(first)?.flags, ts.TypeFlags.String);
  assert.deepEqual(calls, { location: 4, awaited: 3, contextual: 4 });
});

test('measure the native property and index lookup calls across separate programs', (context) => {
  const location = ts.factory.createIdentifier('record');
  const keyType = { flags: ts.TypeFlags.String };
  const valueType = { flags: ts.TypeFlags.Number };

  function open(firstProperty: string) {
    const properties: string[] = [];
    const calls = { properties, indexes: 0 };
    const native = {
      getTypeAtLocation() {
        return valueType;
      },
      getPropertyOfType(type: object, name: string) {
        assert.equal(type, valueType);
        calls.properties.push(name);
        if (name === 'absent') return;
        return { name: name === 'first' ? firstProperty : name, flags: ts.SymbolFlags.Property, declarations: [] };
      },
      getIndexInfosOfType(type: object) {
        assert.equal(type, valueType);
        calls.indexes++;
        return [{ keyType, valueType, isReadonly: true }];
      },
    };
    const program: ProgramAdapter = Reflect.apply(adaptProgram, undefined, [
      { getProject: () => ({ checker: native }) },
    ]);
    return { checker: program.getTypeChecker(), calls };
  }

  const { checker, calls } = open('original');
  const type = checker.getTypeAtLocation(location);
  for (const [name, expected] of [
    ['first', 'original'],
    ['first', 'original'],
    ['second', 'second'],
    ['absent', undefined],
    ['absent', undefined],
  ] as const) {
    assert.equal(checker.getPropertyOfType(type, name)?.name, expected);
    assert.equal(type.getProperty(name)?.name, expected);
  }
  for (let attempt = 0; attempt < 2; attempt++) {
    const [index] = checker.getIndexInfosOfType(type);
    assert.equal(index.keyType.flags, ts.TypeFlags.String);
    assert.equal(index.type, type);
    assert.equal(index.isReadonly, true);
  }
  const next = open('updated');
  const nextType = next.checker.getTypeAtLocation(location);
  assert.equal(next.checker.getPropertyOfType(nextType, 'first')?.name, 'updated');
  assert.equal(next.checker.getIndexInfosOfType(nextType)[0].type, nextType);
  assert.deepEqual(calls, { properties: ['first', 'second', 'absent'], indexes: 2 });
  assert.deepEqual(next.calls, { properties: ['first'], indexes: 1 });
  context.diagnostic('native adapter calls: existing program 3 property / 2 index; fresh program 1 property / 1 index');
});

test('every type checker method a rule calls exists on the native checker adapter', () => {
  const adapterText = fs.readFileSync(path.join(libraryFolder, 'engine', 'native-checker.js'), 'utf8');
  const missing = new Set();
  const earlierSubfolders = [
    'contracts',
    'db',
    'migrations',
    'models',
    'schema',
    'site-fixes',
    'sql',
    'types',
    'vendor',
  ];
  const fileNames = fs
    .readdirSync(libraryFolder, { recursive: true, encoding: 'utf8' })
    .filter((name) => name.endsWith('.js') && !earlierSubfolders.includes(name.split(path.sep)[0]));
  for (const fileName of fileNames) {
    const text = fs.readFileSync(path.join(libraryFolder, fileName), 'utf8');
    for (const [, method] of text.matchAll(/\bchecker\.(\w+)\(/g)) {
      if (!adapterText.includes(method)) missing.add(`${fileName}: ${method}`);
    }
  }
  assert.deepEqual([...missing], []);
});

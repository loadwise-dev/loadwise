import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ts } from '../../lib/performance/engine/compiler.js';
import { libraryWrites } from '../../lib/security/exposure/mass-assignment-libraries.js';
import { listBindings, sqlAndValues } from '../../lib/security/injection/mysql-object-placeholder.js';
import { ormFilterArguments } from '../../lib/security/injection/nosql-orms.js';
import { sinkArgument, withContext } from './helpers.js';

function readOptions(statements: string) {
  return withContext(
    `declare function inspect(options: unknown, values?: unknown): void; ${statements}`,
    {},
    (context, sourceFile) => {
      const call = sinkArgument(sourceFile, 'inspect').parent;
      if (!ts.isCallExpression(call)) throw new Error('Missing options call');
      const { sql, values } = sqlAndValues(call, context);
      return { sql, values: values?.getText() };
    },
  );
}

test('only a stable, readable named spread replaces the effective options', () => {
  assert.deepEqual(
    readOptions("const patch = { sql: 'second', values: [2] }; inspect({ sql: 'first', values: [1], ...patch });"),
    { sql: 'second', values: '[2]' },
  );
  assert.deepEqual(readOptions("declare const patch: object; inspect({ sql: 'first', values: [1], ...patch });"), {
    sql: undefined,
    values: undefined,
  });
  assert.deepEqual(
    readOptions("const patch = { sql: 'second' }; patch.sql = 'third'; inspect({ sql: 'first', ...patch });"),
    { sql: undefined, values: undefined },
  );
});

test('query option inspection stops trusting local values changed before the call', () => {
  assert.deepEqual(
    readOptions("const config = { sql: 'first', values: [1] }; config.other = 'label'; inspect(config);"),
    { sql: 'first', values: '[1]' },
  );
  assert.deepEqual(readOptions("const config = { sql: 'first', values: [1] }; config.values = [2]; inspect(config);"), {
    sql: undefined,
    values: undefined,
  });
  assert.deepEqual(
    readOptions("const config = { sql: 'first', values: [1] }; config.values.push(2); inspect(config);"),
    { sql: 'first', values: undefined },
  );
  assert.deepEqual(readOptions("const values = [1]; values[0] = 2; inspect('first', values);"), {
    sql: 'first',
    values: undefined,
  });
  assert.deepEqual(readOptions("const values = [1]; inspect('first', values); values.push(2);"), {
    sql: 'first',
    values: 'values',
  });
});

test('binding positions use authored spread lengths without assigning a position beyond an unknown spread', () => {
  const positions = (listText: string, count: number) =>
    withContext(
      `declare const rest: string[];
      declare function inspect(values: unknown): void;
      inspect(${listText});`,
      {},
      (_context, sourceFile) => {
        const list = sinkArgument(sourceFile, 'inspect');
        if (!ts.isArrayLiteralExpression(list)) throw new Error('Missing values list');
        return listBindings(list, count).map((value) => value?.getText());
      },
    );
  assert.deepEqual(positions("[...['red'], ...['green'], 'blue']", 3), ["'red'", "'green'", "'blue'"]);
  assert.deepEqual(positions("[...[], 'blue']", 3), ["'blue'", undefined, undefined]);
  assert.deepEqual(positions("['red', ...rest, 'blue']", 3), ["'red'", undefined, undefined]);
});

test('a TypeORM Mongo field with a non-option value stays in the filter', () => {
  const filters = (options: string) =>
    withContext(
      `import { MongoRepository } from 'typeorm';
       declare const repo: MongoRepository;
       declare function inspect(value: unknown): void;
       inspect(repo.find(${options}));`,
      { 'node_modules/typeorm/index.d.ts': 'export declare class MongoRepository { find(options: unknown): unknown }' },
      (context, sourceFile) => {
        const call = sinkArgument(sourceFile, 'inspect');
        if (!ts.isCallExpression(call)) throw new Error('Missing find call');
        return ormFilterArguments(call, 'find', context)?.map(({ filter }) => filter.getText());
      },
    );
  assert.deepEqual(filters("{ 'take': { label: 'north' } }"), ["{ 'take': { label: 'north' } }"]);
  assert.deepEqual(filters("{ 'take': 5 }"), []);
  assert.deepEqual(filters("{ 'order': { label: 'ASC' } }"), []);
  assert.deepEqual(filters("{ where: { label: 'north' }, 'take': 5 }"), ["{ label: 'north' }"]);
  assert.deepEqual(filters("{ where: { label: 'archive' }, where: { label: 'active' }, take: 5 }"), [
    "{ label: 'active' }",
  ]);
  assert.deepEqual(filters("{ where: { label: 'archive' }, where: 'active' }"), [
    "{ where: { label: 'archive' }, where: 'active' }",
  ]);
  assert.deepEqual(filters("{ where: { label: 'archive' }, ...{ where: { label: 'active' } }, take: 5 }"), [
    "{ label: 'active' }",
  ]);
  assert.deepEqual(filters("{ order: {} as { id: 'ASC' } & { createdAt: 'DESC' } }"), []);
  assert.deepEqual(filters("{ order: {} as string & { __brand: 'x' } }"), [
    "{ order: {} as string & { __brand: 'x' } }",
  ]);
  assert.deepEqual(filters("{ order: {} as (() => void) & { id: 'ASC' } }"), [
    "{ order: {} as (() => void) & { id: 'ASC' } }",
  ]);
});

test('MikroORM write inspection distinguishes stored wrapper aliases from a forked manager', () => {
  const argument = (expression: string) =>
    withContext(
      `import { EntityManager, wrap as wrapRecord } from '@mikro-orm/core';
     declare const manager: EntityManager, entity: object;
     declare function inspect(value: unknown): void;
     const wrapped = wrapRecord(entity);
     inspect(${expression});`,
      {
        'node_modules/@mikro-orm/core/index.d.ts':
          'export declare class EntityManager { fork(): EntityManager; assign(row: object, data: object): object; }; ' +
          'export declare function wrap(row: object): { assign(data: object): object };',
      },
      (context, sourceFile) => {
        const call = sinkArgument(sourceFile, 'inspect');
        if (!ts.isCallExpression(call)) throw new Error('Missing assign call');
        return libraryWrites(call, context).map((value) => value.getText());
      },
    );
  assert.deepEqual(argument("wrapped.assign({ label: 'draft' })"), ["{ label: 'draft' }"]);
  assert.deepEqual(argument("manager.fork().assign(entity, { label: 'draft' })"), ["{ label: 'draft' }"]);
});

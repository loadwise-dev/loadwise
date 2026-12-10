import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { tempProject } from '../../shared/temp-project.js';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'service-query-in-loop';
const packages = {
  'node_modules/knex/index.d.ts': `export interface Knex { (table: string): QueryBuilder }
    interface QueryBuilder extends PromiseLike<object[]> {
      where(column: string, value: unknown): QueryBuilder;
      first(): QueryBuilder;
      toSQL(): object;
    }`,
  'node_modules/kysely/index.d.ts': `export class Kysely { selectFrom(table: string): SelectQueryBuilder }
    export class SelectQueryBuilder {
      selectAll(): SelectQueryBuilder;
      where(column: string, operator: string, value: unknown): SelectQueryBuilder;
      executeTakeFirst(): Promise<object>;
    }`,
  'node_modules/objection/index.d.ts': `export class QueryBuilder<R> extends Promise<R> {
      findById(id: string): QueryBuilder<R>;
    }
    export class Model { static query(): QueryBuilder<Model[]>; }`,
  'node_modules/mysql2/promise.d.ts': `export interface Pool {
      query(sql: string, values?: unknown): Promise<[unknown, unknown]>;
    }`,
  'node_modules/mongodb/index.d.ts': `export class Collection<T> {
      findOne(filter: object): Promise<T | null>;
      watch(): object;
    }`,
};
const services = `import type { Knex } from 'knex';
  import type { Kysely } from 'kysely';
  import { Model } from 'objection';
  import type { Pool } from 'mysql2/promise';
  import type { Collection } from 'mongodb';
  class Person extends Model {}
  export class Store {
    constructor(private knex: Knex, private db: Kysely, private pool: Pool, private people: Collection<object>) {}
    async knexRow(id: string) { return this.knex('people').where('id', id).first(); }
    async kyselyRow(id: string) { return this.db.selectFrom('people').selectAll().where('id', '=', id).executeTakeFirst(); }
    async objectionRow(id: string) { return Person.query().findById(id); }
    async mysqlRow(id: string) { return this.pool.query('SELECT * FROM people WHERE id = ?', [id]); }
    async mongoRow(id: string) { return this.people.findOne({ _id: id }); }
    knexSql(id: string) { return this.knex('people').where('id', id).toSQL(); }
    knexUnused(id: string) { this.knex('people').where('id', id); }
    watchPeople() { return this.people.watch(); }
  }`;

test('a project helper that reads through Knex, Kysely, Objection, mysql2 or MongoDB is reported per item', () => {
  const source = `import { Store } from './services.js';
    declare const store: Store, ids: string[];
    async function run() {
      for (const id of ids) await store.knexRow(id); // report
      for (const id of ids) await store.kyselyRow(id); // report
      for (const id of ids) await store.objectionRow(id); // report
      for (const id of ids) await store.mysqlRow(id); // report
      for (const id of ids) await store.mongoRow(id); // report
      for (const id of ids) store.knexSql(id);
      for (const id of ids) store.knexUnused(id);
      for (const id of ids) store.watchPeople();
    }`;
  const findings = lint(source, { ...packages, 'services.ts': services }).filter(
    (finding: Finding) => finding.ruleId === RULE_ID,
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : [])),
  );
  const [knexRow, kyselyRow, objectionRow, mysqlRow, mongoRow] = findings;
  // `first`, `executeTakeFirst` and `query` do not say whether they read or write.
  for (const neutral of [knexRow, kyselyRow, mysqlRow]) assert.match(neutral.message, /one batched query/);
  assert.match(objectionRow.message, /`findByIds\(ids\)`/);
  assert.match(mongoRow.message, /one `\$in` read/);
});

const legacyMongoSetup = (body: string) => `const MongoClient = require("mongodb").MongoClient;
  MongoClient.connect("mongodb://localhost", (error, db) => {
    if (error) return;
    ${body}
  });`;
const modernMongoSetup = (body: string) => `const { MongoClient } = require("mongodb");
  const client = new MongoClient("mongodb://localhost");
  const db = client.db();
  ${body}`;
const localAdapterSetup = (body: string) => `const db = { collection() { return { findOne() {} }; } };
  ${body}`;

function untypedMongoDao(collectionStatement: string): string {
  return `
    ${collectionStatement}
    function getUserById(userId, callback) { usersCol.findOne({ _id: userId }, callback); }
    function cursorOnly(userId) { return usersCol.find({ _id: userId }); }
    function chainedCursor(userId) { return usersCol.find({ _id: userId }).toArray(); }
    function savedCursor(userId) {
      const cursor = usersCol.aggregate([{ $match: { _id: userId } }]);
      return cursor.toArray();
    }
    function directToArray(userId) { return usersCol.toArray?.(userId); }
    /** @param {{ userId: string }[]} allocations */
    function getAllocations(allocations, done) {
      allocations.forEach((alloc) => getUserById(alloc.userId, done)); // report
      allocations.forEach((alloc) => cursorOnly(alloc.userId));
      allocations.forEach((alloc) => chainedCursor(alloc.userId)); // report
      allocations.forEach((alloc) => savedCursor(alloc.userId)); // report
      allocations.forEach((alloc) => directToArray(alloc.userId));
    }`;
}

function analyzeUntypedMongoDao(context: test.TestContext, source: string): Finding[] {
  const root = tempProject(context, {
    'package.json': JSON.stringify({ name: 'app', dependencies: { mongodb: '^2.1.18' } }),
    'app.js': source,
  });
  const file = path.join(root, 'app.js');
  const program = ts.createProgram([file], { allowJs: true, target: ts.ScriptTarget.ES2022, types: [] });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  return analyzeFile(program, parsed).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

const collectionStatement = 'const usersCol = db.collection("users");';

test('an untyped Mongo DAO reports executed reads through a proven driver connection', (context) => {
  for (const setup of [legacyMongoSetup, modernMongoSetup]) {
    const source = setup(untypedMongoDao(collectionStatement));
    const findings = analyzeUntypedMongoDao(context, source);
    const expectedLines = source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
    assert.deepEqual(
      findings.map((finding) => finding.line),
      expectedLines,
    );
    assert.match(findings[0].message, /usersCol\.findOne/);
  }
});

test('a MongoDB dependency does not prove that an untyped collection comes from the driver', (context) => {
  assert.deepEqual(analyzeUntypedMongoDao(context, localAdapterSetup(untypedMongoDao(collectionStatement))), []);
  assert.deepEqual(
    analyzeUntypedMongoDao(context, legacyMongoSetup(untypedMongoDao(`db = localAdapter; ${collectionStatement}`))),
    [],
  );
});

test('an untyped Mongo DAO stays quiet for a non-literal collection name or a let binding', (context) => {
  for (const statement of ['const usersCol = db.collection(name);', 'let usersCol = db.collection("users");']) {
    assert.equal(analyzeUntypedMongoDao(context, legacyMongoSetup(untypedMongoDao(statement))).length, 0, statement);
  }
});

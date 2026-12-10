import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const mongodbTypes = `
  export declare class ObjectId { constructor(id?: string); static createFromHexString(hex: string): ObjectId }
  export interface Document { [key: string]: any }
  export declare class Collection<TSchema extends Document = Document> {
    find(filter?: object): { toArray(): Promise<TSchema[]> };
    findOne(filter?: object): Promise<TSchema | null>;
    distinct(field: string, filter?: object): Promise<unknown[]>;
    updateOne(filter: object, update: object): Promise<object>;
    deleteOne(filter?: object): Promise<object>;
    insertOne(doc: object): Promise<object>;
    aggregate(pipeline?: object[]): { toArray(): Promise<object[]> };
  }
  export declare class Db { collection<TSchema extends Document = Document>(name: string): Collection<TSchema> }
`;
const files = { 'node_modules/mongodb/index.d.ts': mongodbTypes };
const header =
  "import { Db, ObjectId } from 'mongodb';\ndeclare const db: Db;\nconst users = db.collection('users');\n";

function reported(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === 'mongodb-uncast-id');
}

test('reports a string _id on a collection that is filtered by ObjectId elsewhere in the file', () => {
  const found = reported(`export async function rename(id: string) {
  await users.updateOne({ _id: new ObjectId(id) }, { $set: { name: 'a' } });
}
export async function load(id: string) {
  return users.findOne({ _id: id });
}`);
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 8);
});

test('reports inline collections, aggregate $match stages and an ObjectId-typed schema', () => {
  const found = reported(`export async function remove(id: string) {
  await db.collection('orders').deleteOne({ _id: ObjectId.createFromHexString(id) });
  await db.collection('orders').find({ _id: id }).toArray();
  await users.insertOne({ _id: new ObjectId(), name: 'a' });
  await users.aggregate([{ $match: { _id: id } }]).toArray();
  await db.collection<{ _id: ObjectId; name: string }>('accounts').findOne({ _id: id });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 8, 9],
  );
});

test('stays quiet without ObjectId evidence for the same collection', () => {
  const found = reported(`export async function load(id: string) {
  await db.collection('orders').deleteOne({ _id: new ObjectId(id) });
  await db.collection<{ _id: string }>('sessions').findOne({ _id: id });
  return users.findOne({ _id: id });
}`);
  assert.deepEqual(found, []);
});

test('stays quiet for string literals, ObjectId values and non-mongodb receivers', () => {
  const found =
    reported(`declare const cache: { findOne(filter: object): Promise<object>; deleteOne(filter: object): Promise<object> };
export async function load(id: string) {
  await users.deleteOne({ _id: new ObjectId(id) });
  await users.findOne({ _id: 'settings' });
  await users.findOne({ _id: new ObjectId(id) });
  await cache.deleteOne({ _id: new ObjectId(id) });
  return cache.findOne({ _id: id });
}`);
  assert.deepEqual(found, []);
});

test('reports string operands of $eq, $ne, $in and $nin on _id', () => {
  const found = reported(`export async function load(id: string, ids: string[], other: string) {
  await users.deleteOne({ _id: new ObjectId(id) });
  await users.findOne({ _id: { $eq: id } });
  await users.find({ _id: { $in: ids } }).toArray();
  await users.find({ _id: { $nin: [other, 'fixed'] } }).toArray();
  await users.find({ _id: { $in: ids.map((value) => new ObjectId(value)) } }).toArray();
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 7, 8],
  );
});

test('keeps ObjectId evidence to the same database handle and binding', () => {
  const found = reported(`declare const archive: Db;
export async function sameName(id: string) {
  await db.collection('sessions').deleteOne({ _id: new ObjectId(id) });
  return archive.collection('sessions').findOne({ _id: id });
}
export async function shadowed(id: string) {
  const local = db.collection('carts');
  await local.deleteOne({ _id: new ObjectId(id) });
}
export async function other(id: string, local: import('mongodb').Collection) {
  return local.findOne({ _id: id });
}`);
  assert.deepEqual(found, []);
});

test('explains how uncast exclusions change the comparison', () => {
  const found = reported(`export async function load(id: string, ids: string[]) {
  await users.findOne({ _id: new ObjectId(id) });
  await users.findOne({ _id: { $ne: id }, active: true });
  await users.find({ _id: { $nin: ids }, active: true }).toArray();
}`);
  assert.equal(found.length, 2);
  assert.match(found[0].message, /\$ne.*does not exclude/);
  assert.match(found[1].message, /\$nin.*do not exclude/);
});

test('finds an _id comparison in nested logical filters but not in document fields', () => {
  const found = reported(`export async function load(id: string) {
  await users.findOne({ $and: [{ _id: new ObjectId(id) }] });
  await users.findOne({ $and: [{ $or: [{ _id: id }] }] });
  await users.aggregate([{ $match: { $nor: [{ _id: id }] } }]).toArray();
  await users.findOne({ $or: [{ profile: { _id: id } }, { _id: new ObjectId(id) }] });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 7],
  );
});

test('distinguishes readonly strings from readonly ObjectIds and mixed lists', () => {
  const found =
    reported(`export async function load(id: string, ids: readonly string[], cast: ReadonlyArray<ObjectId>, mixed: readonly (string | ObjectId)[]) {
  await users.findOne({ _id: new ObjectId(id) });
  await users.findOne({ _id: { $in: ids } });
  await users.findOne({ _id: { $nin: ids } });
  await users.findOne({ _id: { $in: cast } });
  await users.findOne({ _id: { $nin: mixed } });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 7],
  );
});

test('recognizes ObjectId schema aliases and ignores a foreign type with the same name', () => {
  const found = reported(`import type { ObjectId as MongoId } from 'mongodb';
type AccountId = MongoId;
namespace External { export type ObjectId = string }
export async function load(id: string) {
  await db.collection<{ _id: AccountId }>('accounts').findOne({ _id: id });
  await db.collection<{ _id: External.ObjectId }>('settings').findOne({ _id: id });
  await db.collection<{ _id: MongoId | string }>('mixed').findOne({ _id: id });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [8],
  );
});

test('shares ObjectId evidence through constant aliases of collections and database handles', () => {
  const found = reported(`declare function getCollection(): import('mongodb').Collection;
const fallback = getCollection();
const firstAlias = fallback;
const secondAlias = firstAlias;
const database = db;
const databaseAlias = database;
export async function load(id: string) {
  await fallback.findOne({ _id: new ObjectId(id) });
  await secondAlias.findOne({ _id: id });
  await databaseAlias.collection('users').findOne({ _id: new ObjectId(id) });
  await users.findOne({ _id: id });
}
export async function switchHandles(id: string) {
  let current = getCollection();
  const original = current;
  current = getCollection();
  await original.findOne({ _id: new ObjectId(id) });
  await current.findOne({ _id: id });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [12, 14],
  );
});

test('resolves single-use local filter and pipeline literals while leaving mutable aliases alone', () => {
  const found = reported(`export async function load(id: string) {
  await users.findOne({ _id: new ObjectId(id) });
  const filter = { _id: id };
  await users.findOne(filter);
  const pipeline = [{ $match: { _id: id } }];
  await users.aggregate(pipeline).toArray();
  const changed = { _id: id };
  Object.assign(changed, { _id: new ObjectId(id) });
  await users.findOne(changed);
  const escaped = [{ $match: { _id: id } }];
  const alias = escaped;
  alias[0] = { $match: { _id: new ObjectId(id) } };
  await users.aggregate(escaped).toArray();
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 8],
  );
});

test('resolves unexported single-use module filters without reading exported objects or lists', () => {
  const found = reported(`declare const id: string;
const filter = { _id: id };
const pipeline = [{ $match: { _id: id } }];
export const sharedFilter = { _id: id };
const listedFilter = { _id: id };
export { listedFilter as publicFilter };
export async function load() {
  await users.findOne({ _id: new ObjectId(id) });
  await users.findOne(filter);
  await users.aggregate(pipeline).toArray();
  await users.findOne(sharedFilter);
  await users.findOne(listedFilter);
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [5, 6],
  );
});

test('resolves single-use const logical branches and leaves reused arrays opaque', () => {
  const found = reported(`export async function load(id: string) {
  await users.findOne({ _id: new ObjectId(id) });
  const branches = [{ _id: id }];
  await users.findOne({ $or: branches });
  const mutable: { _id: string | ObjectId }[] = [{ _id: id }];
  mutable[0] = { _id: new ObjectId(id) };
  await users.findOne({ $and: mutable });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6],
  );
});

test('reports the effective _id after spreads and ignores filters whose ID is replaced', () => {
  const found = reported(`export async function load(id: string) {
  await users.findOne({ _id: new ObjectId(id) });
  const cast = { _id: new ObjectId(id) };
  const overridden = { _id: id, ...cast };
  await users.findOne(overridden);
  const effective = { ...cast, _id: id };
  await users.findOne(effective);
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [9],
  );
});

test('resolves single-use const stages, match values and logical branch objects', () => {
  const found = reported(`export async function load(id: string) {
  await users.findOne({ _id: new ObjectId(id) });
  const match = { _id: id };
  await users.aggregate([{ $match: match }]).toArray();
  const stage = { $match: { _id: id } };
  await users.aggregate([stage]).toArray();
  const branch = { _id: id };
  await users.findOne({ $nor: [branch] });
  const shared: { _id: string | ObjectId } = { _id: id };
  shared._id = new ObjectId(id);
  await users.findOne({ $and: [shared] });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 8, 10],
  );
});

test('keeps evidence from a captured collection off a subsequent mutable database handle', () => {
  const found = reported(`declare const archive: Db;
export async function scan(id: string) {
  let active = db;
  const accounts = active.collection('accounts');
  const alias = accounts;
  const captured = alias;
  const proof = { _id: new ObjectId(id) };
  await captured.findOne(proof);
  active = archive;
  await active.collection('accounts').findOne({ _id: id });
}`);
  assert.deepEqual(found, []);
});

test('unrelated constructors named ObjectId do not change MongoDB collection evidence', () => {
  const found = reported(`export async function load(id: string) {
  class ObjectId { constructor(readonly value: string) {} }
  await users.findOne({ _id: new ObjectId(id) });
  return users.findOne({ _id: id });
}`);
  assert.deepEqual(found, []);
});

test('uses final operator operands when a literal spread replaces earlier values', () => {
  const found = reported(`export async function load(id: string) {
  await users.findOne({ _id: new ObjectId(id) });
  await users.findOne({ _id: { $eq: id, ...{ $eq: new ObjectId(id) } } });
  await users.findOne({ _id: { $in: [id], ...{ $in: [new ObjectId(id)] } } });
  await users.findOne({ _id: { $eq: new ObjectId(id), ...{ $eq: id } } });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [8],
  );
});

test('shares evidence between database aliases and follows longer immutable collection alias chains', () => {
  const aliases = Array.from(
    { length: 12 },
    (_, index) => `const alias${index} = ${index ? 'alias' + (index - 1) : 'users'};`,
  );
  const found = reported(`export async function load(id: string) {
  const aliasDb = db;
  await aliasDb.collection('users').findOne({ _id: new ObjectId(id) });
  ${aliases.join('\n  ')}
  return alias11.findOne({ _id: id });
}`);
  assert.equal(found.length, 1);
});

test('finds MongoDB comparisons in literal pipeline and logical-filter spreads', () => {
  const found = reported(`export async function load(id: string) {
  await users.findOne({ _id: new ObjectId(id) });
  const nextFilters = [{ _id: id }];
  await users.findOne({ $or: [...nextFilters] });
  await users.aggregate([...([{ $match: { _id: id } }])]).toArray();
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 8],
  );
});

test('uses the optional filter argument of distinct and describes array conversions', () => {
  const found = reported(`export async function load(id: string, ids: readonly string[]) {
  await users.findOne({ _id: new ObjectId(id) });
  await users.distinct('name', { _id: id });
  await users.distinct('name');
  await users.findOne({ _id: { $in: ids } });
}`);
  assert.deepEqual(
    found.map((finding) => finding.line),
    [6, 8],
  );
  assert.match(found[1].message, /each string element/);
});

test('retains ObjectId evidence on the captured collection after database reassignment', () => {
  const found = reported(`declare const archive: Db;
export async function scan(id: string) {
  let active = db;
  const captured = active.collection('accounts');
  await captured.findOne({ _id: new ObjectId(id) });
  active = archive;
  await captured.findOne({ _id: id });
}`);
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 10);
});

test('does not share evidence across destructured database reassignments or string-producing ObjectId conversions', () => {
  const destructuredDb = reported(`declare const archive: Db;
export async function scan(id: string) {
  let active = db;
  const alias = active;
  const captured = alias.collection('accounts');
  await captured.findOne({ _id: new ObjectId(id) });
  ({ active } = { active: archive });
  await active.collection('accounts').findOne({ _id: id });
}`);
  assert.equal(destructuredDb.length, 0);

  const encodedId = reported(`import { ObjectId as MongoId } from 'mongodb';
declare function encodeId(value: MongoId): string;
export async function scan(id: string) {
  await db.collection('accounts').findOne({ _id: encodeId(new MongoId(id)) });
  await db.collection('accounts').findOne({ _id: id });
}`);
  assert.equal(encodedId.length, 0);
});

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

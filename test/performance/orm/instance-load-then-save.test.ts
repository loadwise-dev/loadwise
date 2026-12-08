import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

const files = {
  'node_modules/sequelize/index.d.ts': `
    export declare class Model {
      static findByPk<M extends Model>(this: new () => M, id: unknown, options?: object): Promise<M | null>;
      static findOne<M extends Model>(this: new () => M, options: object): Promise<M | null>;
      static update(values: object, options: object): Promise<[number]>;
      save(): Promise<this>;
    }`,
  'node_modules/mongoose/index.d.ts': `
    export interface Query<T> extends PromiseLike<T> { select(fields: string): Query<T> }
    export type HydratedDocument<T> = T & { save(): Promise<unknown> };
    export interface Model<T> {
      findById(id: string): Query<HydratedDocument<T> | null>;
      findOne(filter: object): Query<HydratedDocument<T> | null>;
    }
    export declare function model<T>(name: string, schema: object): Model<T>;`,
};

const sequelizeHeader = `import { Model } from 'sequelize';
class User extends Model {
  declare id: number;
  declare name: string;
  declare logins: number;
  get label(): string { return this.name; }
}
`;
const mongooseHeader = `import { model } from 'mongoose';
interface Account { name: string; logins: number; tags: string[] }
const Account = model<Account>('Account', {});
`;

function reported(source: string, extraFiles: FileMap = {}) {
  return lint(source, { ...files, ...extraFiles }).filter(
    (finding: Finding) => finding.ruleId === 'orm-load-then-save',
  );
}

test('reports a Sequelize findByPk that is only assigned to and saved', () => {
  const [finding] = reported(
    sequelizeHeader +
      `export async function rename(id: number, name: string) {
  const user = await User.findByPk(id);
  if (!user) throw new Error('missing');
  user.name = name;
  await user.save();
}`,
  );
  assert.equal(finding.line, 12);
  assert.match(finding.message, /`User\.update\(\{ name \}, \{ where \}\)` writes without the read/);
});

test('reports a Mongoose findById field change with the $set rewrite', () => {
  const [finding] = reported(
    mongooseHeader +
      `export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`,
  );
  assert.match(finding.message, /`Account\.updateOne\(filter, \{ \$set: \{ name \} \}, \{ runValidators: true \}\)`/);
});

test('keeps the sign of a Sequelize decrement in the increment rewrite', () => {
  const [finding] = reported(
    sequelizeHeader +
      `export async function spend(id: number) {
  const user = await User.findByPk(id);
  if (!user) throw new Error('missing');
  user.logins -= 1;
  await user.save();
}`,
  );
  assert.match(finding.message, /`User\.increment\(\{ logins: -by \}, \{ where \}\)`/);
  assert.match(finding.message, /lose concurrent updates/);
});

test('stays quiet for Mongoose counters, whose $inc skips update validators, and mixed directions', () => {
  const mongooseCounter = reported(
    mongooseHeader +
      `export async function bump(id: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.logins += 1;
  await account.save();
}`,
  );
  const mixed = reported(
    sequelizeHeader +
      `export async function churn(id: number) {
  const user = await User.findByPk(id);
  if (!user) throw new Error('missing');
  user.logins += 2;
  user.logins--;
  await user.save();
}`,
  );
  assert.deepEqual([...mongooseCounter, ...mixed], []);
});

test('stays quiet when the record is used again, loaded with options or saved in a loop', () => {
  const found = reported(
    sequelizeHeader +
      `export async function used(id: number, name: string) {
  const user = await User.findByPk(id);
  if (!user) throw new Error('missing');
  user.name = name;
  await user.save();
  return user;
}
export async function locked(id: number, name: string) {
  const user = await User.findOne({ where: { id }, lock: true });
  if (!user) throw new Error('missing');
  user.name = name;
  await user.save();
}
export async function many(ids: number[]) {
  for (const id of ids) {
    const user = await User.findByPk(id);
    if (!user) continue;
    user.logins++;
    await user.save();
  }
}`,
  );
  assert.deepEqual(found, []);
});

test('stays quiet with save hooks, virtuals or non-scalar fields', () => {
  const sequelizeHook = reported(
    sequelizeHeader +
      `User.addHook('beforeSave', () => undefined);
export async function rename(id: number, name: string) {
  const user = await User.findByPk(id);
  if (!user) throw new Error('missing');
  user.name = name;
  await user.save();
}`,
  );
  const mongooseHook = reported(
    mongooseHeader +
      `export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`,
    {
      'schema.ts': "declare const schema: { pre(hook: string, run: () => void): void };\nschema.pre('save', () => {});",
    },
  );
  const arrayField = reported(
    mongooseHeader +
      `export async function tag(id: string, tags: string[]) {
  const account = await Account.findOne({ _id: id });
  if (!account) return;
  account.tags = tags;
  await account.save();
}`,
  );
  assert.deepEqual([...sequelizeHook, ...mongooseHook, ...arrayField], []);
});

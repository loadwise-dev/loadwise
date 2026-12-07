import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { FileMap } from '../../types/project-files.js';

const RULE_ID = 'sequelize-missing-raw';
const MODEL = `import { Model, DataTypes } from 'sequelize';
class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });
`;

function rawWarnings(source: string, files: FileMap = {}) {
  return lint(source, files)
    .filter(({ ruleId }) => ruleId === RULE_ID)
    .map(({ line }) => line);
}

test('sequelize-missing-raw flags reads returned or serialized without raw: true', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function list(req: any, res: any) {
  const users = await User.findAll({ where: { active: true } });
  res.json(users);
}
export async function show(req: any) {
  return User.findOne({ where: { id: req.params.id } });
}
export async function page(req: any, res: any) {
  res.json(await User.findAndCountAll({ limit: 20 }));
}
export async function byId(id: number) {
  return JSON.stringify(await User.findByPk(id));
}`),
    [5, 9, 12, 15],
  );
});

test('sequelize-missing-raw stays quiet with raw, plain or include options', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}class Post extends Model {}
export async function rawRead(res: any) {
  res.json(await User.findAll({ where: { active: true }, raw: true }));
}
export async function plainRead() {
  return User.findOne({ where: { id: 1 }, plain: true });
}
export async function nested(res: any) {
  res.json(await User.findAll({ include: [{ model: Post }] }));
}
const rawOptions = { raw: true };
export async function sharedOptions() {
  return User.findAll(rawOptions);
}
export async function unknownOptions(options: object) {
  return User.findAll(options);
}`),
    [],
  );
});

test('sequelize-missing-raw stays quiet when the result is used through instance methods', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function touch(res: any) {
  const user = await User.findOne({ where: { id: 1 } });
  await user.update({ seenAt: new Date() });
  res.json(user);
}
export async function plain(res: any) {
  const users = await User.findAll();
  res.json(users.map((user) => user.get({ plain: true })));
  return users;
}
export async function counted(res: any) {
  const result = await User.findAndCountAll();
  await result.rows[0].reload();
  res.json(result);
}`),
    [],
  );
});

test('sequelize-missing-raw stays quiet for models with getters, virtuals or a custom toJSON', () => {
  const handler = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;
  const withGetter = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {
  get displayName() { return 'x'; }
}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });`;
  const withToJSON = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {
  toJSON() { return {}; }
}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });`;
  const withDefaultScopeInclude = `import { Model, DataTypes } from 'sequelize';
import { Team } from './team';
export class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user', defaultScope: { include: [Team] } });`;
  const withVirtual = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ fullName: { type: DataTypes.VIRTUAL } }, { modelName: 'user' });`;
  const withAttributeGetter = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ name: { type: DataTypes.STRING, get() { return 'x'; } } }, { modelName: 'user' });`;
  const plainModel = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });`;
  for (const model of [withGetter, withToJSON, withVirtual, withAttributeGetter, withDefaultScopeInclude]) {
    assert.deepEqual(rawWarnings(handler, { 'user.ts': model, 'team.ts': 'export class Team {}' }), []);
  }
  assert.deepEqual(rawWarnings(handler, { 'user.ts': plainModel }), [3]);
});

test('sequelize-missing-raw stays quiet for receivers that are not Sequelize models', () => {
  assert.deepEqual(
    rawWarnings(`const store = { findAll: async (options?: object) => [options] };
class Repository { findOne(options?: object) { return options; } }
const repository = new Repository();
export async function list(res: any) {
  res.json(await store.findAll());
  return repository.findOne({ where: {} });
}`),
    [],
  );
});

test('sequelize-missing-raw stays quiet unless it sees the whole model definition', () => {
  const handler = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;
  const intermediateBase = `import { Model, DataTypes } from 'sequelize';
import { AuditedModel } from './audited';
export class User extends AuditedModel {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });`;
  const audited = `import { Model } from 'sequelize';
export class AuditedModel extends Model {}`;
  const initElsewhere = `import { Model } from 'sequelize';
export class User extends Model {}`;
  const unreadableInit = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
export function register(attributes: object) {
  User.init(attributes, { modelName: 'user' });
}`;
  const spreadInit = `import { Model, DataTypes } from 'sequelize';
import { sharedAttributes } from './shared';
export class User extends Model {}
User.init({ ...sharedAttributes, name: DataTypes.STRING }, { modelName: 'user' });`;
  for (const model of [intermediateBase, initElsewhere, unreadableInit, spreadInit]) {
    assert.deepEqual(
      rawWarnings(handler, {
        'user.ts': model,
        'audited.ts': audited,
        'shared.ts': 'export const sharedAttributes = {};',
      }),
      [],
    );
  }
  const defined = `import { DataTypes, Sequelize } from 'sequelize';
const sequelize = new Sequelize('sqlite::memory:');
const attributes = { name: DataTypes.STRING };
export const User = sequelize.define('User', attributes, { tableName: 'users' });`;
  assert.deepEqual(rawWarnings(handler, { 'user.ts': defined }), [3]);
});

test('sequelize-missing-raw counts only sequelize-typescript @Table as a visible class definition', () => {
  const handler = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;
  const unrelatedDecorator = `import { Model } from 'sequelize';
import { Injectable } from '@nestjs/common';
@Injectable()
export class User extends Model {}`;
  const table = `import { Model, Table } from 'sequelize-typescript';
@Table
export class User extends Model {}`;
  assert.deepEqual(rawWarnings(handler, { 'user.ts': unrelatedDecorator }), []);
  assert.deepEqual(rawWarnings(handler, { 'user.ts': table }), [3]);
});

test('sequelize-missing-raw recognizes models that extend Sequelize.Model through a namespace import', () => {
  const sequelizeTypes = {
    'node_modules/sequelize/index.d.ts': `
      export class Model {
        static init(attributes: object, options?: object): void;
        static findAll(options?: object): Promise<Model[]>;
      }
      export const DataTypes: { STRING: unknown };
    `,
  };
  assert.deepEqual(
    rawWarnings(
      `import * as Sequelize from 'sequelize';
class User extends Sequelize.Model {}
User.init({ name: Sequelize.DataTypes.STRING }, { modelName: 'user' });
export async function list(res: any) {
  res.json(await User.findAll());
}`,
      sequelizeTypes,
    ),
    [5],
  );
});

test('sequelize-missing-raw skips reads that only feed a callback result', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function chained(ready: Promise<void>) {
  await ready.then(() => User.findAll());
}
export async function each(ids: number[]) {
  await Promise.all(ids.map((id) => User.findByPk(id)));
}`),
    [],
  );
});

test('sequelize-missing-raw sees returns through TypeScript assertions', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function list() {
  return (await User.findAll()) as User[];
}
export async function first(res: any) {
  const user = (await User.findOne())!;
  res.json(user);
}`),
    [5, 8],
  );
});

test('sequelize-missing-raw recognizes models based on a destructured CommonJS require', () => {
  const handler = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;
  const destructured = `const { Model, DataTypes } = require('sequelize');
export class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });`;
  assert.deepEqual(rawWarnings(handler, { 'user.ts': destructured }), [3]);
});

test('sequelize-missing-raw skips reads returned from block-bodied callbacks but keeps handler serialization', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function chained(ready: Promise<void>) {
  await ready.then(function () {
    return User.findAll();
  });
}
export async function each(ids: number[]) {
  await Promise.all(
    ids.map(async (id) => {
      const user = await User.findByPk(id);
      return user;
    }),
  );
}
export function route(app: any) {
  app.get('/users', async (_req: any, res: any) => {
    res.json(await User.findAll());
  });
}`),
    [19],
  );
});

test('sequelize-missing-raw treats quoted toJSON and VIRTUAL keys as output customization', () => {
  const handler = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;
  const quotedToJSON = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });
Object.assign(User.prototype, { 'toJSON': () => ({}) });`;
  const quotedVirtual = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ fullName: { type: DataTypes['VIRTUAL'] } }, { modelName: 'user' });`;
  assert.deepEqual(rawWarnings(handler, { 'user.ts': quotedToJSON }), []);
  assert.deepEqual(rawWarnings(handler, { 'user.ts': quotedVirtual }), []);
});

test('sequelize-missing-raw keeps reads returned from route handler callbacks', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export function routes(fastify: any) {
  fastify.get('/users', async () => {
    return User.findAll();
  });
}`),
    [6],
  );
});

test('sequelize-missing-raw stays quiet for attribute getters it reaches only indirectly', () => {
  const handler = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;
  const shorthandGetter = `import { Model, DataTypes } from 'sequelize';
const get = () => 'display';
export class User extends Model {}
User.init({ name: { type: DataTypes.STRING, get } }, { modelName: 'user' });`;
  const parameterAttribute = `import { Model } from 'sequelize';
export class User extends Model {}
export function register(attribute: object) {
  User.init({ name: attribute }, { modelName: 'user' });
}`;
  const importedAttribute = `import { Model } from 'sequelize';
import { nameDefinition } from './attributes';
const attributes = { name: nameDefinition };
export class User extends Model {}
User.init(attributes, { modelName: 'user' });`;
  const attributesFile = `import { DataTypes } from 'sequelize';
export const nameDefinition = { type: DataTypes.STRING, get() { return 'display'; } };`;
  for (const model of [shorthandGetter, parameterAttribute, importedAttribute]) {
    assert.deepEqual(rawWarnings(handler, { 'user.ts': model, 'attributes.ts': attributesFile }), []);
  }
});

test('sequelize-missing-raw stays quiet when an array element escapes into another binding or call', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function deactivate() {
  const users = await User.findAll();
  const first = users[0];
  await first.update({ active: false });
  return users;
}
export async function audit(log: (value: unknown) => void) {
  const users = await User.findAll();
  log(users[0]);
  return users;
}`),
    [],
  );
});

test('sequelize-missing-raw stays quiet for default scopes and attribute definitions it cannot read', () => {
  const handler = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;
  const defaultScopeDecorator = `import { Model, Table, DefaultScope } from 'sequelize-typescript';
import { Team } from './team';
@DefaultScope(() => ({ include: [Team] }))
@Table
export class User extends Model {}`;
  const helperAttribute = `import { Model } from 'sequelize';
import { makeName } from './attributes';
export class User extends Model {}
User.init({ name: makeName() }, { modelName: 'user' });`;
  const spreadAttribute = `import { Model, DataTypes } from 'sequelize';
import { base } from './attributes';
export class User extends Model {}
User.init({ name: { ...base, type: DataTypes.STRING } }, { modelName: 'user' });`;
  const mutatedAttribute = `import { Model, DataTypes } from 'sequelize';
const name: any = { type: DataTypes.STRING };
name.get = () => 'display';
export class User extends Model {}
User.init({ name }, { modelName: 'user' });`;
  const files = {
    'team.ts': 'export class Team {}',
    'attributes.ts': 'export const makeName = () => ({}); export const base = {};',
  };
  for (const model of [defaultScopeDecorator, helperAttribute, spreadAttribute, mutatedAttribute]) {
    assert.deepEqual(rawWarnings(handler, { ...files, 'user.ts': model }), []);
  }
  const sizedType = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ name: DataTypes.STRING(50) }, { modelName: 'user' });`;
  assert.deepEqual(rawWarnings(handler, { 'user.ts': sizedType }), [3]);
});

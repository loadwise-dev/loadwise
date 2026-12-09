import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { FileMap } from '../../types/project-files.js';

const RULE_ID = 'sequelize-missing-raw';
const MODEL = `import { Model, DataTypes } from 'sequelize';
class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });
`;
const HANDLER = `import { User } from './user';
export async function list(res: any) {
  res.json(await User.findAll());
}`;

function rawWarnings(source: string, files: FileMap = {}) {
  return lint(source, files)
    .filter(({ ruleId }) => ruleId === RULE_ID)
    .map(({ line }) => line);
}

test('sequelize-missing-raw follows results nested in output literals and chained responses', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function wrapped(res: any) {
  const users = await User.findAll();
  res.json({ users, total: users.length });
}
export async function chained(res: any) {
  res.status(200).json(await User.findAll());
}
export async function returned() {
  const user = await User.findByPk(1);
  return { data: [user] };
}`),
    [5, 9, 12],
  );
});

test('sequelize-missing-raw stays quiet when a nested or shorthand result reaches other code', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function handedOn(res: any, audit: (value: object) => void) {
  const user = await User.findOne();
  audit({ user });
  return user;
}
export async function spread(res: any) {
  const user = await User.findOne();
  res.json({ ...user });
}
export async function unknownSender(res: any, mailer: any) {
  mailer.send({ users: await User.findAll() });
}`),
    [],
  );
});

test('sequelize-missing-raw follows aliases, indexed elements and field projections to output', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function alias() {
  const users = await User.findAll();
  const rows = users;
  return rows;
}
export async function first(res: any) {
  const users = await User.findAll();
  res.json(users[0]);
}
export async function firstAlias() {
  const users = await User.findAll();
  const first = users[0];
  return first;
}
export async function projected(res: any) {
  const users = await User.findAll();
  res.json(users.map((user) => ({ id: user.id, name: user.name })));
}`),
    [5, 10, 14, 19],
  );
});

test('sequelize-missing-raw stays quiet for projections and aliases that may need instances', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function dataValues(res: any) {
  const users = await User.findAll();
  res.json(users.map((user) => user.dataValues));
}
export async function wholeRow(res: any) {
  const users = await User.findAll();
  res.json(users.map((user, index, all) => all[index]));
}
export async function shorthand(res: any) {
  const users = await User.findAll();
  res.json(users.map((user) => ({ name: user.name, user })));
}
export async function aliasSaved() {
  const users = await User.findAll();
  const rows = users;
  await rows[0].save();
  return rows;
}`),
    [],
  );
});

test('sequelize-missing-raw follows .then callbacks to the chain value', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export function chained(res: any) {
  return User.findAll().then((users) => res.json(users));
}
export function returnedChain(ready: Promise<void>) {
  return ready.then(() => User.findAll());
}
export function both(ready: Promise<void>, res: any) {
  return ready.then(async () => {
    const users = await User.findAll();
    res.json(users);
    return users;
  });
}`),
    [5, 8, 12],
  );
});

test('sequelize-missing-raw stays quiet when a .then chain value is not output', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function discarded(ready: Promise<void>, res: any) {
  await ready.then(async () => {
    const users = await User.findAll();
    res.json(users);
    return users;
  });
}
export function saved() {
  return User.findOne().then((user) => user.save());
}`),
    [],
  );
});

test('sequelize-missing-raw treats bracket getters and opaque attribute values as customization', () => {
  const bracketGetter = `import { Model, DataTypes } from 'sequelize';
const name: any = { type: DataTypes.STRING };
name['get'] = () => 'display';
export class User extends Model {}
User.init({ name }, { modelName: 'user' });`;
  const conditional = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
export function register(custom: object, useCustom: boolean) {
  User.init({ name: useCustom ? custom : DataTypes.STRING }, { modelName: 'user' });
}`;
  const member = `import { Model } from 'sequelize';
export class User extends Model {}
export function register(definitions: { name: object }) {
  User.init({ name: definitions.name }, { modelName: 'user' });
}`;
  const files = {};
  for (const model of [bracketGetter, conditional, member]) {
    assert.deepEqual(rawWarnings(HANDLER, { ...files, 'user.ts': model }), [], model);
  }
  const readable = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ name: process.env.X ? DataTypes.TEXT : DataTypes.STRING }, { modelName: 'user' });`;
  assert.deepEqual(rawWarnings(HANDLER, { 'user.ts': readable }), [3]);
});

test('sequelize-missing-raw ignores output customizations that belong to other models', () => {
  const otherModels = `import { Model, DataTypes, Sequelize } from 'sequelize';
const sequelize = new Sequelize('sqlite::memory:');
export class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });
export class Team extends Model {
  get label() { return 'team'; }
  toJSON() { return {}; }
}
Team.init({ name: { type: DataTypes.STRING, get() { return 'x'; } } }, { modelName: 'team' });
export const Tag = sequelize.define('Tag', { label: { type: DataTypes.VIRTUAL } });`;
  assert.deepEqual(rawWarnings(HANDLER, { 'user.ts': otherModels }), [3]);
  const patched = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });
export class Team extends Model {
  static setup() {
    User.prototype.toJSON = () => ({});
  }
}`;
  assert.deepEqual(rawWarnings(HANDLER, { 'user.ts': patched }), []);
});

test('sequelize-missing-raw stays quiet for rows returned from captured closures', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function arrow() {
  const users = await User.findAll();
  return () => users;
}
export async function fn() {
  const users = await User.findAll();
  return function closure() {
    return { users };
  };
}`),
    [],
  );
});

test('returning a closure does not make a read inside it final output', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export function factory() {
  return () => User.findAll();
}
export const nested = () => () => User.findAll();
export function namedFactory() {
  return function closure() { return User.findAll(); };
}
export function declaredFactory() {
  function closure() { return User.findAll(); }
  return closure;
}
export const endpoint = () => User.findAll();`),
    [15],
  );
});

test('returned closure aliases and conditional branches keep deferred reads quiet', () => {
  for (const body of [
    'const read = () => User.findAll(); return read;',
    'const read = () => User.findAll(); return choose ? read : () => [];',
    'function read() { return User.findAll(); } const alias = read; return alias;',
    'return choose ? () => User.findAll() : () => [];',
    'function read() { return User.findAll(); } res.json(read()); return read;',
  ]) {
    assert.deepEqual(rawWarnings(`${MODEL}export function factory(choose: boolean, res: any) { ${body} }`), [], body);
  }
  assert.deepEqual(rawWarnings(`${MODEL}export const endpoint = () => User.findAll();`), [4]);
});

test('a returned or serialized nullish fallback still outputs the indexed row', () => {
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function result() {
  const users = await User.findAll();
  return users[0] ?? null;
}
export async function send(res: any) {
  const users = await User.findAll();
  res.json((users[0]) ?? null);
}
export async function instanceMethod() {
  const users = await User.findAll();
  return (users[0] ?? null)?.save();
}
export async function consumedThenReturned() {
  const users = await User.findAll();
  await (users[0] ?? null)?.save();
  return users;
}
export async function unusedFallback() {
  const users = await User.findAll();
  const row = users[0] ?? null;
  return users;
}
export async function plainFieldUse() {
  const users = await User.findAll();
  const row = users[0] ?? null;
  const name = row?.name;
  return users;
}`),
    [5, 9, 22, 27],
  );
});

test('known fallback aliases and plain field outputs are followed without hiding instance uses', () => {
  for (const body of [
    'const row = users[0] ?? null; return { row };',
    'const row = users[0] ?? null; const alias = row; return alias;',
    'const row = users[0] ?? null; return row?.name;',
    'return (users[0] ?? null)?.name;',
  ]) {
    const source = `${MODEL}export async function endpoint() {
  const users = await User.findAll();
  ${body}
}`;
    assert.deepEqual(rawWarnings(source), [5], body);
  }
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function endpoint() {
  const users = await User.findAll();
  const row = users[0] ?? null;
  const alias = row;
  await alias?.save();
  return { alias };
}`),
    [],
  );
});

test('const-backed customizations apply to their proven model without hiding unrelated reads', () => {
  const source = `${MODEL}class Other extends Model {}
const attributes = { label: { type: DataTypes.VIRTUAL } };
Other.init(attributes, { modelName: 'other' });
export async function endpoint() { return await User.findAll(); }`;
  assert.deepEqual(rawWarnings(source), [7]);
  assert.deepEqual(rawWarnings(source.replace('Other.init(attributes', 'User.init(attributes')), []);
  assert.deepEqual(rawWarnings(source + '\nexport const shared = { attributes };'), []);
  assert.deepEqual(rawWarnings(source.replace('const attributes', 'export const attributes')), []);
  assert.deepEqual(rawWarnings(source + '\nexport { attributes };'), []);
  assert.deepEqual(
    rawWarnings(
      source.replace(
        'class Other extends Model {}',
        'class Other extends Model { static init(...args: any[]) { return User.init(...args); } }',
      ),
    ),
    [],
  );
});

test('single inline configuration wrappers retain their proven Sequelize model owner', () => {
  for (const attributes of ['{ ...attributes }', '{ wrapped: attributes }', '{ attributes }', 'attributes']) {
    const source = `${MODEL}class Other extends Model { init() {} }
const attributes = { label: { type: DataTypes.VIRTUAL } };
Other.init(${attributes}, { modelName: 'other' });
export async function endpoint() { return await User.findAll(); }`;
    assert.deepEqual(rawWarnings(source), [7], attributes);
    assert.deepEqual(rawWarnings(source.replace('Other.init(', 'User.init(')), []);
    assert.deepEqual(rawWarnings(source.replace('Other.init(', 'consume(')), []);
    assert.deepEqual(rawWarnings(source + '\nconsume(attributes);'), []);
  }
});

test('sequelize-missing-raw stays quiet when a projection holds an instance method', () => {
  const typedMethods = {
    'node_modules/sequelize/index.d.ts': `export class Model {
  static init(attributes: unknown, options: unknown): void;
  renderLabel(): string;
}
export const DataTypes: { STRING: unknown };`,
  };
  assert.deepEqual(
    rawWarnings(`${MODEL}export async function project() {
  const users = await User.findAll();
  return users.map((user) => ({ persist: user.save }));
}`),
    [],
  );
  assert.deepEqual(
    rawWarnings(
      `${MODEL}export async function project() {
  const users: User[] = await User.findAll();
  return users.map((user) => ({ label: user.renderLabel }));
}`,
      typedMethods,
    ),
    [],
  );
});

test('sequelize-missing-raw requires model-field evidence for an untyped projection', () => {
  const custom = MODEL.replace(
    'class User extends Model {}',
    'class User extends Model { formatLabel: any = () => "display name"; }',
  );
  assert.deepEqual(
    rawWarnings(`${custom}export async function project() {
  const users = await User.findAll();
  return users.map((user) => ({ format: user.formatLabel }));
}`),
    [],
  );
});

test('an implicit Sequelize id is available only when model options allow it', () => {
  const projection = `export async function project() {
  const users = await User.findAll();
  return users.map((user) => user.id);
}`;
  const model = (primaryKey: string, noPrimaryKey: string) =>
    `import { Model, DataTypes } from '@sequelize/core';
class User extends Model {}
User.init({ name: { type: DataTypes.STRING, primaryKey: ${primaryKey} } }, { noPrimaryKey: ${noPrimaryKey} });
${projection}`;
  assert.deepEqual(rawWarnings(model('false', 'false')), [5]);
  assert.deepEqual(rawWarnings(model('true', 'false')), []);
  assert.deepEqual(rawWarnings(model('false', 'true')), []);
  assert.deepEqual(rawWarnings('declare const flag: boolean;\n' + model('flag', 'false')), []);
});

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { FileMap } from '../../types/project-files.js';

const RULE_ID = 'sequelize-missing-raw';
const MODEL = `import { Model, DataTypes } from 'sequelize';
class User extends Model {}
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
    [4, 8, 11, 14],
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
  const withGetter = `import { Model } from 'sequelize';
export class User extends Model {
  get displayName() { return 'x'; }
}`;
  const withToJSON = `import { Model } from 'sequelize';
export class User extends Model {
  toJSON() { return {}; }
}`;
  const withVirtual = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ fullName: { type: DataTypes.VIRTUAL } }, {} as any);`;
  const withAttributeGetter = `import { Model, DataTypes } from 'sequelize';
export class User extends Model {}
User.init({ name: { type: DataTypes.STRING, get() { return 'x'; } } }, {} as any);`;
  const plainModel = `import { Model } from 'sequelize';
export class User extends Model {}`;
  for (const model of [withGetter, withToJSON, withVirtual, withAttributeGetter]) {
    assert.deepEqual(rawWarnings(handler, { 'user.ts': model }), []);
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

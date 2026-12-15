import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, lintBothWays } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'plaintext-password-storage';

function passwordFindings(source: string, files: Record<string, string> = {}) {
  return lint(source, files).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

const expressHeader = [
  "import express from 'express';",
  "import bcrypt from 'bcrypt';",
  'const app = express();',
  'declare const prisma: any;',
  'declare const User: any;',
  'declare const db: any;',
  'declare const LoginCommand: any;',
].join('\n');

test('request passwords written by ORM calls are reported', () => {
  const source = [
    expressHeader,
    "app.post('/a', async (req, res) => {",
    '  await prisma.user.create({ data: { email: req.body.email, password: req.body.password } });',
    '  await User.create({ email: req.body.email, password: req.body.password });',
    '  const { password } = req.body;',
    '  await db.insert({ password });',
    '  await prisma.user.update({ where: { id: 1 }, data: { password: req.body.password } });',
    '});',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source);
  const lines = (findings: LocatedFinding[]) =>
    findings
      .filter((finding: LocatedFinding) => finding.ruleId === ruleId)
      .map((finding: LocatedFinding) => finding.line);
  assert.deepEqual(lines(typed), [9, 10, 12, 13]);
  assert.deepEqual(lines(untyped), [9, 10, 12, 13]);
  assert.ok(typed.every((finding: LocatedFinding) => !finding.contextualReason));
});

test('assignment followed by save is reported', () => {
  const source = [
    expressHeader,
    "app.post('/a', async (req, res) => {",
    '  const user = new User();',
    '  user.password = req.body.password;',
    '  await user.save();',
    '});',
  ].join('\n');
  assert.deepEqual(
    passwordFindings(source).map((finding: LocatedFinding) => finding.line),
    [10],
  );
});

test('raw SQL inserts of a request password are reported', () => {
  const source = [
    expressHeader,
    "app.post('/a', async (req, res) => {",
    "  await db.query('INSERT INTO users (email, password) VALUES (?, ?)', [req.body.email, req.body.password]);",
    "  await db.query('SELECT * FROM users WHERE password = ?', [req.body.password]);",
    '});',
  ].join('\n');
  assert.deepEqual(
    passwordFindings(source).map((finding: LocatedFinding) => finding.line),
    [9],
  );
});

test('hashed values and non-password fields are not reported', () => {
  const source = [
    expressHeader,
    "app.post('/a', async (req, res) => {",
    '  const hashed = await bcrypt.hash(req.body.password, 12);',
    '  await prisma.user.create({ data: { password: hashed } });',
    '  await prisma.user.create({ data: { password: await bcrypt.hash(req.body.password, 12) } });',
    '  await prisma.user.create({ data: { passwordHash: req.body.password } });',
    '  await prisma.user.create({ data: { passwordResetToken: req.body.token } });',
    '  await prisma.user.findFirst({ where: { password: req.body.password } });',
    '  LoginCommand.create({ password: req.body.password });',
    '  await prisma.user.create({ data: { password: req.body.passwordHash } });',
    '});',
  ].join('\n');
  assert.deepEqual(passwordFindings(source), []);
});

test('delegated updates stay visible when payload preparation preserves the password', () => {
  const service = [
    'function transform(fields) { return { ...fields }; }',
    'class Store {',
    '  updateOne(key, fields) { return this.updateMany([key], fields); }',
    '  updateMany(keys, fields) { return db.update(transform(fields)); }',
    '}',
    'const service = new Store();',
  ].join('\n');
  const source = [
    expressHeader,
    service,
    "app.post('/a', async (req, res) => {",
    '  await service.updateOne(1, { password: req.body.password });',
    '});',
  ].join('\n');
  const reasons = (text: string) => passwordFindings(text).map((finding) => !!finding.contextualReason);
  assert.deepEqual(reasons(source), [false]);
  assert.match(passwordFindings(source)[0].message, /project update method/);
  const multiStep = source.replace(
    'return db.update(transform(fields))',
    'const copy = { ...fields }; return db.update(transform(copy))',
  );
  assert.deepEqual(reasons(multiStep), [false]);
  assert.match(passwordFindings(multiStep)[0].message, /forwarded to updateMany/);
  const unrelated = source.replace(
    'return db.update(transform(fields))',
    'db.insert(fields); return db.update(transform({ status: 1 }))',
  );
  const callLine = unrelated.split('\n').findIndex((line) => line.includes('await service.updateOne')) + 1;
  const outer = passwordFindings(unrelated).find((finding) => finding.line === callLine);
  assert.ok(outer && !outer.contextualReason);
  assert.doesNotMatch(outer.message, /project update method/);
  assert.deepEqual(reasons(source.replace('this.updateMany', 'db.updateMany')), [false]);
  assert.deepEqual(reasons(source.replace('transform(fields)', 'fields')), [false]);
});

test('a project helper that hashes is followed', () => {
  const source = [
    expressHeader,
    'async function protect(plain: string) {',
    '  return bcrypt.hash(plain, 12);',
    '}',
    "app.post('/a', async (req, res) => {",
    '  await User.create({ password: await protect(req.body.password) });',
    '});',
  ].join('\n');
  assert.deepEqual(passwordFindings(source), []);
});

test('a model with a hashing hook suppresses the finding', () => {
  const model = [
    "import bcrypt from 'bcrypt';",
    "import { BeforeInsert as OnInsert } from 'typeorm';",
    'export class UserEntity {',
    '  password!: string;',
    '  @OnInsert()',
    '  async hash() { this.password = await bcrypt.hash(this.password, 12); }',
    '}',
  ].join('\n');
  const source = [
    expressHeader,
    "app.post('/a', async (req, res) => {",
    '  await User.create({ password: req.body.password });',
    '});',
  ].join('\n');
  assert.deepEqual(passwordFindings(source, { 'model.ts': model }), []);
  const fake = model
    .replace("import { BeforeInsert as OnInsert } from 'typeorm';", 'function BeforeInsert() { return () => {}; }')
    .replace('@OnInsert()', '@BeforeInsert()');
  assert.equal(passwordFindings(source, { 'model.ts': fake }).length, 1);
});

test('only password hashing inside a relevant hook can excuse an ORM write', () => {
  const source = [
    expressHeader,
    "app.post('/a', async (req, res) => {",
    '  await User.create({ password: req.body.password });',
    '});',
  ].join('\n');
  assert.equal(passwordFindings(source).length, 1);
  const schema =
    "import { Schema } from 'mongoose'; const UserSchema = new Schema({}); const AccountSchema = new Schema({});";
  for (const model of [
    "UserSchema.pre('save', () => { /* bcrypt.hash(password) */ });",
    "UserSchema.pre('save', () => {}); bcrypt.hash(password);",
    'prisma.$extends({}); const anchor = url.hash;',
    "UserSchema.pre('save', () => { this.other = bcrypt.hash(this.other); });",
    "AccountSchema.pre('save', () => { this.password = bcrypt.hash(this.password); });",
    "User.setDataValue('password', value);",
  ])
    assert.equal(passwordFindings(source, { 'model.ts': schema + model }).length, 1, model);
  const hashing = "UserSchema.pre('save', function () { this.password = bcrypt.hash(this.password); });";
  assert.equal(passwordFindings(source, { 'model.ts': schema + hashing }).length, 0);
  assert.equal(passwordFindings(source, { 'model.ts': 'const UserSchema = { pre() {} };' + hashing }).length, 1);
  const register = 'User.beforeCreate(user => { user.password = bcrypt.hash(user.password); });';
  assert.equal(
    passwordFindings(source, {
      'model.ts': "import { Model } from 'sequelize'; class User extends Model {} " + register,
    }).length,
    0,
  );
  assert.equal(
    passwordFindings(source, { 'model.ts': 'class User { static beforeCreate() {} } ' + register }).length,
    1,
  );
});

test('a Sequelize instance update honours a hashing setter on its own model and field', () => {
  const source = [
    expressHeader,
    "import { UserModel } from './model';",
    "app.post('/a', async (req, res) => {",
    '  const user = await UserModel.findByPk(req.params.id);',
    '  await user.update({ password: req.body.password });',
    '  await user.update({ passwd: req.body.password });',
    '  const other = await OtherModel.findByPk(req.params.id);',
    '  await other.update({ password: req.body.password });',
    '});',
  ].join('\n');
  const model = [
    'class User extends Model {}',
    'export { User as UserModel };',
    "User.init({ password: { set(value) { this.setDataValue('password', security.hash(value)); } } });",
  ].join('\n');
  const lines = (definition: string) =>
    passwordFindings(source, { 'model.ts': definition }).map((finding) => finding.line);
  assert.deepEqual(lines(model), [12, 14]);
  assert.deepEqual(lines(model.replace('security.hash(value)', 'value')), [11, 12, 14]);
  assert.deepEqual(lines(model.replace("setDataValue('password'", "setDataValue('other'")), [11, 12, 14]);
});

test('a bare password parameter is contextual', () => {
  const source = [
    expressHeader,
    'export async function add(email: string, password: string) {',
    '  await User.create({ email, password });',
    '}',
  ].join('\n');
  const findings = passwordFindings(source);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
});

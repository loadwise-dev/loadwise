import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { createRuleContext, lint, withProgram } from '../helpers.js';
import { check } from '../../../lib/performance/orm/mongoose-patterns.js';
import { scanWithFixes } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

const mongooseTypes = `
  export declare class ObjectId { constructor(id?: string) }
  export declare class Schema { constructor(fields: object, options?: object); set(option: string, value: object): void; methods: Record<string, unknown> }
  export declare namespace Types { export { ObjectId } }
  export interface Document { toObject(options?: object): object; toJSON(options?: object): object; save(): Promise<this>; fullName: string }
  export interface Query<T> extends PromiseLike<T> { lean(): Query<object>; select(fields: string): Query<T>; populate(path: string): Query<T> }
  export interface Model<T> {
    find(filter?: object): Query<Document[]>;
    findOne(filter?: object): Query<Document | null>;
    findById(id: string): Query<Document | null>;
    aggregate(pipeline: object[]): Promise<object[]>;
  }
  export declare function model<T>(name: string, schema: object): Model<T>;
`;

test('aggregate ID matching depends on whether earlier stages preserve the original ID', () => {
  const source = `import {Model} from 'mongoose';
    declare const User: Model<object>;
    User.aggregate([{$group:{_id:'$status'}}, {$match:{_id:'active'}}]);
    User.aggregate([{$project:{_id:'$status'}}, {$match:{_id:'active'}}]);
    User.aggregate([{$project:{_id:1}}, {$match:{_id:'abc'}}]);`;
  const findings = lint(source, { 'node_modules/mongoose/index.d.ts': mongooseTypes });
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === 'mongoose-aggregate-uncast-id').map((finding) => finding.line),
    [5],
  );
});

const sequelizeTypes = `
  export declare class Model {
    static findOne(options?: object): Promise<Model | null>;
    static aggregate(field: string, fn: string): Promise<number>;
    toJSON(): object;
  }
`;

const files = {
  'node_modules/mongoose/index.d.ts': mongooseTypes,
  'node_modules/sequelize/index.d.ts': sequelizeTypes,
};

function findings(source: string, extraFiles: FileMap, ruleId: string) {
  return lint(source, { ...files, ...extraFiles }).filter((finding: Finding) => finding.ruleId === ruleId);
}

function hydrate(source: string, extraFiles: FileMap = {}) {
  return findings(source, extraFiles, 'mongoose-hydrate-for-to-object');
}

function uncastId(source: string, extraFiles: FileMap = {}) {
  return findings(source, extraFiles, 'mongoose-aggregate-uncast-id');
}

const mongooseModel = "import { model, Types } from 'mongoose';\nconst User = model<object>('User', {});\n";

test('an unresolved declaration cannot prove that only a conversion uses the result', (context) => {
  const source =
    mongooseModel + 'async function load() { const user = await User.findOne(); return user?.toObject(); }';
  withProgram(source, files, (program, file) => {
    const checker = program.getTypeChecker();
    const symbolAt = checker.getSymbolAtLocation.bind(checker);
    context.mock.method(checker, 'getSymbolAtLocation', (node: ts.Node) =>
      ts.isIdentifier(node) && node.text === 'user' ? undefined : symbolAt(node),
    );
    const rule = createRuleContext(program, { report: () => assert.fail('unresolved result') });
    function visit(node: ts.Node): void {
      if (ts.isCallExpression(node)) check(node, rule);
      ts.forEachChild(node, visit);
    }
    visit(file);
  });
});

test('only the model that owns a string id and a transform suppresses the two rules', () => {
  const source = `import { User, Session } from './models.js';
    export async function load(id: string) {
      await Session.aggregate([{ $match: { _id: id } }]);
      await User.aggregate([{ $match: { _id: id } }]);
      (await Session.findById(id))?.toJSON();
      return (await User.findById(id))?.toJSON();
    }`;
  const models = {
    'models.ts': `import { model, Schema } from 'mongoose';
      const schema = new Schema({ _id: String });
      schema.set('toJSON', { virtuals: true });
      export const Session = model('Session', schema);
      export const User = model('User', new Schema({ name: String }));`,
    'unrelated.ts': 'export const options = { toJSON: {}, _id: String };',
  };
  assert.deepEqual(
    uncastId(source, models).map(({ line }) => line),
    [4],
  );
  assert.deepEqual(
    hydrate(source, models).map(({ line }) => line),
    [6],
  );
});

test('follows default exports and aliases to schema definitions and method overrides', () => {
  const source = `import User from './models.js';
    export async function load(id: string) {
      await User.aggregate([{ $match: { _id: id } }]);
      return (await User.findById(id))?.toObject();
    }`;
  const models = {
    'models.ts': `import { model, Schema } from 'mongoose';
      const definition = { _id: String };
      const schema = new Schema(definition);
      schema.methods.toObject = () => ({});
      const User = model('User', schema);
      export default User;`,
  };
  assert.deepEqual(uncastId(source, models), []);
  assert.deepEqual(hydrate(source, models), []);
});

test('keeps a hydrated document that also escapes through a shorthand property', () => {
  assert.deepEqual(
    hydrate(
      mongooseModel +
        `export async function load(id: string) {
    const user = await User.findById(id);
    if (!user) return null;
    return { user, plain: user.toObject() };
  }`,
    ),
    [],
  );
});

test('reports a findById result that is only null-checked and converted with toObject()', () => {
  const found = hydrate(
    mongooseModel +
      'export async function load(id: string) {\n  const user = await User.findById(id);\n  if (!user) return null;\n  return user.toObject();\n}',
  );
  assert.equal(found.length, 1);
  assert.equal(found[0].line, 4);
});

test('reports an awaited findOne converted inline and a find mapped to toJSON()', () => {
  const found = hydrate(
    mongooseModel +
      'export async function load() {\n  const one = (await User.findOne({}))?.toJSON();\n  const all = (await User.find({})).map((doc) => doc.toJSON());\n  return { one, all };\n}',
  );
  assert.equal(found.length, 2);
});

test('document conversions stay manual when an imported schema can transform the output', (context) => {
  const result = scanWithFixes(context, {
    ...files,
    'main.ts': `import { model } from 'mongoose';
    import { schema } from 'account-model';
    const User = model<object>('User', schema);
    export async function load() {
      const objects = (await User.find({})).map(doc => doc.toObject());
      const json = (await User.find({})).map(doc => doc.toJSON());
      return { objects, json };
    }`,
    'node_modules/account-model/index.d.ts': 'export declare const schema: object;',
  });
  const found = result.findings.filter(({ ruleId }) => ruleId === 'mongoose-hydrate-for-to-object');
  assert.equal(found.length, 2);
  for (const finding of found) {
    assert.equal(finding.fix, undefined);
    assert.match(finding.message, /redact/i);
  }
});

test('reports through a select() chain', () => {
  const found = hydrate(
    mongooseModel +
      "export async function load(id: string) {\n  const user = await User.findById(id).select('name');\n  return user?.toObject();\n}",
  );
  assert.equal(found.length, 1);
});

test('stays quiet when the chain already calls lean()', () => {
  const found = hydrate(
    mongooseModel +
      "export async function load(id: string) {\n  const user: any = await User.findById(id).select('name').lean();\n  return user.toObject();\n}",
  );
  assert.deepEqual(found, []);
});

test('stays quiet when the document is used for more than the conversion', () => {
  const found = hydrate(
    mongooseModel +
      [
        'export async function save(id: string) {',
        '  const user = await User.findById(id);',
        '  if (!user) return null;',
        '  await user.save();',
        '  return user.toObject();',
        '}',
        'export async function virtuals(id: string) {',
        '  const user = await User.findById(id);',
        '  return { name: user?.fullName, plain: user?.toObject() };',
        '}',
        'export async function passed(id: string, audit: (doc: unknown) => void) {',
        '  const user = await User.findById(id);',
        '  audit(user);',
        '  return user?.toObject();',
        '}',
        'export async function withOptions(id: string) {',
        '  const user = await User.findById(id);',
        '  return user?.toObject({ virtuals: true });',
        '}',
      ].join('\n'),
  );
  assert.deepEqual(found, []);
});

test('stays quiet when the model uses a schema with custom conversion settings', () => {
  const found = hydrate(
    `import { model } from 'mongoose';
    import { schema } from './user.schema.js';
    const User = model('User', schema);
    export async function load(id: string) { return (await User.findById(id))?.toJSON(); }`,
    {
      'user.schema.ts':
        "import { Schema } from 'mongoose'; export const schema = new Schema({}, { toJSON: { virtuals: true } });",
    },
  );
  assert.deepEqual(found, []);
});

test('stays quiet for a Sequelize Model findOne converted with toJSON()', () => {
  const found = hydrate(
    [
      "import { Model } from 'sequelize';",
      'class User extends Model {}',
      'declare const Accounts: typeof Model;',
      'export async function load() {',
      '  const user = await User.findOne({});',
      '  const account = (await Accounts.findOne({}))?.toJSON();',
      '  return { account, user: user?.toJSON() };',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(found, []);
});

test('stays quiet for a project class whose type is named Model', () => {
  const found = hydrate(
    [
      'class Model { findOne(): Promise<{ toObject(): object } | null> { return Promise.resolve(null); } }',
      'const repository = new Model();',
      'export async function load() {',
      '  return (await repository.findOne())?.toObject();',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(found, []);
});

test('reports a string _id in an aggregate $match stage', () => {
  const found = uncastId(
    mongooseModel +
      "export async function load(id: string) {\n  return User.aggregate([{ $match: { _id: id } }, { $match: { _id: 'abc' } }]);\n}",
  );
  assert.equal(found.length, 2);
});

test('stays quiet for cast, union-typed, operator and Sequelize aggregate values', () => {
  const found = uncastId(
    mongooseModel +
      [
        "import { Model } from 'sequelize';",
        'class Order extends Model {}',
        'export async function load(id: string, either: string | Types.ObjectId) {',
        '  await User.aggregate([{ $match: { _id: new Types.ObjectId(id) } }]);',
        '  await User.aggregate([{ $match: { _id: either } }]);',
        '  await User.aggregate([{ $match: { _id: { $in: [id] } } }]);',
        "  await Order.aggregate('total', 'sum');",
        '}',
      ].join('\n'),
  );
  assert.deepEqual(found, []);
});

test('stays quiet when a schema declares a String _id', () => {
  const found = uncastId(
    `import { model } from 'mongoose';
    import { definition } from './user.schema.js';
    const User = model('User', definition);
    export async function load(id: string) { return User.aggregate([{ $match: { _id: id } }]); }`,
    { 'user.schema.ts': 'export const definition = { _id: { type: String, default: () => "uuid" } };' },
  );
  assert.deepEqual(found, []);
});

test('reports an untyped model(...) receiver when mongoose types are missing', () => {
  const found = lint(
    [
      "import { model } from 'mongoose';",
      "const User = model('User', {});",
      'export async function load(id: string) {',
      '  return User.aggregate([{ $match: { _id: id } }]);',
      '}',
    ].join('\n'),
  ).filter((finding: Finding) => finding.ruleId === 'mongoose-aggregate-uncast-id');
  assert.equal(found.length, 1);
});

test('treats ternary condition on a stored document as a presence check', () => {
  const found = hydrate(
    mongooseModel +
      'export async function load(id: string) {\n  const user = await User.findById(id);\n  return user ? user.toObject() : null;\n}',
  );
  assert.equal(found.length, 1);
});

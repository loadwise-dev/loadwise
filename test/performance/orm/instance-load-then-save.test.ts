import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

const files = {
  'node_modules/sequelize/index.d.ts': `
    interface IntegerType { (length: number): IntegerType; readonly UNSIGNED: IntegerType; readonly ZEROFILL: IntegerType }
    export declare class Sequelize { static readonly DataTypes: typeof DataTypes; static readonly STRING: unknown; define(name: string, attributes: object): typeof Model; addHook(name: string, hook: () => void): void }
    export declare const DataTypes: { STRING: unknown; INTEGER: IntegerType; DECIMAL: IntegerType; VIRTUAL: unknown };
    export declare class Model {
      static init(attributes: object, options: object): void;
      static findByPk<M extends Model>(this: new () => M, id: unknown, options?: object): Promise<M | null>;
      static findOne<M extends Model>(this: new () => M, options: object): Promise<M | null>;
      static update(values: object, options: object): Promise<[number]>;
      save(): Promise<this>;
    }
    export default Sequelize;`,
  'node_modules/sequelize-typescript/index.d.ts': "export { Sequelize } from 'sequelize';",
  'node_modules/mongoose/index.d.ts': `
    export declare class Schema { constructor(definition: object, options?: object); virtual(path: string): void }
    export declare class Connection { plugin(handler: () => void): this }
    export declare class Mongoose { plugin(handler: () => void): this }
    export interface Query<T> extends PromiseLike<T> { select(fields: string): Query<T> }
    export type HydratedDocument<T> = T & { save(): Promise<unknown> };
    export interface Model<T> {
      findById(id: string): Query<HydratedDocument<T> | null>;
      findOne(filter: object): Query<HydratedDocument<T> | null>;
      discriminator(name: string, schema: object): Model<T>;
    }
    export declare function model<T>(name: string, schema: object): Model<T>;
    export declare function plugin(handler: () => void): void;`,
};

const sequelizeHeader = `import { Model, DataTypes } from 'sequelize';
class User extends Model {
  declare id: number;
  declare name: string;
  declare logins: number;
  get label(): string { return this.name; }
}
User.init({ id: { type: DataTypes.INTEGER, primaryKey: true }, name: DataTypes.STRING, logins: { type: DataTypes.INTEGER, allowNull: false } }, { timestamps: false });
`;
const mongooseHeader = `import { model } from 'mongoose';
interface Account { name: string; logins: number; tags: string[] }
const Account = model<Account>('Account', { name: String, logins: Number, tags: [String] });
`;

function reported(source: string, extraFiles: FileMap = {}) {
  return lint(source, { ...files, ...extraFiles }).filter(
    (finding: Finding) => finding.ruleId === 'orm-load-then-save',
  );
}

test('recognizes qualified Sequelize column data types through imported package identities', () => {
  const named = sequelizeHeader.replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize as ORM }');
  const namespace = "import * as orm from 'sequelize';\n" + named;
  const defaultConstructor = "import ORM from 'sequelize';\n" + sequelizeHeader;
  const commonJs = "const ORM = require('sequelize');\n" + sequelizeHeader;
  const subclassConstructor = "import { Sequelize as ORM } from 'sequelize-typescript';\n" + sequelizeHeader;
  for (const [header, type] of [
    [named, 'ORM.DataTypes.STRING'],
    [named, 'ORM.STRING'],
    [defaultConstructor, 'ORM.DataTypes.STRING'],
    [subclassConstructor, 'ORM.DataTypes.STRING'],
    [namespace, 'orm.DataTypes.STRING'],
    [namespace, "orm['DataTypes']['STRING']"],
    [namespace, 'orm.Sequelize.DataTypes.STRING'],
    [commonJs, 'ORM.STRING'],
    [commonJs, 'ORM.DataTypes.STRING'],
    [sequelizeHeader, "require('sequelize').Sequelize.STRING"],
    [sequelizeHeader, "require('sequelize').Sequelize.DataTypes.STRING"],
    [sequelizeHeader, "require('sequelize').DataTypes.STRING"],
    [commonJs + 'const ImportAlias = ORM;\n', 'ImportAlias.STRING'],
    [named + 'const Types = ORM.DataTypes;\n', 'Types.STRING'],
    [named + 'const Types = ORM.DataTypes;\nconst Alias = Types;\n', 'Alias.STRING'],
    [defaultConstructor + 'const Types = ORM.DataTypes;\n', 'Types.STRING'],
    [subclassConstructor + 'const Types = ORM.DataTypes;\n', 'Types.STRING'],
    [sequelizeHeader + "const Types = require('sequelize').Sequelize.DataTypes;\n", 'Types.STRING'],
  ] as const) {
    const source = header.replace('name: DataTypes.STRING', 'name: ' + type);
    const [finding] = reported(source + sequelizeWrite('user.name = inputName;'));
    assert.match(finding?.message ?? '', /User\.update\(/, type);
  }
});

test('ignores a namespace-only constructor alias and a shadowed require', () => {
  const usingType = sequelizeHeader.replace('name: DataTypes.STRING', 'name: ORM.STRING');
  const write = sequelizeWrite('user.name = inputName;');
  const namespace = "import * as ORM from 'sequelize';\n";
  const fake = "const require = (module: string) => ({ STRING: module });\nconst ORM = require('sequelize');\n";
  assert.deepEqual(reported(namespace + usingType + write), []);
  assert.deepEqual(reported(fake + usingType + write), []);
});

test('bounds Sequelize DataTypes alias chain resolution depth', () => {
  const named = sequelizeHeader.replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize as ORM }');
  const aliases = Array.from({ length: 10 }, (_, index) =>
    index === 0 ? 'const Types0 = ORM.DataTypes;\n' : `const Types${index} = Types${index - 1};\n`,
  ).join('');
  const source = (named + aliases).replace('name: DataTypes.STRING', 'name: Types9.STRING');
  assert.deepEqual(reported(source + sequelizeWrite('user.name = inputName;')), []);
});

test('recognizes documented numeric Sequelize type modifiers only on real data types', () => {
  const write = sequelizeWrite('user.logins += 1;');
  const source = sequelizeHeader.replace(
    'type: DataTypes.INTEGER, allowNull: false',
    'type: DataTypes.INTEGER(10).UNSIGNED.ZEROFILL, allowNull: false',
  );
  assert.match(reported(source + write)[0]?.message ?? '', /User\.increment\(/);
  const fake = 'const orm = { DataTypes: { INTEGER: { UNSIGNED: 1 } } };\n' + sequelizeHeader;
  assert.deepEqual(
    reported(
      fake.replace(
        'type: DataTypes.INTEGER, allowNull: false',
        'type: orm.DataTypes.INTEGER.UNSIGNED, allowNull: false',
      ) + write,
    ),
    [],
  );
  const unknown = sequelizeHeader.replace(
    'type: DataTypes.INTEGER, allowNull: false',
    'type: DataTypes.INTEGER.unproven, allowNull: false',
  );
  assert.deepEqual(reported(unknown + write), []);
  const calledModifier = source.replace('INTEGER(10).UNSIGNED.ZEROFILL', 'INTEGER.UNSIGNED()');
  assert.deepEqual(reported(calledModifier + write), []);
});

test('accepts unsigned decimal for assignment while declining decimal counter advice', () => {
  const decimal = sequelizeHeader.replace('name: DataTypes.STRING', 'name: DataTypes.DECIMAL.UNSIGNED');
  assert.match(reported(decimal + sequelizeWrite('user.name = inputName;'))[0]?.message ?? '', /User\.update\(/);
  const counter = sequelizeHeader.replace(
    'type: DataTypes.INTEGER, allowNull: false',
    'type: DataTypes.DECIMAL.UNSIGNED, allowNull: false',
  );
  assert.deepEqual(reported(counter + sequelizeWrite('user.logins += 1;')), []);
});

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
  assert.equal(finding.line, 13);
  assert.match(
    finding.message,
    /\x60User\.update\(.*?, \{ where: \{ \[Op\.and\]: \[\{ \[User\.primaryKeyAttribute\]: id \}, changedValuePredicate\] \} \}\)\x60 writes without the read/,
  );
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
  assert.match(
    finding.message,
    /`Account\.updateOne\(\{ _id: id \}, \{ \$set: \{ name \} \}, \{ runValidators: true \}\)`/,
  );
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
  assert.match(finding.message, /\x60User\.increment\(.*?, \{ where: \{ \[User\.primaryKeyAttribute\]: id \} \}\)\x60/);
  assert.match(finding.message, /logins: -1(?:[ ,}])/);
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

const untypedSequelize = `import { Model, DataTypes } from 'sequelize';
class User extends Model {}
User.init({ id: { type: DataTypes.INTEGER, primaryKey: true }, name: DataTypes.STRING, logins: { type: DataTypes.INTEGER, allowNull: false } }, {});
`;

function sequelizeWrite(writes: string, options = { load: 'User.findByPk(id)', guard: '!user' }) {
  return `export async function changeUser(id: number, inputName: string, amount: number) {
  const user = await ${options.load};
  if (${options.guard}) return;
  ${writes}
  await user.save();
}`;
}

test('reports known scalar init attributes behind a nullish guard', () => {
  const [finding] = reported(
    untypedSequelize.replace('}, {});', '}, { timestamps: false });') +
      sequelizeWrite('user.name = inputName;', { load: 'User.findByPk(id)', guard: 'user == null' }),
  );
  assert.match(finding?.message ?? '', /name: inputName/);
  const unsupported = reported(untypedSequelize + sequelizeWrite('user.missing = inputName;'));
  assert.deepEqual(unsupported, []);
});

test('does not turn a Sequelize findOne predicate into a bulk update', () => {
  const [finding] = reported(
    sequelizeHeader +
      sequelizeWrite('user.name = inputName;', {
        load: 'User.findOne({ where: { name: inputName } })',
        guard: '!user',
      }),
  );
  assert.match(finding?.message ?? '', /primary key of the selected row/);
  assert.doesNotMatch(finding.message, /\{ where \}/);
});

test('prints actual values, keys, and amounts and keeps mixed changes in one database update', () => {
  const [finding] = reported(sequelizeHeader + sequelizeWrite('user.name = inputName;\n  user.logins -= amount;'));
  assert.match(finding.message, /name: inputName/);
  assert.match(finding.message, /logins: -\(amount\)/);
  assert.match(finding.message, /primaryKeyAttribute\]: id/);
  assert.match(finding.message, /one database update.*Apply adjustments independently of the assignment comparison/);
  assert.doesNotMatch(finding.message, /User\.(?:update|increment)\(/);
  const [mongoose] = reported(
    mongooseHeader +
      `export async function rename(id: string, inputName: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = inputName;
  await account.save();
}`,
  );
  assert.match(mongoose.message, /updateOne\(\{ _id: id \}, \{ \$set: \{ name: inputName \}/);
});

test('does not recommend regrouping an assignment and a counter on one field', () => {
  const findings = reported(sequelizeHeader + sequelizeWrite('user.logins = amount;\n  user.logins++;'));
  assert.deepEqual(findings, []);
});

test('does not replace reads or saves with different hooks, validators or version checks', () => {
  const sequelize = sequelizeWrite('user.logins += amount;');
  for (const header of [
    sequelizeHeader.replace('}, { timestamps: false });', "}, { version: 'revision' });"),
    sequelizeHeader.replace('}, { timestamps: false });', "}, { 'version': 'revision' });"),
    sequelizeHeader + 'User.beforeFind(() => {});',
    sequelizeHeader + 'User.beforeBulkUpdate(() => {});',
    sequelizeHeader.replace('allowNull: false', 'allowNull: false, validate: { min: 1 }'),
  ])
    assert.deepEqual(reported(header + sequelize), [], header);
  const mongoose =
    mongooseHeader +
    `export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  for (const declaration of [
    "new Schema({}, { optimisticConcurrency: ['name'] });",
    "new Schema({}, { 'optimisticConcurrency': ['name'] });",
    "schema.pre(['save', 'validate'], () => {});",
    "schema.pre('find', () => {});",
    "schema.pre ('find', () => {});",
    "schema.pre('updateMany', () => {});",
    "schema.path('name').validate(() => true);",
  ])
    assert.deepEqual(reported(mongoose + declaration), [], declaration);
  assert.deepEqual(reported(mongoose.replace('name: string) {', 'name: string | undefined) {')), []);
});

test('an unrelated model virtual does not hide a stored field', () => {
  const other = 'Other.init({ name: DataTypes.VIRTUAL }, {});';
  assert.equal(reported(untypedSequelize + other + sequelizeWrite('user.name = inputName;')).length, 1);
  const virtual = untypedSequelize.replace('DataTypes.STRING', 'DataTypes.VIRTUAL');
  assert.deepEqual(reported(virtual + sequelizeWrite('user.name = inputName;')), []);
});

test('reports a Sequelize define model only when the effective attribute is known and stored', () => {
  const header = `import { Sequelize, DataTypes } from 'sequelize';
const db = new Sequelize();
const User = db.define('User', { name: DataTypes.STRING });
`;
  const write = sequelizeWrite('user.name = inputName;');
  assert.equal(reported(header + write).length, 1);
  const overridden = header.replace('DataTypes.STRING', 'DataTypes.STRING, name: DataTypes.VIRTUAL');
  assert.deepEqual(reported(overridden + write), []);
});

test('uses the loaded Mongoose model schema when checking virtuals', () => {
  const source =
    mongooseHeader.replace('{ model }', '{ model, Schema }').replace(
      "const Account = model<Account>('Account', { name: String, logins: Number, tags: [String] });",
      `const schema = new Schema({ name: String });
const other = new Schema({});
other.virtual('name');
const Account = model<Account>('Account', schema);`,
    ) +
    `export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  assert.equal(reported(source).length, 1);
  assert.deepEqual(reported(source.replace("other.virtual('name')", "schema.virtual('name')")), []);
  const configuredByHelper = source.replace("other.virtual('name')", 'configure(schema);');
  assert.deepEqual(reported('declare function configure(schema: object): void;\n' + configuredByHelper), []);
});

test('leaves repeated counter adjustments in their original order', () => {
  assert.deepEqual(reported(sequelizeHeader + sequelizeWrite('user.logins += amount;\n  user.logins++;')), []);
});

test('preserves the selected Mongoose document and does not move a dynamic finder argument', () => {
  const body = `
export async function rename(selectId: () => string, name: string) {
  const account = await Account.findOne({ name });
  if (!account) return;
  account.name = name;
  await account.save();
}
`;
  const [findOne] = reported(mongooseHeader + body);
  assert.match(findOne.message, /original finder predicates, including authorization conditions/);
  assert.doesNotMatch(findOne.message, /updateOne\(\{ name \}/);
  const [dynamicId] = reported(mongooseHeader + body.replace('findOne({ name })', 'findById(selectId())'));
  assert.match(dynamicId.message, /_id: account\._id/);
  assert.doesNotMatch(dynamicId.message, /updateOne\([^\n]*selectId/);
  const [sequelizeId] = reported(
    sequelizeHeader +
      sequelizeWrite('user.name = inputName;', {
        load: 'User.findByPk(Math.floor(id))',
        guard: '!user',
      }),
  );
  assert.match(sequelizeId.message, /primary key of the selected row/);
  assert.doesNotMatch(sequelizeId.message, /update\([^\n]*Math\.floor/);
});

test('does not bypass attribute or model validators, or accessor declarations', () => {
  const attributeValidator = untypedSequelize.replace(
    'name: DataTypes.STRING',
    'name: { type: DataTypes.STRING, validate: { notEmpty: true } }',
  );
  assert.deepEqual(reported(attributeValidator + sequelizeWrite('user.name = inputName;')), []);
  const modelValidator = untypedSequelize.replace('}, {});', '}, { validate: { checkCount() {} } });');
  assert.deepEqual(reported(modelValidator + sequelizeWrite('user.logins += amount;')), []);
  const accessor = untypedSequelize.replace(
    'extends Model {}',
    'extends Model { set name(value: string) { String(value); } }',
  );
  assert.deepEqual(reported(accessor + sequelizeWrite('user.name = inputName;')), []);
});

test('does not treat a declared field as stored when its runtime definition is opaque', () => {
  const sequelize = sequelizeHeader.replace(
    'User.init({ id: { type: DataTypes.INTEGER, primaryKey: true }, name: DataTypes.STRING, logins: { type: DataTypes.INTEGER, allowNull: false } }, { timestamps: false });',
    'declare const attributes: object; User.init(attributes, {});',
  );
  assert.deepEqual(reported(sequelize + sequelizeWrite('user.name = inputName;')), []);
  const mongo = mongooseHeader.replace(
    "model<Account>('Account', { name: String, logins: Number, tags: [String] })",
    "model<Account>('Account', makeSchema())",
  );
  const findings = reported(
    mongo +
      `
declare function makeSchema(): object;
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}
`,
  );
  assert.deepEqual(findings, []);
});

test('keeps source literals and formatting out of rendered advice', () => {
  const [finding] = reported(
    sequelizeHeader +
      sequelizeWrite(`user.name = String(
    'ordinary fixed profile label'
  );`),
  );
  assert.doesNotMatch(finding.message, /ordinary fixed profile label|\n|\r/);
});

test('retains a Sequelize lookup if the model has a composite key', () => {
  const composite = untypedSequelize.replace(
    'name: DataTypes.STRING',
    'tenantKey: { type: DataTypes.INTEGER, primaryKey: true }, numericKey: { type: DataTypes.INTEGER, primaryKey: true }, name: DataTypes.STRING',
  );
  const [finding] = reported(composite + sequelizeWrite('user.name = inputName;'));
  assert.match(finding.message, /complete primary key/);
  assert.doesNotMatch(finding.message, /User\.update\(/);
});

test('retains document behavior with opaque versioning, validation options and global plugins', () => {
  const versionedModel = untypedSequelize
    .replace('User.init(', 'declare const versionField: string; User.init(')
    .replace('}, {});', '}, { version: versionField });');
  assert.deepEqual(reported(versionedModel + sequelizeWrite('user.name = inputName;')), []);
  const body = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  const schema = `import { model, Schema } from 'mongoose';
const options = { optimisticConcurrency: ['name'] };
interface Account { name: string }
const Account = model<Account>('Account', new Schema({ name: String }, { optimisticConcurrency: options.optimisticConcurrency }));
`;
  assert.deepEqual(reported(schema + body), []);
  assert.deepEqual(
    reported(
      schema.replace('optimisticConcurrency: options.optimisticConcurrency', 'validateBeforeSave: false') + body,
    ),
    [],
  );
  const globalPlugin = mongooseHeader.replace('{ model }', 'mongoose, { model }') + '\nmongoose.plugin(() => {});';
  assert.deepEqual(reported(globalPlugin + body), []);
  const required = mongooseHeader.replace('name: String', 'name: { type: String, required: true }');
  assert.deepEqual(reported(required + body), []);
  const conditionalRequired =
    'declare function requiresName(): boolean;\n' + required.replace('required: true', 'required: requiresName');
  assert.deepEqual(reported(conditionalRequired + body), []);
});

test('preserves not-found handling in recommended writes', () => {
  const [sequelize] = reported(untypedSequelize + sequelizeWrite('user.name = inputName;'));
  assert.match(sequelize.message, /matched-row count/);
  const [guarded] = reported(sequelizeHeader + sequelizeWrite('user.name = inputName;'));
  assert.match(guarded.message, /Zero matched rows can mean either missing or unchanged/);
  const [mongoose] = reported(
    mongooseHeader +
      `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`,
  );
  assert.match(mongoose.message, /matchedCount/);
  assert.match(mongoose.message, /unchanged values/);
});

test('keeps missing or nullable keys out of direct writes', () => {
  const noKey = untypedSequelize
    .replace('id: { type: DataTypes.INTEGER, primaryKey: true }, ', '')
    .replace('}, {});', '}, { noPrimaryKey: true });');
  const [missingKey] = reported(noKey + sequelizeWrite('user.name = inputName;'));
  assert.doesNotMatch(missingKey.message, /User\.update\(/);
  const [nullable] = reported(
    sequelizeHeader + sequelizeWrite('user.name = inputName;').replace('id: number', 'id: number | null'),
  );
  assert.doesNotMatch(nullable.message, /User\.update\(/);
  const [mutable] = reported(
    sequelizeHeader +
      'let currentId = 1;\n' +
      sequelizeWrite('user.name = inputName;', { load: 'User.findByPk(currentId)', guard: '!user' }),
  );
  assert.doesNotMatch(mutable.message, /User\.update\(/);
});

test('keeps nullable counters out of direct Sequelize arithmetic', () => {
  const nullable = sequelizeHeader.replace('allowNull: false', 'allowNull: true');
  assert.deepEqual(reported(nullable + sequelizeWrite('user.logins += amount;')), []);
});

test('declines opaque Mongoose schema handlers attached by path or through a model', () => {
  const schema = mongooseHeader
    .replace('{ model }', '{ model, Schema }')
    .replace(
      "model<Account>('Account', { name: String, logins: Number, tags: [String] })",
      "model<Account>('Account', schema)",
    )
    .replace('const Account', 'const schema = new Schema({ name: String });\nconst Account');
  const body = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  for (const config of [
    'Account.schema.plugin(() => {});',
    "schema.path('name').set((value: string) => value.trim());",
    "schema.path('name').required(true);",
    "schema.pre('init', () => {});",
    'schema.pre(/^find/, () => {});',
    "schema.static('findById', () => {});",
    'schema.statics.findById = async function () {};',
    "const path = schema.path('name'); path.set((value: string) => value.trim());",
  ])
    assert.deepEqual(reported(schema + config + body), [], config);
});

test('requires a declared key for direct Sequelize advice and preserves unchanged saves', () => {
  const implicit = untypedSequelize.replace('id: { type: DataTypes.INTEGER, primaryKey: true }, ', '');
  const [unknownKey] = reported(implicit + sequelizeWrite('user.name = inputName;'));
  assert.doesNotMatch(unknownKey.message, /User\.update\(/);
  const [knownKey] = reported(sequelizeHeader + sequelizeWrite('user.name = inputName;'));
  assert.match(knownKey.message, /unchanged values/);
});

test('retains required document validation and opaque schema configuration', () => {
  const schema = mongooseHeader
    .replace('{ model }', '{ model, Schema, Connection, Mongoose }')
    .replace(
      "model<Account>('Account', { name: String, logins: Number, tags: [String] })",
      "model<Account>('Account', schema)",
    )
    .replace('const Account', 'const schema = new Schema({ name: String });\nconst Account');
  const body = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  assert.equal(reported(schema + body).length, 1);
  const required = schema.replace('name: String', 'name: String, accountStatus: { type: String, required: true }');
  assert.deepEqual(reported(required + body), []);
  for (const setup of [
    'schema.options.optimisticConcurrency = true;',
    'declare const connection: Connection; connection.plugin(() => {});',
    'const separate = new Mongoose(); separate.plugin(() => {});',
    'declare function configure(schema: object): void; configure(Account.schema);',
    'schema.loadClass(class { get name() { return "fixed"; } });',
  ])
    assert.deepEqual(reported(schema + setup + body), [], setup);
});

test('keeps model-specific save overrides and paranoid filtering intact', () => {
  const override = sequelizeHeader.replace('declare id: number;', 'declare id: number; async save() { return this; }');
  assert.deepEqual(reported(override + sequelizeWrite('user.name = inputName;')), []);
  const paranoid = sequelizeHeader.replace('}, { timestamps: false });', '}, { paranoid: true });');
  assert.deepEqual(reported(paranoid + sequelizeWrite('user.name = inputName;')), []);
});

test('does not reuse a finder parameter captured by a nested callback', () => {
  const body = sequelizeWrite('user.name = inputName;').replace(
    '  const user =',
    '  queueMicrotask(() => { id = 2; });\n  const user =',
  );
  const [finding] = reported(sequelizeHeader + body);
  assert.match(finding.message, /retain the lookup/);
});

test('keeps an opaque Mongoose path type out of direct advice', () => {
  const schema = mongooseHeader.replace('name: String', 'name: CustomText');
  const body = `
declare const CustomText: object;
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  assert.deepEqual(reported(schema + body), []);
});

test('keeps runtime ORM overrides and Sequelize default scopes out of bulk-write advice', () => {
  const body = sequelizeWrite('user.name = inputName;');
  for (const setup of [
    'User.prototype.save = async function () { return this; };',
    "User['prototype']['validate'] = async function () {};",
    'const recordMethods = User.prototype; recordMethods.save = async function () { return this; };',
    "Object.defineProperty(User.prototype, 'validate', { value: async function () {} });",
  ])
    assert.deepEqual(reported(sequelizeHeader + setup + body), [], setup);
  const customValidate = sequelizeHeader.replace('declare id: number;', 'declare id: number; async validate() {}');
  assert.deepEqual(reported(customValidate + body), []);
  const defaultScope = sequelizeHeader.replace(
    '}, { timestamps: false });',
    '}, { defaultScope: { where: { active: true } } });',
  );
  assert.deepEqual(reported(defaultScope + body), []);
});

test('keeps bound global plugins and computed Mongoose middleware out of bulk-write advice', () => {
  const schema = mongooseHeader
    .replace('{ model }', 'mongoose, { model, Schema }')
    .replace(
      "model<Account>('Account', { name: String, logins: Number, tags: [String] })",
      "model<Account>('Account', schema)",
    )
    .replace('const Account', 'const schema = new Schema({ name: String });\nconst Account');
  const body = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  for (const setup of [
    "mongoose['plugin'](() => {});",
    'const loadPlugin = mongoose.plugin.bind(mongoose); loadPlugin(() => {});',
    "schema['pre']('save', () => {});",
    'schema.methods.save = async function () {};',
  ])
    assert.deepEqual(reported(schema + setup + body), [], setup);
});

test('requires a changed-value predicate for timestamped Sequelize updates', () => {
  const timestamped = sequelizeHeader.replace('}, { timestamps: false });', '}, {});');
  const [finding] = reported(timestamped + sequelizeWrite('user.name = inputName;'));
  assert.match(finding.message, /changed-value predicate/);
  assert.match(finding.message, /retain the lookup and save/);
  assert.doesNotMatch(finding.message, /User\.update\(/);
  const [mixed] = reported(timestamped + sequelizeWrite('user.name = inputName;\n  user.logins += amount;'));
  assert.match(mixed.message, /retain the lookup and save/);
});

test('preserves queried Mongoose document behavior for shards, setters, and timestamps', () => {
  const header = mongooseHeader
    .replace('{ model }', '{ model, Schema }')
    .replace(
      "model<Account>('Account', { name: String, logins: Number, tags: [String] })",
      "model<Account>('Account', schema)",
    )
    .replace('const Account', 'const schema = new Schema({ name: String });\nconst Account');
  const body = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  const withOptions = (options: string) =>
    header.replace('new Schema({ name: String })', 'new Schema({ name: String }, ' + options + ')');
  assert.deepEqual(reported(withOptions('{ shardKey: { organizationId: 1 } }') + body), []);
  const setter = header.replace(
    'new Schema({ name: String })',
    'new Schema({ name: { type: String, set(value: string) { return value.trim(); } } })',
  );
  assert.deepEqual(reported(setter + body), []);
  const [timestamped] = reported(withOptions('{ timestamps: { updatedAt: "modified_on" } }') + body);
  assert.match(timestamped?.message ?? '', /retain the lookup and save/);
  assert.doesNotMatch(timestamped.message, /Account\.updateOne\(/);
});

test('skips quoted Sequelize hook options', () => {
  const header = sequelizeHeader.replace('timestamps: false', "timestamps: false, 'hooks': behavior");
  assert.deepEqual(
    reported('declare const behavior: object;\n' + header + sequelizeWrite('user.name = inputName;')),
    [],
  );
});

test('finds a Sequelize init in the consuming module and rejects unrelated initialization files', () => {
  const model = "import { Model } from 'sequelize'; export class User extends Model { declare name: string; }";
  const lookup = "import { User } from './user.js';\n";
  const types = "import { DataTypes } from 'sequelize';\n";
  const init =
    'User.init({ id: { type: DataTypes.INTEGER, primaryKey: true }, name: DataTypes.STRING }, { timestamps: false });\n';
  const write = sequelizeWrite('user.name = inputName;');
  const [finding] = reported(lookup + types + init + write, { 'user.ts': model });
  assert.match(finding?.message ?? '', /User\.update\(/);
  assert.deepEqual(reported(lookup + write, { 'user.ts': model, 'unused-setup.ts': lookup + types + init }), []);
  const [fromImportedSetup] = reported("import './setup.js';\n" + lookup + write, {
    'user.ts': model,
    'setup.ts': lookup + types + init,
  });
  assert.match(fromImportedSetup?.message ?? '', /User\.update\(/);
  assert.deepEqual(reported(lookup + types + init + init + write, { 'user.ts': model }), []);
});

test('retains selected record identity with unknown and mutable finder keys', () => {
  for (const kind of ['any', 'unknown']) {
    const [finding] = reported(
      mongooseHeader +
        `
export async function rename(id: ${kind}, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`,
    );
    assert.match(finding.message, /keep the lookup/);
    assert.match(finding.message, /_id: account\._id/);
  }
  const dateKey = sequelizeWrite('user.name = inputName;').replace('id: number', 'id: Date');
  const [finding] = reported(sequelizeHeader + dateKey);
  assert.match(finding.message, /retain the lookup/);
  assert.doesNotMatch(finding.message, /User\.update\(/);
});

test('keeps validation of unchanged schema and model attributes', () => {
  const mongoose = mongooseHeader.replace('logins: Number', 'logins: { type: Number, min: 0 }');
  const write = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  assert.deepEqual(reported(mongoose + write), []);
  const sequelize = sequelizeHeader.replace('allowNull: false', 'allowNull: false, validate: { min: 0 }');
  assert.deepEqual(reported(sequelize + sequelizeWrite('user.name = inputName;')), []);
});

test('honors global Sequelize model defaults on the known owning instance', () => {
  const header = sequelizeHeader
    .replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize }')
    .replace('class User', 'const database = new Sequelize({ define: { paranoid: true } });\nclass User')
    .replace('timestamps: false', 'timestamps: false, sequelize: database');
  assert.deepEqual(reported(header + sequelizeWrite('user.name = inputName;')), []);
});

test('does not bypass custom prototype methods installed through Object or Reflect', () => {
  const inherited = sequelizeHeader.replace(
    'class User extends Model',
    'class BaseUser extends Model {}\nclass User extends BaseUser',
  );
  const statement = sequelizeWrite('user.name = inputName;');
  assert.deepEqual(reported(inherited + 'Object.assign(BaseUser.prototype, { async save() {} });\n' + statement), []);
  assert.deepEqual(
    reported(
      inherited +
        "Reflect.defineProperty(BaseUser.prototype, 'validate', { value: async function () {} });\n" +
        statement,
    ),
    [],
  );
});

test('keeps opaque Sequelize owners and new prototype writers out of direct advice', () => {
  const owner = sequelizeHeader.replace('timestamps: false', 'timestamps: false, sequelize: owner');
  const factory = 'declare function makeOwner(): object;\nconst owner = makeOwner();\n';
  assert.deepEqual(reported(factory + owner + sequelizeWrite('user.name = inputName;')), []);
  for (const mutation of [
    "Reflect.set(User.prototype, 'save', async function () {});",
    "Object.defineProperty(User.prototype, 'name', { set(value) {} });",
  ])
    assert.deepEqual(reported(sequelizeHeader + mutation + sequelizeWrite('user.name = inputName;')), []);
});

test('does not recommend an application-defined static write method', () => {
  const hook = sequelizeHeader.replace(
    'declare id: number;',
    'declare id: number; static async update() { return [0]; }',
  );
  assert.deepEqual(reported(hook + sequelizeWrite('user.name = inputName;')), []);
});

test('preserves runtime finder, write, and computed hook behavior for the owning model', () => {
  const write = sequelizeWrite('user.name = inputName;');
  for (const setup of [
    'User.findByPk = async () => null;',
    'const loadedModel = User; loadedModel.update = async () => [0];',
    "Reflect.set(User, 'update', async () => [0]);",
    "User['addHook'](configuredHook, () => {});",
  ])
    assert.deepEqual(reported(sequelizeHeader + 'declare const configuredHook: string;\n' + setup + write), []);
  assert.equal(
    reported(sequelizeHeader + 'class OtherUser extends Model {} OtherUser.findByPk = async () => null;' + write)
      .length,
    1,
  );
});

test('preserves missing-row errors when the first write precedes the guard', () => {
  const write = sequelizeWrite('user.name = inputName;', { load: 'User.findByPk(id)', guard: '!user' });
  assert.deepEqual(
    reported(
      sequelizeHeader +
        write.replace(
          '  if (!user) return;\n  user.name = inputName;',
          '  user.name = inputName;\n  if (!user) return;',
        ),
    ),
    [],
  );
});

test('preserves shorthand global hooks on a known Sequelize owner', () => {
  const source = sequelizeHeader
    .replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize }')
    .replace(
      'class User',
      'declare function configureHooks(): object; const hooks = configureHooks(); const database = new Sequelize({ hooks });\nclass User',
    )
    .replace('timestamps: false', 'timestamps: false, sequelize: database');
  assert.deepEqual(reported(source + sequelizeWrite('user.name = inputName;')), []);
  const shorthand = source
    .replace('database = new Sequelize', 'sequelize = new Sequelize')
    .replace('sequelize: database', 'sequelize');
  assert.deepEqual(reported(shorthand + sequelizeWrite('user.name = inputName;')), []);
});

test('looks through literal attribute spreads for unchanged ORM validation', () => {
  const sequelizeWriteBody = sequelizeWrite('user.name = inputName;');
  const sequelizeAttributes =
    'const extraAttributes = { other: { type: DataTypes.INTEGER, validate: { minimum: 0 } } }; User.init({ ...extraAttributes, ';
  assert.deepEqual(reported(sequelizeHeader.replace('User.init({', sequelizeAttributes) + sequelizeWriteBody), []);
  const mongooseWriteBody = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  const mongoose = mongooseHeader
    .replace('const Account', 'const extraPaths = { rating: { type: Number, min: 0 } }; const Account')
    .replace(
      '{ name: String, logins: Number, tags: [String] }',
      '{ ...extraPaths, name: String, logins: Number, tags: [String] }',
    );
  assert.deepEqual(reported(mongoose + mongooseWriteBody), []);
});

test('keeps runtime Sequelize defaults on the owning instance', () => {
  const owner = sequelizeHeader
    .replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize }')
    .replace('class User', 'const database = new Sequelize();\nclass User')
    .replace('User.init(', 'database.options.define.version = true;\nUser.init(')
    .replace('timestamps: false', 'timestamps: false, sequelize: database');
  assert.deepEqual(reported(owner + sequelizeWrite('user.name = inputName;')), []);
  const other = owner.replace('database.options.define.version', 'new Sequelize().options.define.version');
  assert.equal(reported(other + sequelizeWrite('user.name = inputName;')).length, 1);
});

test('keeps inherited Sequelize selector methods and emitted class fields out of direct advice', () => {
  const finder = sequelizeHeader.replace(
    'declare id: number;',
    'declare id: number; static async findOne() { return null; }',
  );
  const field = sequelizeHeader.replace('declare name: string;', 'name = String();');
  assert.deepEqual(reported(finder + sequelizeWrite('user.name = inputName;')), []);
  assert.deepEqual(reported(field + sequelizeWrite('user.name = inputName;')), []);
});

test('keeps external Sequelize owner mutations out and follows a used setup import', () => {
  const ownerImport = "import { database } from './database.js';\n";
  const owner = sequelizeHeader.replace('timestamps: false', 'timestamps: false, sequelize: database');
  const database = "import { Sequelize } from 'sequelize'; export const database = new Sequelize();";
  assert.deepEqual(
    reported(ownerImport + owner + sequelizeWrite('user.name = inputName;'), {
      'database.ts': database + 'database.options.define.version = true;',
    }),
    [],
  );
  const model = "import { Model } from 'sequelize'; export class User extends Model { declare name: string; }";
  const setup =
    "import { User } from './user.js'; import { DataTypes } from 'sequelize'; User.init({ id: { type: DataTypes.INTEGER, primaryKey: true }, name: DataTypes.STRING }, { timestamps: false }); export const setup = true;";
  const body =
    "import { setup } from './setup.js'; import { User } from './user.js'; void setup;\n" +
    sequelizeWrite('user.name = inputName;');
  assert.equal(reported(body, { 'user.ts': model, 'setup.ts': setup }).length, 1);
});

test('keeps defineProperties overrides out of ORM save advice', () => {
  const write = sequelizeWrite('user.name = inputName;');
  assert.deepEqual(
    reported(sequelizeHeader + 'Object.defineProperties(User.prototype, { save: { value() {} } });' + write),
    [],
  );
  assert.deepEqual(
    reported(sequelizeHeader + 'Object.defineProperties(User, { update: { value() {} } });' + write),
    [],
  );
  assert.equal(reported(sequelizeHeader + 'Object.defineProperties(User, { label: { value: 1 } });' + write).length, 1);
});

test('reads a single-use local attribute definition without trusting a later mutation', () => {
  const write = sequelizeWrite('user.name = inputName;');
  const definition = sequelizeHeader
    .replace('User.init({', 'const fields = {')
    .replace('}, { timestamps: false });', '}; User.init(fields, { timestamps: false });');
  assert.equal(reported(definition + write).length, 1);
  assert.deepEqual(
    reported(definition.replace('User.init(fields', 'fields.name = DataTypes.VIRTUAL; User.init(fields') + write),
    [],
  );
  const mongoose = mongooseHeader
    .replace('{ model }', '{ model, Schema }')
    .replace('const Account', 'const fields = { name: String }; const schema = new Schema(fields); const Account')
    .replace('{ name: String, logins: Number, tags: [String] }', 'schema');
  const modelWrite = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  assert.equal(reported(mongoose + modelWrite).length, 1);
});

test('keeps owner escapes, transitive setup changes, and reassigned owners out of save advice', () => {
  const directOwner = sequelizeHeader
    .replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize }')
    .replace('class User', 'const database = new Sequelize();\nclass User')
    .replace('timestamps: false', 'timestamps: false, sequelize: database');
  const write = sequelizeWrite('user.name = inputName;');
  const helper = directOwner.replace(
    'User.init(',
    'declare function configure(db: object): void; configure(database); User.init(',
  );
  assert.deepEqual(reported(helper + write), []);
  const mutable = directOwner
    .replace('const database = new Sequelize();', 'let sequelize = new Sequelize();')
    .replace('User.init(', 'sequelize = new Sequelize({ define: { version: true } }); User.init(')
    .replace('sequelize: database', 'sequelize');
  assert.deepEqual(reported(mutable + write), []);
  const ownerImport = "import { database } from './database.js'; import './startup.js';\n";
  const owner = sequelizeHeader.replace('timestamps: false', 'timestamps: false, sequelize: database');
  assert.deepEqual(
    reported(ownerImport + owner + write, {
      'database.ts': "import { Sequelize } from 'sequelize'; export const database = new Sequelize();",
      'startup.ts': "import './configure.js';",
      'configure.ts': "import { database } from './database.js'; database.options.define.version = true;",
    }),
    [],
  );
});

test('keeps Mongoose document identity when the loaded id is assigned', () => {
  const header = mongooseHeader
    .replace('interface Account {', 'interface Account { _id: string;')
    .replace('{ name: String,', '{ _id: String, name: String,');
  const findings = reported(
    header +
      [
        'async function move(name: string, selectedId: string) {',
        '  const account = await Account.findOne({ name });',
        '  if (!account) return;',
        '  account._id = selectedId;',
        '  account.name = name;',
        '  await account.save();',
        '}',
      ].join('\n'),
  );
  assert.deepEqual(findings, []);
});

test('keeps base model discriminator behavior out of direct advice', () => {
  const write = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  const discriminator =
    "Account.discriminator('Special', { name: { type: String, set(value: string) { return value.trim(); } } });";
  assert.deepEqual(reported(mongooseHeader + discriminator + write), []);
  assert.equal(
    reported(
      sequelizeHeader + sequelizeWrite('user.name = inputName;', { load: 'User.findByPk(id)', guard: 'user === null' }),
    ).length,
    1,
  );
});

test('recognizes a namespaced Schema and preserves model-specific discriminator behavior', () => {
  const findings = reported(
    [
      "import * as mongoose from 'mongoose';",
      'interface Account { name: string }',
      'const schema = new mongoose.Schema({ name: String });',
      "const Plain = mongoose.model<Account>('Plain', schema);",
      "const Account = mongoose.model<Account>('Account', new mongoose.Schema({ name: String }));",
      "Account.discriminator('Special', { name: String });",
      'async function savePlain(id: string, name: string) {',
      '  const account = await Plain.findById(id);',
      '  if (!account) return;',
      '  account.name = name;',
      '  await account.save();',
      '}',
      'async function saveAccount(id: string, name: string) {',
      '  const account = await Account.findById(id);',
      '  if (!account) return;',
      '  account.name = name;',
      '  await account.save();',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /Plain\.updateOne/);
});

test('preserves bound global Sequelize hook registration', () => {
  const owner = sequelizeHeader.replace(
    "import { Model, DataTypes } from 'sequelize';",
    "import { Model, DataTypes, Sequelize } from 'sequelize';",
  );
  const code =
    owner +
    '\nconst database = new Sequelize();\n' +
    'declare const kind: string;\nconst install = database.addHook.bind(database); install(kind, () => undefined);\n' +
    sequelizeWrite('user.name = inputName;');
  assert.deepEqual(reported(code), []);
  assert.deepEqual(
    reported(code.replace('const install = database.addHook.bind(database); install', "database['addHook']")),
    [],
  );
});

test('preserves custom overrides through immutable prototype aliases', () => {
  const setup =
    'const prototype = User.prototype; const methods = prototype; methods.save = async function () { return this; };';
  assert.deepEqual(reported(sequelizeHeader + setup + sequelizeWrite('user.name = inputName;')), []);
});

test('preserves custom methods from runtime prototype changes', () => {
  const write = sequelizeWrite('user.name = inputName;');
  for (const global of ['Object', 'Reflect']) {
    const setup = global + '.setPrototypeOf(User.prototype, { save() {} });';
    assert.deepEqual(reported(sequelizeHeader + setup + write), []);
  }
});

test('keeps reflective Sequelize defaults and changed spread fields out of advice', () => {
  const write = sequelizeWrite('user.name = inputName;');
  const owner = sequelizeHeader
    .replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize }')
    .replace('class User', 'const database = new Sequelize();\nclass User')
    .replace('timestamps: false', 'timestamps: false, sequelize: database');
  for (const setup of [
    'Object.assign(database.options.define, { version: true });',
    "Reflect.set(database.options.define, 'version', true);",
    'const defaults = database.options.define; const modelDefaults = defaults; modelDefaults.version = true;',
  ])
    assert.deepEqual(reported(owner.replace('User.init(', setup + ' User.init(') + write), []);
  const changed = sequelizeHeader.replace(
    'User.init({',
    'const attributes: any = { other: { type: DataTypes.INTEGER } }; attributes.other.validate = { min: 0 }; User.init({ ...attributes,',
  );
  assert.deepEqual(reported(changed + write), []);
});

test('preserves validation when a non-null Sequelize attribute receives an optional value', () => {
  const header = sequelizeHeader.replace(
    'name: DataTypes.STRING',
    'name: { type: DataTypes.STRING, allowNull: false }',
  );
  const write = sequelizeWrite('user.name = inputName;').replace('inputName: string', 'inputName: string | undefined');
  assert.deepEqual(reported(header + write), []);
});

test('covers invoked global Mongoose plugin methods', () => {
  const header = mongooseHeader.replace('{ model }', '{ model, plugin }');
  const write = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  for (const registration of [
    'plugin.call(undefined, () => {});',
    'const configure = plugin; configure.apply(undefined, [() => {}]);',
  ])
    assert.deepEqual(reported(header + registration + write), []);
});

test('distinguishes a Mongoose alias from its declared stored path', () => {
  const header = mongooseHeader
    .replace('name: string;', 'name: string; displayName: string;')
    .replace('name: String', 'name: { type: String, alias: "displayName" }');
  const write = `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`;
  assert.equal(reported(header + write).length, 1);
  assert.deepEqual(reported(header + write.replace('account.name', 'account.displayName')), []);
});

test('retains finder transactions and context-sensitive Mongoose setters', () => {
  const transaction = 'declare const transaction: object;\n';
  assert.deepEqual(
    reported(
      transaction +
        sequelizeHeader +
        sequelizeWrite('user.name = inputName;', {
          load: 'User.findByPk(id, { transaction, lock: true })',
          guard: '!user',
        }),
    ),
    [],
  );
  const mongoose = mongooseHeader.replace(
    'name: String',
    'name: { type: String, set(value: string) { return this.logins ? value.trim() : value; } }',
  );
  assert.deepEqual(
    reported(
      mongoose +
        `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`,
    ),
    [],
  );
});

test('retains save behavior when a configuration call receives a literal wrapper', () => {
  const owner = sequelizeHeader
    .replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize }')
    .replace('class User', 'const database = new Sequelize();\nclass User')
    .replace(
      'User.init(',
      'declare function configure(options: object): void;\nconfigure({ db: database });\nUser.init(',
    )
    .replace('timestamps: false', 'timestamps: false, sequelize: database');
  assert.deepEqual(reported(owner + sequelizeWrite('user.name = inputName;')), []);
  const setup = owner.replace(
    'declare function configure(options: object): void;\nconfigure({ db: database });',
    'function configure() { database.options.define.version = true; }\nconfigure();',
  );
  assert.deepEqual(reported(setup + sequelizeWrite('user.name = inputName;')), []);
  const mongoose = mongooseHeader
    .replace('{ model }', '{ model, Schema }')
    .replace(
      "const Account = model<Account>('Account', { name: String, logins: Number, tags: [String] });",
      "const schema = new Schema({ name: String, logins: Number, tags: [String] });\ndeclare function configure(options: object): void;\nconfigure({ schema });\nconst Account = model<Account>('Account', schema);",
    );
  assert.deepEqual(
    reported(
      mongoose +
        `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`,
    ),
    [],
  );
});

test('keeps application Mongoose factories and runtime Sequelize model options out of bulk-write advice', () => {
  const mongoose = mongooseHeader.replace(
    'const Account = model<Account>',
    'function configureAccount(name: string, fields: object) { return model<Account>(name, fields); }\nconst Account = configureAccount',
  );
  assert.deepEqual(
    reported(
      mongoose +
        `
export async function rename(id: string, name: string) {
  const account = await Account.findById(id);
  if (!account) return;
  account.name = name;
  await account.save();
}`,
    ),
    [],
  );
  assert.deepEqual(
    reported(sequelizeHeader + 'User.options.version = true;\n' + sequelizeWrite('user.name = inputName;')),
    [],
  );
});

test('excludes Sequelize primary-key edits, model-level accessors, and reflective option writes', () => {
  const nonNullPk = sequelizeHeader.replace(
    'id: { type: DataTypes.INTEGER, primaryKey: true }',
    'id: { type: DataTypes.INTEGER, primaryKey: true, allowNull: false }',
  );
  assert.deepEqual(reported(nonNullPk + sequelizeWrite('user.id++;')), []);
  assert.deepEqual(reported(nonNullPk + sequelizeWrite('user.id = 8;')), []);
  assert.equal(reported(nonNullPk + sequelizeWrite('user.logins++;')).length, 1);

  for (const accessorOption of ['getterMethods', 'setterMethods']) {
    const withModelAccessor = sequelizeHeader.replace(
      '{ timestamps: false }',
      `{ timestamps: false, ${accessorOption}: { logins() { return 0; } } }`,
    );
    assert.deepEqual(reported(withModelAccessor + sequelizeWrite('user.logins++;')), []);

    const withConnectionDefault = sequelizeHeader
      .replace('{ Model, DataTypes }', '{ Model, DataTypes, Sequelize }')
      .replace(
        'class User',
        `const database = new Sequelize({ define: { ${accessorOption}: { logins() { return 0; } } } });\nclass User`,
      )
      .replace('{ timestamps: false }', '{ timestamps: false, sequelize: database }');
    assert.deepEqual(reported(withConnectionDefault + sequelizeWrite('user.logins++;')), []);
  }

  assert.deepEqual(
    reported(
      sequelizeHeader +
        'Object.assign((User as { options: object }).options, { validate: { check() {} } });\n' +
        sequelizeWrite('user.name = inputName;'),
    ),
    [],
  );
  assert.deepEqual(
    reported(
      sequelizeHeader +
        "Reflect.set((User as { options: object }).options, 'version', true);\n" +
        sequelizeWrite('user.name = inputName;'),
    ),
    [],
  );
  assert.deepEqual(
    reported(
      sequelizeHeader + "Object.assign(User, { customLabel: 'x' });\n" + sequelizeWrite('user.name = inputName;'),
    ).length,
    1,
  );
});

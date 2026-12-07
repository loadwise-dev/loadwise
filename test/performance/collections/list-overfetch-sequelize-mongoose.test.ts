import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { mongoose, sequelize } from '../fixtures/schema/orm-stubs.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'list-query-overfetch';
const wideDataTypes = 'JSON: unknown; JSONB: unknown; BLOB: unknown; TEXT: unknown & ((length: string) => unknown);';
const sequelizeStubs = Object.fromEntries(
  Object.entries(sequelize).map(([path, text]) => [path, text.replaceAll(/(DataTypes?: \{)/g, `$1 ${wideDataTypes}`)]),
);
const sequelizeModels = `import { Model, DataTypes, Sequelize } from 'sequelize';
import { Table, Column, DataType } from 'sequelize-typescript';
declare const sequelize: Sequelize;
class Article extends Model {}
Article.init({ title: DataTypes.STRING, body: DataTypes.TEXT('long'), meta: { type: DataTypes.JSONB } }, {});
const Tag = sequelize.define('Tag', { name: DataTypes.STRING });
const File = sequelize.define('File', { name: DataTypes.STRING, content: DataTypes.BLOB });
@Table class Note extends Model { @Column(DataType.JSON) payload!: object; @Column title!: string; }
`;
const mongooseModels = `import mongoose, { Schema, model } from 'mongoose';
const commentSchema = new Schema({ text: String });
const Post = model('Post', new Schema({ title: String, cover: Buffer, extra: Schema.Types.Mixed }));
const threadSchema = new Schema({ title: String, comments: [commentSchema], meta: { labels: Map } });
const Thread = mongoose.model('Thread', threadSchema);
const Tag = model('Tag', new Schema({ name: String, aliases: [String], owner: { type: Schema.Types.ObjectId } }));
`;

function findings(source: string, files: Record<string, string>): Finding[] {
  return lint(source, files).filter((finding) => finding.ruleId === RULE_ID);
}

const sequelizeFindings = (body: string) => findings(sequelizeModels + body, sequelizeStubs);
const mongooseFindings = (body: string) => findings(mongooseModels + body, mongoose);

test('Sequelize: reports findAll and findAndCountAll without attributes on JSON, BLOB and TEXT columns', () => {
  const found = sequelizeFindings(`export const a = () => Article.findAll({ where: { title: 'x' } });
export const b = () => File.findAndCountAll();
export const c = () => Note.findAll({ limit: 500 });`);
  assert.equal(found.length, 3);
  assert.match(found[0].message, /findAll\(\) .*body \(text\), meta \(jsonb\).*`attributes`/);
  assert.match(found[1].message, /findAndCountAll\(\) .*content \(blob\)/);
  assert.match(found[2].message, /payload \(json\)/);
});

test('Sequelize: an exclude list that keeps a large column reports only the kept ones', () => {
  const [finding, ...rest] = sequelizeFindings(
    "export const a = () => Article.findAll({ attributes: { exclude: ['body'] } });",
  );
  assert.equal(rest.length, 0);
  assert.match(finding.message, /\(meta \(jsonb\)\)/);
});

test('Sequelize: stays silent with attributes, small or unknown limits, narrow or unknown models and non-literal options', () => {
  assert.deepEqual(
    sequelizeFindings(`declare const options: object;
declare const pageSize: number;
declare const Unknown: typeof Model;
export const a = () => Article.findAll({ attributes: ['id', 'title'] });
export const b = () => Article.findAll({ attributes: { exclude: ['body', 'meta'] } });
export const c = () => Article.findAll({ limit: 20 });
export const d = () => Article.findAll({ limit: pageSize });
export const e = () => Tag.findAll();
export const f = () => Unknown.findAll();
export const g = () => Article.findAll(options);
export const h = () => Article.findAll({ ...options });
export const i = () => Article.findOne();`),
    [],
  );
});

test('Mongoose: reports awaited find without a projection on Buffer, Mixed, Map and subdocument-array fields', () => {
  const found = mongooseFindings(`export async function a() { return await Post.find({ title: 'x' }).lean(); }
export async function b() { return await Thread.find().sort({ title: 1 }).limit(500); }
export async function c() { return await Post.find({}, null).exec(); }`);
  assert.equal(found.length, 3);
  assert.match(found[0].message, /cover \(Buffer\), extra \(Mixed\).*`\.select\(\)`/);
  assert.match(found[1].message, /comments \(subdocument array\), meta\.labels \(Map\)/);
});

test('Mongoose: reports limit(0), an empty projection, inline schema arrays, registered-model fallbacks and neutral modifiers', () => {
  const found = mongooseFindings(`declare const models: Record<string, typeof Post>;
const Album = models.Album || model('Album', new Schema({ title: String, photos: [new Schema({ url: String })] }));
export async function a() { return await Post.find().limit(0); }
export async function b() { return await Post.find({}, {}); }
export async function c() { return await Album.find(); }
export async function d() { return await Post.find().hint({ title: 1 }).maxTimeMS(500); }`);
  assert.equal(found.length, 4);
  assert.match(found[2].message, /photos \(subdocument array\)/);
});

test('Mongoose: stays silent with select, a projection, a small or unknown limit, narrow or unknown models and stored queries', () => {
  assert.deepEqual(
    mongooseFindings(`declare const Unknown: typeof Post;
declare const projection: object;
declare const pageSize: number;
export async function quiet() {
  await Post.find().select('title');
  await Post.find({}, { title: 1 });
  await Post.find({}, projection);
  await Post.find({}, null, { limit: 5 });
  await Post.find().limit(20);
  await Post.find().limit(pageSize);
  await Tag.find();
  await Unknown.find();
  const query = Post.find();
  return query.select('title');
}`),
    [],
  );
});

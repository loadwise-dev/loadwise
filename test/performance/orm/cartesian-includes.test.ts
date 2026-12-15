import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'orm-cartesian-include';
const files = {
  'node_modules/typeorm/index.d.ts': `export declare class SelectQueryBuilder<T> {
      leftJoinAndSelect(property: string, alias: string): this;
      innerJoinAndSelect(property: string, alias: string): this;
      leftJoin(property: string, alias: string): this;
      where(condition: string): this;
      getMany(): Promise<T[]>;
    }
    export declare class Repository<T> {
      createQueryBuilder(alias: string): SelectQueryBuilder<T>;
      find(options?: object): Promise<T[]>;
      findOne(options: object): Promise<T | null>;
    }`,
  'node_modules/sequelize/index.d.ts': `export declare abstract class Model {
      static findAll(options?: object): Promise<Model[]>;
      static hasMany(target: unknown, options?: object): void;
    }`,
};
const header = `import { Repository } from 'typeorm';
import { Model } from 'sequelize';
class Comment { id!: number; }
class Tag { id!: number; }
class Profile { id!: number; }
class Post { id!: number; comments!: Comment[]; }
class User { id!: number; posts!: Post[]; tags!: Tag[]; profile!: Profile; }
declare const users: Repository<User>;
class Author extends Model { posts!: Post[]; tags!: Tag[]; profile!: Profile; }
`;

function findings(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('reports the second collection join of a TypeORM query builder', () => {
  const found = findings(`export const run = () => users.createQueryBuilder('user')
    .leftJoinAndSelect('user.posts', 'post')
    .leftJoinAndSelect('user.tags', 'tag')
    .getMany();`);
  assert.equal(found.length, 1);
  assert.equal(found[0].contextualReason, undefined);
  assert.match(found[0].message, /own query/);
});

test('reports a collection nested under a collection join', () => {
  assert.equal(
    findings(`export const run = () => users.createQueryBuilder('user')
      .leftJoinAndSelect('user.posts', 'post')
      .innerJoinAndSelect('post.comments', 'comment').getMany();`).length,
    1,
  );
});

test('accepts one collection plus to-one joins and non-selecting joins', () => {
  assert.deepEqual(
    findings(`export const run = () => users.createQueryBuilder('user')
      .leftJoinAndSelect('user.posts', 'post')
      .leftJoinAndSelect('user.profile', 'profile')
      .leftJoin('user.tags', 'tag').getMany();`),
    [],
  );
});

test('reports find relations with two collections as array and object', () => {
  assert.equal(
    findings(`export const a = () => users.find({ relations: ['posts', 'tags'] });
    export const b = () => users.find({ relations: { posts: { comments: true } } });
    export const c = () => users.find({ relations: { posts: true, tags: true } });`).length,
    3,
  );
});

test('TypeORM disabled relation flags add no collection joins', () => {
  assert.deepEqual(
    findings(`export const a = () => users.find({ relations: { posts: true, tags: false } });
    export const c = () => users.find({ relations: { posts: null, tags: true } });
    export const d = () => users.find({ relations: { posts: undefined, tags: true } });
    export const b = () => users.find({ relations: { posts: { comments: (false as const) } } });`),
    [],
  );
});

test('TypeORM handles relation path segments that also exist on Object.prototype', () => {
  assert.equal(
    findings(`class Article { toString!: Post[]; tags!: Tag[]; }
    declare const articles: Repository<Article>;
    export const run = () => articles.find({ relations: ['toString', 'tags'] });`).length,
    1,
  );
});

test('accepts the query load strategy, one collection and unrelated find options', () => {
  assert.deepEqual(
    findings(`export const a = () => users.find({ relations: ['posts', 'tags'], relationLoadStrategy: 'query' });
    export const b = () => users.find({ relations: ['posts', 'profile'] });
    export const c = () => users.find({ where: { id: 1 } });`),
    [],
  );
});

test('counts an included collection only when its child rows can multiply other joins', () => {
  const source = `import { Repository, PrimaryColumn, Column, Index } from 'typeorm';
    class Member { @Column({ unique: true }) id!: number; city!: string; }
    class LocalFake { @PrimaryColumn() id!: number; @PrimaryColumn() group!: number; }
    class Tag { id!: number; }
    class Group { members!: Member[]; local!: LocalFake[]; tags!: Tag[]; }
    declare const groups: Repository<Group>;
    export const one = () => groups.findOne({
      where: { members: { id: 7 } }, relations: ['members', 'tags'],
    });
    export const city = () => groups.findOne({
      where: { members: { city: 'Cairo' } }, relations: ['members', 'tags'],
    });
    export const multiple = () => groups.findOne({
      where: [{ members: { id: 7 } }, { members: { id: 8 } }], relations: ['members', 'tags'],
    });
    export const composite = () => groups.findOne({
      where: { local: { id: 7 } }, relations: ['local', 'tags'],
    });
    declare const extraFilters: object;
    export const spread = () => groups.findOne({
      where: { members: { id: 7, ...extraFilters } }, relations: ['members', 'tags'],
    });
    const LocalColumn = (options: object): PropertyDecorator => () => {};
    class LocalMember { @LocalColumn({ unique: true }) id!: number; }
    class LocalGroup { members!: LocalMember[]; tags!: Tag[]; }
    declare const lookalikes: Repository<LocalGroup>;
    export const local = () => lookalikes.findOne({
      where: { members: { id: 7 } }, relations: ['members', 'tags'],
    });
    @Index(['id'], { unique: true, where: '"archived" = false' })
    class PartialMember { id!: number; }
    class PartialGroup { members!: PartialMember[]; tags!: Tag[]; }
    declare const partial: Repository<PartialGroup>;
    export const archived = () => partial.findOne({
      where: { members: { id: 7 } }, relations: ['members', 'tags'],
    });
    declare const column: string;
    export const computedQuiet = () => groups.findOne({
      where: { [column]: true, members: { id: 7 } }, relations: ['members', 'tags'],
    });
    export const computedUnbounded = () => groups.findOne({
      where: { [column]: true, members: { city: 'Cairo' } }, relations: ['members', 'tags'],
    });`;
  const packages = {
    'node_modules/typeorm/index.d.ts':
      files['node_modules/typeorm/index.d.ts'] +
      '\nexport declare const PrimaryColumn: () => PropertyDecorator, Column: (options: object) => PropertyDecorator, Index: (fields: string[], options: object) => ClassDecorator;',
  };
  const actual = lint(source, packages).filter((finding: Finding) => finding.ruleId === RULE_ID);
  assert.deepEqual(
    actual.map((finding: Finding) => [finding.line, finding.contextualReason]),
    [
      [10, undefined],
      [13, undefined],
      [16, undefined],
      [20, undefined],
      [27, undefined],
      [34, undefined],
      [41, undefined],
    ],
  );
});

test('reports Sequelize includes of two collection associations', () => {
  assert.equal(
    findings(`export const run = () => Author.findAll({ include: [{ model: Post }, { model: Tag }] });`).length,
    1,
  );
});

test('Sequelize joins used only as root filters keep a contextual warning without separate loading advice', () => {
  const [filtered, projected, unrelated, nested] = findings(`
    declare const Op: { or: symbol };
    export const a = () => Author.findAll({
      where: { [Op.or]: [{ '$posts.id$': 1 }, { '$tags.id$': 2 }] },
      include: [{ association: 'posts', attributes: [] }, { association: 'tags', attributes: [] }],
    });
    export const b = () => Author.findAll({
      where: { '$posts.id$': 1, '$tags.id$': 2 },
      include: [{ association: 'posts', attributes: [] }, { association: 'tags', attributes: ['id'] }],
    });
    export const c = () => Author.findAll({
      where: { '$posts.id$': 1, '$other.id$': 2 },
      include: [{ association: 'posts', attributes: [] }, { association: 'tags', attributes: [] }],
    });
    export const d = () => Author.findAll({
      where: { '$posts.id$': 1, '$tags.id$': 2 },
      include: [
        { association: 'posts', attributes: [], include: [{ association: 'comments', attributes: ['id'] }] },
        { association: 'tags', attributes: [] },
      ],
    });
  `);
  assert.ok(filtered.contextualReason);
  assert.doesNotMatch(filtered.message, /separate: true/);
  assert.equal(projected.contextualReason, undefined);
  assert.equal(unrelated.contextualReason, undefined);
  assert.equal(nested.contextualReason, undefined);
});

test('Sequelize filter-only joins stay actionable when query or include properties may be overridden', () => {
  const results = findings(`
    const projected = { attributes: ['id'] };
    declare const options: object;
    declare const field: string;
    Author.findAll({
      where: { '$posts.id$': 1, '$tags.id$': 2 },
      include: [{ association: 'posts', attributes: [], ...projected }, { association: 'tags', attributes: [] }],
    });
    Author.findAll({
      where: { '$posts.id$': 1, '$tags.id$': 2 },
      include: [{ association: 'posts', attributes: [] }, { association: 'tags', attributes: [] }],
      ...options,
    });
    Author.findAll({
      where: { '$posts.id$': 1, '$tags.id$': 2 },
      include: [
        { association: 'posts', attributes: [], include: [{ association: 'comments', attributes: [], ...projected }] },
        { association: 'tags', attributes: [] },
      ],
    });
    Author.findAll({
      where: { '$posts.id$': 1, '$tags.id$': 2 },
      include: [{ association: 'posts', attributes: [], [field]: 'other' }, { association: 'tags', attributes: [] }],
    });
  `);
  assert.equal(results.length, 4);
  for (const result of results) assert.equal(result.contextualReason, undefined);
});

test('accepts separate includes, a single collection and to-one includes', () => {
  assert.deepEqual(
    findings(`export const a = () => Author.findAll({ include: [{ model: Post, separate: true }, { model: Tag }] });
    export const b = () => Author.findAll({ include: [Post, Profile] });
    export const c = () => Author.findAll({ include: [{ model: Post, separate: true }, { model: Tag, separate: true }] });`),
    [],
  );
});

test('ignores query builders and finds of other libraries', () => {
  assert.deepEqual(
    findings(`declare const other: { createQueryBuilder(alias: string): { leftJoinAndSelect(p: string, a: string): any } };
    declare const store: { find(options: object): void };
    export const run = () => {
      other.createQueryBuilder('user').leftJoinAndSelect('user.posts', 'p').leftJoinAndSelect('user.tags', 't');
      store.find({ relations: ['posts', 'tags'] });
    };`),
    [],
  );
});

import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'orm-cartesian-include';
const files = {
  'node_modules/@mikro-orm/core/index.d.ts': `export declare class Collection<T extends object> { getItems(): T[]; }
    export declare enum LoadStrategy { SELECT_IN = 'select-in', JOINED = 'joined', BALANCED = 'balanced' }
    export declare function OneToMany(entity: () => unknown, mappedBy?: unknown, options?: object): PropertyDecorator;
    export declare function OneToMany(options: object): PropertyDecorator;
    export declare function ManyToMany(entity: () => unknown, mappedBy?: unknown, options?: object): PropertyDecorator;
    export declare function ManyToOne(entity: () => unknown, options?: object): PropertyDecorator;
    export declare class EntityRepository<T extends object> {
      find(where: object, options?: object): Promise<T[]>;
    }
    export declare class EntityManager {
      find<T extends object>(entity: new () => T, where: object, options?: object): Promise<T[]>;
      findOne<T extends object>(entity: new () => T, where: object, options?: object): Promise<T | null>;
      findAll<T extends object>(entity: new () => T, options?: object): Promise<T[]>;
    }`,
  'node_modules/@mikro-orm/mongodb/index.d.ts': `import { EntityManager } from '@mikro-orm/core';
    export declare class MongoEntityManager extends EntityManager { mongoDriver: true }`,
  'node_modules/objection/index.d.ts': `export declare class QueryBuilder<M> {
      withGraphJoined(expression: unknown): this;
      withGraphFetched(expression: unknown): this;
      clearWithGraph(): this;
      where(column: string, value: unknown): this;
    }
    export interface RelationType {}
    export declare class Model {
      static query<M>(this: new () => M): QueryBuilder<M>;
      static HasManyRelation: RelationType;
      static ManyToManyRelation: RelationType;
      static BelongsToOneRelation: RelationType;
    }`,
};
const header = `import { Collection, EntityManager, EntityRepository, LoadStrategy, ManyToMany, ManyToOne, OneToMany } from '@mikro-orm/core';
import { Model } from 'objection';
class Comment { id!: number; }
class Tag { id!: number; }
class Team { id!: number; }
class Post {
  @OneToMany(() => Comment, 'post') comments = new Collection<Comment>(this);
  @ManyToMany(() => Tag) tags = new Collection<Tag>(this);
}
class User {
  @OneToMany(() => Post, 'author') posts = new Collection<Post>(this);
  @ManyToMany(() => Tag) tags = new Collection<Tag>(this);
  @ManyToOne(() => Team) team!: Team;
  @OneToMany({ entity: () => Comment, mappedBy: 'author', strategy: 'select-in' }) comments = new Collection<Comment>(this);
}
declare const em: EntityManager;
declare const users: EntityRepository<User>;

class Animal extends Model {}
class Movie extends Model {}
class Person extends Model {
  static relationMappings = {
    pets: { relation: Model.HasManyRelation, modelClass: Animal, join: { from: 'persons.id', to: 'animals.ownerId' } },
    movies: { relation: Model.ManyToManyRelation, modelClass: Movie, join: { from: 'persons.id', to: 'movies.id' } },
    children: { relation: Model.HasManyRelation, modelClass: () => Person, join: { from: 'persons.id', to: 'persons.parentId' } },
    parent: { relation: Model.BelongsToOneRelation, modelClass: Person, join: { from: 'persons.parentId', to: 'persons.id' } },
  };
}
`;

function findings(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('reports MikroORM populate of two sibling collections under the joined strategy', () => {
  const found = findings(`
export const byString = () => em.find(User, {}, { populate: ['posts', 'tags'], strategy: 'joined' });
export const byEnum = () => users.find({}, { populate: ['posts', 'tags'], strategy: LoadStrategy.JOINED });
export const nestedSiblings = () => em.findAll(User, { populate: ['posts.comments', 'posts.tags'], strategy: 'joined' });`);
  assert.equal(found.length, 3);
  assert.match(found[0].message, /select-in/);
});

test('MikroORM default, select-in, single, chained and strategy-overridden populates stay quiet', () => {
  assert.deepEqual(
    findings(`
export const defaultStrategy = () => em.find(User, {}, { populate: ['posts', 'tags'] });
export const selectIn = () => em.find(User, {}, { populate: ['posts', 'tags'], strategy: 'select-in' });
export const oneCollection = () => em.findOne(User, { id: 1 }, { populate: ['posts', 'team'], strategy: 'joined' });
export const nestedChain = () => em.find(User, {}, { populate: ['posts.comments'], strategy: 'joined' });
export const ownStrategy = () => em.find(User, {}, { populate: ['posts', 'comments'], strategy: 'joined' });`),
    [],
  );
});

test('reports Objection withGraphJoined over two sibling collections', () => {
  const found = findings(`
export const listed = () => Person.query().withGraphJoined('[pets, movies]');
export const nested = () => Person.query().where('id', 1).withGraphJoined('children.[pets, movies]');
export const objectForm = () => Person.query().withGraphJoined({ pets: true, children: { movies: true } });`);
  assert.equal(found.length, 3);
  assert.match(found[0].message, /withGraphFetched/);
});

test('Objection withGraphFetched, single collections and to-one relations stay quiet', () => {
  assert.deepEqual(
    findings(`
export const fetched = () => Person.query().withGraphFetched('[pets, movies]');
export const chain = () => Person.query().withGraphJoined('children.pets');
export const toOne = () => Person.query().withGraphJoined('[pets, parent]');
export const recursive = () => Person.query().withGraphJoined('[pets, children.^]');
export const unknown = () => Person.query().withGraphJoined('[pets, friends]');`),
    [],
  );
});

test('spread strategies, unsafe relation names and branching relationMappings getters stay quiet', () => {
  assert.deepEqual(
    findings(`
declare const override: object;
export const spread = () => em.find(User, {}, { populate: ['posts', 'tags'], strategy: 'joined', ...override });
export const unsafeMikro = () => em.find(User, {}, { populate: ['__proto__.__proto__', 'posts'], strategy: 'joined' });
export const unsafeObjection = () => Person.query().withGraphJoined('__proto__.__proto__');
export const unsafeObject = () => Person.query().withGraphJoined({ __proto__: { __proto__: true } });
declare const legacy: boolean;
class Owner extends Model {
  static get relationMappings() {
    if (legacy) return { pets: { relation: Model.BelongsToOneRelation, modelClass: Animal } };
    return {
      pets: { relation: Model.HasManyRelation, modelClass: Animal },
      movies: { relation: Model.ManyToManyRelation, modelClass: Movie },
    };
  }
}
export const branching = () => Owner.query().withGraphJoined('[pets, movies]');`),
    [],
  );
});

test('an unconditional relationMappings getter is read', () => {
  const found = findings(`
class Keeper extends Model {
  static get relationMappings() {
    return {
      pets: { relation: Model.HasManyRelation, modelClass: Animal },
      movies: { relation: Model.ManyToManyRelation, modelClass: Movie },
    };
  }
}
export const joined = () => Keeper.query().withGraphJoined('[pets, movies]');`);
  assert.equal(found.length, 1);
});

test('over-limit relation expressions stay quiet', () => {
  const nestedPath = `${'children.'.repeat(32)}pets`;
  const nestedObject = `${'{ children: '.repeat(32)}{ pets: true }${' }'.repeat(32)}`;
  assert.deepEqual(
    findings(`
export const dotted = () => Person.query().withGraphJoined('[pets, movies, ${nestedPath}]');
export const object = () => Person.query().withGraphJoined({ pets: true, movies: true, children: ${nestedObject} });
export const populate = () => em.find(User, {}, { populate: ['posts', 'tags', '${nestedPath}'], strategy: 'joined' });`),
    [],
  );
});

test('ignores a strategy member named JOINED outside MikroORM', () => {
  assert.deepEqual(
    findings(`
const LocalStrategy = { JOINED: 'select-in' };
export const local = () => em.find(User, {}, { populate: ['posts', 'tags'], strategy: LocalStrategy.JOINED });
`),
    [],
  );
});

test('applies the same depth limit to nested MikroORM populate objects', () => {
  const deeperThanSupported = '{ branch: '.repeat(32) + 'true' + ' }'.repeat(32);
  assert.deepEqual(
    findings(`
export const reportable = () => em.find(User, {}, { populate: { posts: true, tags: true }, strategy: 'joined' });
export const beyond = () => em.find(User, {}, { populate: { posts: true, tags: true, extra: ${deeperThanSupported} }, strategy: 'joined' });
`).map((finding) => finding.line),
    [header.split('\n').length + 1],
  );
});

test('bounds the length of Objection relation text before decoration parsing', () => {
  const longGraph = '[pets,' + ' '.repeat(4096) + 'movies]';
  assert.deepEqual(
    findings(`
export const long = () => Person.query().withGraphJoined('${longGraph}');`),
    [],
  );
});

test('skips a MikroORM populate object with an overriding spread', () => {
  assert.deepEqual(
    findings(`
const options = { tags: { strategy: 'select-in' } };
export const query = () => em.find(User, {}, { populate: { posts: true, tags: true, ...options }, strategy: 'joined' });
`),
    [],
  );
});

test('MikroORM relation strategy aliases and spread overrides remain conservative', () => {
  const found = findings(`
const separate = { strategy: 'select-in' };
class Overrides {
  @OneToMany(() => Post, 'author') posts = new Collection<Post>(this);
  @OneToMany(() => Comment, 'author', separate) comments = new Collection<Comment>(this);
  @OneToMany({ entity: () => Tag, mappedBy: 'author', ...separate }) tags = new Collection<Tag>(this);
  @OneToMany({ entity: () => Tag, ...{ mappedBy: 'author' } }) known = new Collection<Tag>(this);
}
export const alias = () => em.find(Overrides, {}, { populate: ['posts', 'comments'], strategy: 'joined' });
export const spread = () => em.find(Overrides, {}, { populate: ['posts', 'tags'], strategy: 'joined' });
export const known = () => em.find(Overrides, {}, { populate: ['posts', 'known'], strategy: 'joined' });`);
  assert.equal(found.length, 1);
});

test('MikroORM resolves inherited and aliased relations and respects subclass overrides', () => {
  const found = findings(`
import { OneToMany as HasMany } from '@mikro-orm/core';
import * as orm from '@mikro-orm/core';
class Base {
  @HasMany(() => Post, 'author') posts = new Collection<Post>(this);
  @orm.ManyToMany(() => Tag) tags = new Collection<Tag>(this);
}
class Inherited extends Base {}
class Override extends Base {
  @ManyToOne(() => Tag) override tags = new Collection<Tag>(this);
}
export const inherited = () => em.find(Inherited, {}, { populate: ['posts', 'tags'], strategy: 'joined' });
export const overridden = () => em.find(Override, {}, { populate: ['posts', 'tags'], strategy: 'joined' });`);
  assert.equal(found.length, 1);
});

test('MikroORM relies on static populate paths and leaves opaque elements alone', () => {
  const found = findings(`
const tags = 'tags';
declare const unknown: string;
export const aliases = () => em.find(User, {}, { populate: ['posts', tags], strategy: 'joined' });
export const dynamic = () => em.find(User, {}, { populate: ['posts', unknown], strategy: 'joined' });
export const unsafe = () => em.find(User, {}, { populate: ['posts', 'tags', '__proto__'], strategy: 'joined' });`);
  assert.equal(found.length, 1);
});

test('MongoDB entity managers and computed strategy overrides do not imply SQL joins', () => {
  const found = findings(`
import { MongoEntityManager } from '@mikro-orm/mongodb';
declare const mongoManager: MongoEntityManager;
declare const optionName: string;
export const mongo = () => mongoManager.find(User, {}, { populate: ['posts', 'tags'], strategy: 'joined' });
export const option = () => em.find(User, {}, { populate: ['posts', 'tags'], strategy: 'joined', [optionName]: 'select-in' });`);
  assert.deepEqual(found, []);
});

test('a literal computed MikroORM strategy and Objection string constant are still analyzed', () => {
  const found = findings(`
export const known = () => em.find(User, {}, { populate: ['posts', 'tags'], ['strategy']: 'joined' });
const graph = '[pets, movies]';
export const stored = () => Person.query().withGraphJoined(graph);`);
  assert.equal(found.length, 2);
});

test('resolves aliased MikroORM options, extracted populates, effective overrides, and Objection clearWithGraph', () => {
  const found = findings(`
declare const dynamicKey: string;
const opts = { populate: ['posts', 'tags'], strategy: 'joined' };
const pop = ['posts', 'tags'];
export const aliasedOpts = () => em.find(User, {}, opts);
export const extractedPop = () => em.find(User, {}, { populate: pop, strategy: 'joined' });
export const overriddenPop = () => em.find(User, {}, { populate: ['posts', 'tags'], [dynamicKey]: ['posts'], strategy: 'joined' });
export const clearedObjection = () => Person.query().withGraphJoined('[pets, movies]').clearWithGraph();
class OverriddenMapping extends Model {
  static relationMappings = {
    pets: { relation: Model.HasManyRelation, ...{ relation: Model.BelongsToOneRelation }, modelClass: Animal },
    movies: { relation: Model.HasManyRelation, modelClass: Movie },
  };
}
export const overriddenMapping = () => OverriddenMapping.query().withGraphJoined('[pets, movies]');`);
  assert.equal(found.length, 2);
});

test('skips mutated or escaped MikroORM populate and options aliases', () => {
  const found = findings(`
declare function mutate(value: unknown): void;
const mutatedPaths: Array<'posts' | 'tags'> = ['posts', 'tags'];
mutatedPaths.pop();
export const afterPop = () => em.find(User, {}, { populate: mutatedPaths, strategy: 'joined' });

const mutatedOpts = { populate: ['posts', 'tags'], strategy: 'joined' };
mutatedOpts.populate = ['posts'];
export const afterPropWrite = () => em.find(User, {}, mutatedOpts);

const escapedPaths = ['posts', 'tags'];
mutate(escapedPaths);
export const afterEscape = () => em.find(User, {}, { populate: escapedPaths, strategy: 'joined' });

const unchangedPaths = ['posts', 'tags'];
export const unchangedCount = unchangedPaths.length;
export const unchanged = () => em.find(User, {}, { populate: unchangedPaths, strategy: 'joined' });`);
  assert.equal(found.length, 1);
});

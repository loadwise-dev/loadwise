import assert from 'node:assert/strict';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

// Minimal type declarations for each library, enough for the owner and package checks.
const rowLibraryFiles: Record<string, string> = {
  'node_modules/typeorm/index.d.ts': `export class Repository<T> {
    find(options?: object): Promise<T[]>;
    findBy(where: object): Promise<T[]>;
    count(options?: object): Promise<number>;
    countBy(where: object): Promise<number>;
    exists(options?: object): Promise<boolean>;
    existsBy(where: object): Promise<boolean>;
  }
  export declare function Entity(): ClassDecorator;
  export declare function ChildEntity(): ClassDecorator;
  export declare function Unique(fieldsOrName?: string | string[], fields?: string[]): ClassDecorator;
  export declare function Index(columns: string[], options: object): ClassDecorator;
  export declare function PrimaryGeneratedColumn(): PropertyDecorator;
  export declare function PrimaryColumn(options?: object): PropertyDecorator;
  export declare function Column(typeOrOptions?: unknown, options?: object): PropertyDecorator;
  export declare function OneToOne(target: () => unknown): PropertyDecorator;
  export declare function JoinColumn(options?: object | object[]): PropertyDecorator;
  export declare abstract class BaseEntity { save(): Promise<this> }`,
  'node_modules/sequelize/index.d.ts': `export class Model {
    static findAll<M extends Model>(this: new () => M, options?: object): Promise<M[]>;
    static count(options?: object): Promise<number>;
    static init(attributes: object, options: object): void;
  }
  export class Sequelize {
    define(modelName: string, attributes: object, options?: object): typeof Model;
  }`,
  'node_modules/sequelize-typescript/index.d.ts': `export declare function Table(options?: object): ClassDecorator;
  export declare function Column(typeOrOptions?: unknown, options?: object): PropertyDecorator;
  export declare function PrimaryKey(): PropertyDecorator;`,
  'node_modules/mongoose/index.d.ts': `export class Query<T> implements PromiseLike<T> {
    exec(): Promise<T>;
    then: Promise<T>['then'];
    lean(): Query<T>;
    sort(spec: object): Query<T>;
    limit(n: number): Query<T>;
    select(fields: string): Query<T>;
    populate(field: string): Query<T>;
  }
  export interface Model<T> {
    find(filter?: object, projection?: object): Query<T[]>;
    countDocuments(filter?: object): Query<number>;
  }`,
  'node_modules/@mikro-orm/core/index.d.ts': `export class EntityManager {
    findAll<T>(entity: new () => T, options?: object): Promise<T[]>;
    find<T>(entity: new () => T, where: object, options?: object): Promise<T[]>;
    findAll<T>(entity: new () => T, options?: object): Promise<T[]>;
    count<T>(entity: new () => T, where?: object, options?: object): Promise<number>;
  }
  export class EntityRepository<T> {
    find(where: object, options?: object): Promise<T[]>;
    findAll(options?: object): Promise<T[]>;
    count(where?: object): Promise<number>;
  }
  export declare function PrimaryKey(): PropertyDecorator;
  export declare function Property(options?: object): PropertyDecorator;`,
  'node_modules/knex/index.d.ts': `export interface Knex extends QueryInterface { (table: string): QueryBuilder }
  interface QueryInterface {
    select(...columns: string[]): QueryBuilder;
    from(table: string): QueryBuilder;
    join(table: string, left: string, right: string): QueryBuilder;
    where(...args: unknown[]): QueryBuilder;
    andWhere(...args: unknown[]): QueryBuilder;
    orWhere(...args: unknown[]): QueryBuilder;
    whereNull(column: string): QueryBuilder;
    whereNotNull(column: string): QueryBuilder;
    orderBy(column: string, direction?: string): QueryBuilder;
    limit(n: number): QueryBuilder;
  }
  interface QueryBuilder extends QueryInterface, PromiseLike<{ status: string }[]> {}`,
  'node_modules/kysely/index.d.ts': `export class QueryCreator { selectFrom(table: string): SelectQueryBuilder }
  export class Kysely extends QueryCreator {}
  interface SelectQueryBuilder {
    selectAll(): SelectQueryBuilder;
    select(column: string): SelectQueryBuilder;
    where(column: string, operator: string, value: unknown): SelectQueryBuilder;
    orderBy(column: string, direction?: string): SelectQueryBuilder;
    limit(n: number): SelectQueryBuilder;
    execute(): Promise<{ age: number }[]>;
  }`,
  'node_modules/drizzle-orm/index.d.ts': `export declare function count(expression?: unknown): unknown;`,
  'node_modules/drizzle-orm/pg-core/db.d.ts': `import {Query} from './query-builders/select';
  export class Database { select(fields?: object): {from(table: unknown): Query}; }`,
  'node_modules/drizzle-orm/pg-core/query-builders/select.d.ts': `export class Query extends Promise<any[]> {
    where(predicate: unknown): Query;
    orderBy(column: unknown): Query;
    limit(size: number): Query;
  }`,
  'node_modules/objection/index.d.ts': `export class QueryBuilder<M, R = M[]> implements PromiseLike<R> {
    then: Promise<R>['then'];
    where(...args: unknown[]): QueryBuilder<M, R>;
    andWhere(...args: unknown[]): QueryBuilder<M, R>;
    orWhere(...args: unknown[]): QueryBuilder<M, R>;
    whereNull(column: string): QueryBuilder<M, R>;
    whereNotNull(column: string): QueryBuilder<M, R>;
    orderBy(column: string, direction?: string): QueryBuilder<M, R>;
    limit(n: number): QueryBuilder<M, R>;
  }
  export class Model { static query<M extends Model>(this: new () => M): QueryBuilder<M>; }`,
  'node_modules/mongodb/index.d.ts': `export declare class FindCursor<T> {
    sort(spec: object): FindCursor<T>;
    limit(n: number): FindCursor<T>;
    project(spec: object): FindCursor<T>;
    toArray(): Promise<T[]>;
  }
  export declare class Collection<T> {
    find(filter?: object, options?: object): FindCursor<T>;
    countDocuments(filter?: object, options?: object): Promise<number>;
  }`,
  'node_modules/better-sqlite3/index.d.ts': `export interface Statement { all(...params: unknown[]): any[]; get(...params: unknown[]): any; }
  export interface Database { prepare(sql: string): Statement; }`,
};

const markers: Record<string, string> = {
  '// first': 'orm-first-materialization',
  '// filter': 'orm-filter-materialization',
  '// top-k': 'orm-top-k-materialization',
  '// count': 'orm-count-materialization',
  '// exists': 'orm-count-for-existence',
};

// Asserts that the row rules report exactly the lines that end with a marker comment.
function assertRowFindings(source: string): Finding[] {
  const expected: [number, string][] = [];
  for (const [index, line] of source.split('\n').entries()) {
    const marker = Object.keys(markers).find((comment) => line.trimEnd().endsWith(comment));
    if (marker) expected.push([index + 1, markers[marker]]);
  }
  const ruleIds = new Set(Object.values(markers));
  const findings = lint(source, rowLibraryFiles).filter((finding: Finding) => ruleIds.has(finding.ruleId));
  assert.deepEqual(
    findings.map(({ line, ruleId }) => [line, ruleId]),
    expected,
  );
  return findings;
}

export { assertRowFindings };

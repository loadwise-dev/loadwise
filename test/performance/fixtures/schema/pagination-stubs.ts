// Minimal type stubs for the query builders and drivers the pagination rules recognise, shaped like
// the published declarations (knex 3.3, kysely 0.29, objection 4.4, mongodb 7.10, mysql2 3.26,
// @types/better-sqlite3 9.6, postgres 4.2, @mikro-orm/core 7.2 and @mikro-orm/knex 6.6).
export const paginationStubs = {
  'node_modules/knex/index.d.ts': `export interface QueryBuilder<T = any> extends PromiseLike<T[]> {
      select(...columns: string[]): QueryBuilder<T>;
      column(...columns: unknown[]): QueryBuilder<T>;
      from(table: string): QueryBuilder<T>;
      where(...conditions: unknown[]): QueryBuilder<T>;
      andWhere(...conditions: unknown[]): QueryBuilder<T>;
      whereBetween(column: string, values: unknown[]): QueryBuilder<T>;
      whereLike(column: string, pattern: string): QueryBuilder<T>;
      whereNull(column: string): QueryBuilder<T>;
      whereRaw(sql: string): QueryBuilder<T>;
      whereIn(column: string, values: unknown[]): QueryBuilder<T>;
      orWhere(...conditions: unknown[]): QueryBuilder<T>;
      orWhereIn(column: string, values: unknown[]): QueryBuilder<T>;
      whereNot(...conditions: unknown[]): QueryBuilder<T>;
      orderBy(column: string): QueryBuilder<T>;
      limit(count: number): QueryBuilder<T>;
      offset(count: number): QueryBuilder<T>;
      count(column?: string): QueryBuilder<T>;
      first(): QueryBuilder<T>;
    }
    export interface Knex {
      <T = any>(table: string): QueryBuilder<T>;
      select(...columns: string[]): QueryBuilder;
      raw(sql: string): unknown;
    }
    export declare function knex(config: object): Knex;`,
  'node_modules/objection/index.d.ts': `export declare class QueryBuilder<M> implements PromiseLike<M[]> {
      where(...conditions: unknown[]): this;
      orderBy(column: string): this;
      withGraphFetched(expression: string): this;
      limit(count: number): this;
      offset(count: number): this;
      page(page: number, pageSize: number): this;
      findById(id: unknown): this;
      then: PromiseLike<M[]>['then'];
    }
    export declare class Model {
      static query(): QueryBuilder<Model>;
    }`,
  'node_modules/kysely/index.d.ts': `export interface SelectQueryBuilder<O> {
      select(...selection: unknown[]): this;
      selectAll(): this;
      where(...conditions: unknown[]): this;
      whereRef(...conditions: unknown[]): this;
      orderBy(column: string): this;
      limit(count: number): this;
      offset(count: number): this;
      execute(): Promise<O[]>;
      executeTakeFirst(): Promise<O | undefined>;
    }
    export declare class Kysely<DB> {
      selectFrom(table: string): SelectQueryBuilder<object>;
    }`,
  'node_modules/mongodb/index.d.ts': `export declare class FindCursor<T> {
      sort(sort: object): this;
      skip(count: number): this;
      limit(count: number): this;
      toArray(): Promise<T[]>;
    }
    export interface FindOptions { skip?: number; limit?: number; collation?: object }
    export declare class Collection<T> {
      find(filter?: object, options?: FindOptions): FindCursor<T>;
      countDocuments(filter?: object): Promise<number>;
    }`,
  'node_modules/mysql2/promise.d.ts': `export interface Pool {
      query(sql: string, values?: unknown[]): Promise<[object[], unknown]>;
      execute(sql: string, values?: unknown[]): Promise<[object[], unknown]>;
    }
    export declare function createPool(uri: string): Pool;`,
  'node_modules/@types/better-sqlite3/index.d.ts': `declare namespace Database {
      interface Statement {
        all(...params: unknown[]): unknown[];
        get(...params: unknown[]): unknown;
      }
      interface Database {
        prepare(source: string): Statement;
      }
    }
    declare const Database: new (filename: string) => Database.Database;
    export = Database;`,
  'node_modules/postgres/index.d.ts': `declare namespace postgres {
      interface PendingQuery<T> extends Promise<T> {}
      interface Helper { readonly value: unknown }
      interface Sql {
        <T = object[]>(template: TemplateStringsArray, ...parameters: unknown[]): PendingQuery<T>;
        (value: object | string[]): Helper;
      }
    }
    declare function postgres(url?: string): postgres.Sql;
    export = postgres;`,
  'node_modules/@mikro-orm/core/index.d.ts': `export declare class EntityManager {
      find<T>(entity: string, where: object, options?: object): Promise<T[]>;
      findAll<T>(entity: string, options?: object): Promise<T[]>;
      count(entity: string, where?: object, options?: object): Promise<number>;
    }
    export declare class EntityRepository<T> {
      find(where: object, options?: object): Promise<T[]>;
      findAll(options?: object): Promise<T[]>;
      count(where?: object, options?: object): Promise<number>;
    }`,
  'node_modules/@mikro-orm/knex/index.d.ts': `export declare class QueryBuilder<T> {
      where(condition: object): this;
      limit(limit?: number, offset?: number): this;
      offset(offset?: number): this;
      getResultList(): Promise<T[]>;
    }`,
};

export const paginationHeader = `import type { Knex } from 'knex';
import { Model } from 'objection';
import type { Kysely } from 'kysely';
import type { Collection } from 'mongodb';
import type { Pool } from 'mysql2/promise';
import type * as BetterSqlite from 'better-sqlite3';
import type * as postgres from 'postgres';
import type { EntityManager, EntityRepository } from '@mikro-orm/core';
import type { QueryBuilder as MikroQueryBuilder } from '@mikro-orm/knex';
declare const db: Knex, kysely: Kysely<object>, users: Collection<{ name: string }>, mysql: Pool;
declare const sqlite: BetterSqlite.Database, em: EntityManager, repo: EntityRepository<object>;
declare const mikroQb: MikroQueryBuilder<object>;
declare const sql: postgres.Sql;
class Person extends Model {}
declare const response: { json(value: unknown): void };
type Request = { query: { page?: string; offset?: string; limit?: string; id?: string; ids?: string[] } };
`;

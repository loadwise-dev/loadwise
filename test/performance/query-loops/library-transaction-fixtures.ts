// Trimmed declarations that keep the shapes the published typings use: the owner classes, method
// names and the packages they come from.
const libraryTransactionFiles = {
  'node_modules/knex/index.d.ts': `
    export interface QueryBuilder extends PromiseLike<unknown> {
      insert(row: object): QueryBuilder;
      update(row: object): QueryBuilder;
      del(): QueryBuilder;
      where(filter: object): QueryBuilder;
      returning(column: string): QueryBuilder;
      transacting(trx: Knex.Transaction): QueryBuilder;
    }
    export interface Knex {
      (table: string): QueryBuilder;
      transaction(config?: object): Promise<Knex.Transaction>;
      transaction<T>(scope: (trx: Knex.Transaction) => Promise<T>): Promise<T>;
    }
    export namespace Knex {
      interface Transaction extends Knex { commit(): QueryBuilder; rollback(): QueryBuilder }
    }
    export declare function knex(config: object): Knex;
  `,
  'node_modules/objection/index.d.ts': `
    export class QueryBuilder implements PromiseLike<unknown> {
      insert(row: object): QueryBuilder;
      patch(row: object): QueryBuilder;
      findById(id: number): QueryBuilder;
      then<R>(onfulfilled?: (value: unknown) => R): PromiseLike<R>;
    }
    export class Model {
      static query(trxOrKnex?: unknown): QueryBuilder;
      static transaction<T>(callback: (trx: unknown) => Promise<T>): Promise<T>;
    }
  `,
  'node_modules/drizzle-orm/index.d.ts': `
    export class PgInsertBuilder { values(row: object): Promise<void> }
    export class PgDatabase {
      insert(table: unknown): PgInsertBuilder;
      transaction<T>(transaction: (tx: PgTransaction) => Promise<T>): Promise<T>;
    }
    export class PgTransaction extends PgDatabase {}
  `,
  'node_modules/kysely/index.d.ts': `
    export class InsertQueryBuilder { values(row: object): InsertQueryBuilder; execute(): Promise<unknown> }
    export class Kysely<DB> {
      insertInto(table: string): InsertQueryBuilder;
      transaction(): TransactionBuilder<DB>;
    }
    export class Transaction<DB> extends Kysely<DB> {}
    export class TransactionBuilder<DB> { execute<T>(callback: (trx: Transaction<DB>) => Promise<T>): Promise<T> }
  `,
  'node_modules/sequelize/index.d.ts': `
    export class Transaction { commit(): Promise<void>; rollback(): Promise<void> }
    export class Model {
      static create(values: object, options?: { transaction?: Transaction }): Promise<Model>;
      static destroy(options: { where?: object; transaction?: Transaction }): Promise<number>;
    }
    export class Sequelize {
      transaction<T>(autoCallback: (t: Transaction) => PromiseLike<T>): Promise<T>;
      transaction(options?: object): Promise<Transaction>;
      static useCLS(namespace: object): typeof Sequelize;
    }
  `,
  'node_modules/mongodb/index.d.ts': `
    export class ClientSession { withTransaction<T>(fn: (session: ClientSession) => Promise<T>): Promise<T> }
    export class Collection { insertOne(doc: object, options?: { session?: ClientSession }): Promise<unknown> }
    export class Db { collection(name: string): Collection }
  `,
  'node_modules/mongoose/index.d.ts': `
    import type { ClientSession } from 'mongodb';
    export interface Query extends PromiseLike<unknown> { session(session: ClientSession): Query; exec(): Promise<unknown> }
    export interface Model {
      create(doc: object, options?: { session?: ClientSession }): Promise<unknown>;
      updateOne(filter: object, update: object, options?: { session?: ClientSession }): Query;
    }
    export interface Connection { transaction<T>(fn: (session: ClientSession) => Promise<T>): Promise<T> }
    export declare function model(name: string): Model;
    export declare const connection: Connection;
    export declare function set(key: string, value: unknown): void;
    export declare function set(settings: Record<string, unknown>): void;
    // A separately constructed instance keeps its own settings and connections.
    export class Mongoose {
      connection: Connection;
      model(name: string): Model;
      set(key: string, value: unknown): void;
    }
  `,
  'node_modules/pg/index.d.ts': `
    export class PoolClient { query(sql: string, values?: unknown[]): Promise<unknown>; release(): void }
    export class Pool { query(sql: string, values?: unknown[]): Promise<unknown>; connect(): Promise<PoolClient> }
  `,
  'node_modules/mysql2/promise.d.ts': `
    export class Connection {
      query(sql: string, values?: unknown[]): Promise<unknown>;
      execute(sql: string, values?: unknown[]): Promise<unknown>;
      beginTransaction(): Promise<void>;
      commit(): Promise<void>;
      rollback(): Promise<void>;
    }
    export class PoolConnection extends Connection { release(): void }
    export class Pool {
      query(sql: string, values?: unknown[]): Promise<unknown>;
      execute(sql: string, values?: unknown[]): Promise<unknown>;
      getConnection(): Promise<PoolConnection>;
    }
  `,
  'node_modules/postgres/index.d.ts': `
    declare namespace postgres {
      interface Sql {
        <T = unknown>(template: TemplateStringsArray, ...parameters: unknown[]): Promise<T>;
        begin<T>(cb: (sql: TransactionSql) => T | Promise<T>): Promise<T>;
        begin<T>(options: string, cb: (sql: TransactionSql) => T | Promise<T>): Promise<T>;
      }
      interface TransactionSql extends Sql {}
    }
    declare function postgres(url?: string): postgres.Sql;
    export default postgres;
  `,
  'node_modules/got/index.d.ts': `declare const got: { post(url: string): Promise<{ body: string }> }; export default got;`,
};

export { libraryTransactionFiles };

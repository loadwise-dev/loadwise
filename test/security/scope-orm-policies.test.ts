import assert from 'node:assert/strict';
import { test } from 'node:test';
import { validateQueryPolicy } from '../../lib/performance/query-loops/query-policy.js';
import { assertScopeFindings, scope } from './scope-policy-helpers.js';

test('row-scope policies accept the new ORM sections and reject malformed entries', () => {
  for (const section of [
    'typeormScopes',
    'sequelizeScopes',
    'mongooseScopes',
    'mongodbScopes',
    'mikroOrmScopes',
    'knexScopes',
  ]) {
    assert.deepEqual(validateQueryPolicy({ [section]: { Invoice: scope } }), { [section]: { Invoice: scope } });
    assert.throws(() => validateQueryPolicy({ [section]: { Invoice: { field: 'organizationId' } } }), /Invalid/);
  }
  const qualifiedKnex = { knexScopes: { 'billing.invoice': scope } };
  assert.deepEqual(validateQueryPolicy(qualifiedKnex), qualifiedKnex);
  assert.throws(() => validateQueryPolicy({ knexScopes: { 'billing.invoice.invalid': scope } }), /Invalid/);
});

test('TypeORM repositories, managers and select builders must pin the configured property', () => {
  const files = {
    'node_modules/typeorm/index.d.ts': `
      export declare class Repository<Entity> {
        find(options?: object): Promise<Entity[]>;
        findBy(where: object | object[]): Promise<Entity[]>;
        update(criteria: unknown, partial: object): Promise<unknown>;
        insert(entity: object | object[]): Promise<unknown>;
        createQueryBuilder(alias?: string): SelectQueryBuilder<Entity>;
      }
      export declare class SelectQueryBuilder<Entity> {
        where(where: string, parameters?: object): this;
        andWhere(where: string, parameters?: object): this;
        setParameter(key: string, value: unknown): this;
        setParameters(values: object): this;
        orWhere(where: string, parameters?: object): this;
        getMany(): Promise<Entity[]>;
      }
      export declare class EntityManager {
        find<Entity>(target: new () => Entity, options?: object): Promise<Entity[]>;
        delete<Entity>(target: new () => Entity, criteria: unknown): Promise<unknown>;
      }
    `,
  };
  const source = `import { EntityManager, Repository } from 'typeorm';
import { requireOrg } from '@app/auth';
class Invoice { id = ''; organizationId = ''; total = 0; }
class Note { id = ''; }
class InvoiceRepository extends Repository<Invoice> {}
declare const invoices: Repository<Invoice>;
declare const notes: Repository<Note>;
declare const custom: InvoiceRepository;
declare const manager: EntityManager;
const org = requireOrg();
invoices.find({ where: { organizationId: requireOrg() } });
invoices.find({ where: { id: '1' } }); // report
invoices.findBy({ organizationId: org, total: 1 });
invoices.findBy([{ organizationId: org }, { total: 2 }]); // report
invoices.find({ where: { organizationId: org }, relations: { lines: true } }); // report
notes.find();
custom.findBy({ id: '1' }); // report
manager.find(Invoice, { where: { organizationId: org } });
manager.delete(Invoice, { id: '1' }); // report
invoices.update({ id: '1', organizationId: org }, { total: 3 });
invoices.update({ id: '1', organizationId: org }, { organizationId: 'other' }); // report
invoices.insert({ organizationId: org, total: 1 });
invoices.insert([{ total: 1 }]); // report
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org: requireOrg() }).getMany();
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).andWhere('i.total > 1', { org: 'other' }).getMany(); // contextual
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).andWhere('i.total > :total', { total: 1 }).getMany();
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).setParameter('org', 'other').getMany(); // contextual
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).setParameter('total', 1).getMany();
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).setParameters({ org: requireOrg() }).getMany();
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).andWhere('i.total > 1', { ...params }).getMany(); // contextual
invoices.createQueryBuilder('i').getMany(); // report
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).orWhere('i.total > 1').getMany(); // contextual
invoices.createQueryBuilder('i').where('i.organizationId = :org', { org }).where('i.total > 1').getMany(); // contextual
`;
  assertScopeFindings('typeorm-scope-unverified', source, files, { typeormScopes: { Invoice: scope } });
});

test('Sequelize models must pin the configured attribute unless a project scope applies', () => {
  const files = {
    'node_modules/sequelize/index.d.ts': `
      export declare const Op: { readonly and: symbol; readonly or: symbol; readonly eq: symbol };
      export declare class Model {
        static findAll(options?: object): Promise<unknown[]>;
        static findOrCreate(options: object): Promise<unknown>;
        static findByPk(key: unknown, options?: object): Promise<unknown>;
        static update(values: object, options: object): Promise<unknown>;
        static destroy(options?: object): Promise<number>;
        static create(values: object): Promise<unknown>;
        static scope(name?: string | null | string[]): typeof Model;
        static unscoped(): typeof Model;
        static init(attributes: object, options: object): void;
      }
    `,
  };
  const source = `import { Model, Op } from 'sequelize';
import { requireOrg } from '@app/auth';
class Invoice extends Model {}
class Account extends Model {}
Account.init({}, { defaultScope: { where: { active: true } } });
Invoice.findAll({ where: { organizationId: requireOrg() } });
Invoice.findOrCreate({ where: { organizationId: requireOrg() }, defaults: { total: 1 } });
Invoice.findOrCreate({ where: { organizationId: requireOrg() }, defaults: { organizationId: requireOrg() } });
Invoice.findOrCreate({ where: { organizationId: requireOrg() }, defaults: { organizationId: 'other' } }); // report
Invoice.findOrCreate({ where: { organizationId: requireOrg() }, defaults: { ...input } }); // report
Invoice.findAll({ where: { id: 1 } }); // report
Invoice.findAll({ where: { [Op.or]: [{ organizationId: requireOrg() }, { organizationId: requireOrg(), total: 1 }] } });
Invoice.findAll({ where: { [Op.or]: [{ organizationId: requireOrg() }, { id: 1 }] } }); // report
Invoice.findAll({ where: { organizationId: { [Op.eq]: requireOrg() } } });
Invoice.findAll({ where: { organizationId: requireOrg() }, include: ['lines'] }); // report
Invoice.findByPk(1); // report
Invoice.update({ total: 1 }, { where: { organizationId: requireOrg() } });
Invoice.destroy({ where: {} }); // report
Invoice.create({ organizationId: requireOrg() });
Invoice.create({ total: 1 }); // report
Invoice.scope('tenant').findAll();
Invoice.scope().findAll(); // report
Invoice.scope(null).findAll(); // report
Account.scope([]).findAll(); // report
Account.findAll();
Account.unscoped().findAll(); // report
`;
  assertScopeFindings('sequelize-scope-unverified', source, files, {
    sequelizeScopes: { Invoice: scope, Account: scope },
  });
});

test('MikroORM managers and repositories must pin the configured property unless a default filter applies', () => {
  const files = {
    'node_modules/@mikro-orm/core/index.d.ts': `
      export declare class EntityManager {
        find<T>(entityName: new () => T, where: object, options?: object): Promise<T[]>;
        findOne<T>(entityName: new () => T, where: unknown, options?: object): Promise<T | null>;
        nativeUpdate<T>(entityName: new () => T, where: object, data: object): Promise<number>;
        count<T>(entityName: new () => T, where?: object): Promise<number>;
      }
      export declare class EntityRepository<T> {
        find(where: object, options?: object): Promise<T[]>;
      }
      export declare function Filter(options: object): <T>(target: T) => T;
    `,
  };
  const source = `import { EntityManager, EntityRepository, Filter } from '@mikro-orm/core';
import { requireOrg } from '@app/auth';
class Invoice { organizationId = ''; }
@Filter({ name: 'tenant', cond: () => ({ organizationId: requireOrg() }), default: true })
class Account { organizationId = ''; }
@Filter({ name: 'softDelete', cond: { deletedAt: null }, default: true })
class Note { organizationId = ''; }
@Filter({ name: 'tenant', cond: {}, default: true })
class Contact { organizationId = ''; }
declare const em: EntityManager;
declare const repo: EntityRepository<Invoice>;
em.find(Invoice, { organizationId: requireOrg() });
em.find(Invoice, { $or: [{ organizationId: requireOrg() }, { id: 1 }] }); // report
em.find(Invoice, { $and: [{ organizationId: requireOrg() }, { id: 1 }] });
em.findOne(Invoice, 1); // report
em.find(Invoice, { organizationId: requireOrg() }, { populate: ['lines'] }); // report
em.nativeUpdate(Invoice, { organizationId: requireOrg() }, { total: 1 });
em.count(Invoice); // report
repo.find({ id: 1 }); // report
repo.find({ organizationId: requireOrg() });
em.find(Account, {});
em.find(Note, {}); // report
em.find(Contact, {}); // report
em.find(Account, {}, { filters: false }); // report
declare const options: object;
em.find(Account, {}, options); // report
em.find(Account, {}, { ...options }); // report
em.find(Account, {}, { filters: options }); // report
em.find(Account, {}, { limit: 1 });
`;
  assertScopeFindings('mikro-orm-scope-unverified', source, files, {
    mikroOrmScopes: { Invoice: scope, Account: scope, Note: scope, Contact: scope },
  });
});

test('Knex queries must pin the configured column before they run', () => {
  const files = {
    'node_modules/knex/index.d.ts': `
      declare namespace knex {
        interface QueryBuilder {
          where(...args: unknown[]): QueryBuilder;
          andWhere(...args: unknown[]): QueryBuilder;
          orWhere(...args: unknown[]): QueryBuilder;
          select(...columns: string[]): QueryBuilder;
          from(table: string | Record<string, string>): QueryBuilder;
          table(table: string | Record<string, string>): QueryBuilder;
          into(table: string | Record<string, string>): QueryBuilder;
          fromRaw(statement: string): QueryBuilder;
          as(alias: string): QueryBuilder;
          union(queries: (QueryBuilder | ((builder: QueryBuilder) => unknown))[]): QueryBuilder;
          leftJoin(table: string | QueryBuilder | Record<string, QueryBuilder> | ((builder: QueryBuilder) => unknown), first: string | (() => void), second?: string): QueryBuilder;
          joinRaw(statement: string): QueryBuilder;
          withSchema(schema: string): QueryBuilder;
          whereRaw(predicate: string): QueryBuilder;
          update(data: object): QueryBuilder;
          del(): QueryBuilder;
          insert(data: object | object[]): QueryBuilder;
          onConflict(key: string): QueryBuilder;
          merge(): QueryBuilder;
          ignore(): QueryBuilder;
          clone(): QueryBuilder;
          then<R>(done: (rows: unknown[]) => R): Promise<R>;
        }
        interface Knex {
          (table: string | Record<string, string>): QueryBuilder;
          queryBuilder(): QueryBuilder;
          select(...columns: string[]): QueryBuilder;
        }
      }
      declare function knex(config: object): knex.Knex;
      export = knex;
    `,
  };
  const source = `import { Knex } from 'knex';
import { requireOrg } from '@app/auth';
declare const db: Knex;
export const exportedBuilder = db('invoice').select('id');
async function run(dynamicTable: string, aliases: Record<string, string>) {
  await db('invoice').where({ organization_id: requireOrg() });
  await db('invoice').where('organization_id', requireOrg());
  await db('invoice as i').where('i.organization_id', '=', requireOrg()).select('id');
  await db('invoice as $i').where({ id: 1 }); // report
  await db('invoice as $i').where('$i.organization_id', requireOrg());
  await db('invoice').where({ id: 1 }); // report
  await db.select('id').from('invoice'); // report
  const selectedTable = 'invoice';
  const aliasesToSelected = selectedTable;
  let dynamicDestination = 'invoice';
  await db('note').from(selectedTable).where({ id: 1 }); // report
  await db('note').from({ i: aliasesToSelected }).where({ id: 1 }); // report
  await db({ selectedTable }).where('selectedTable.organization_id', requireOrg());
  await db('note').from(dynamicDestination).where({ id: 1 });
  await db('invoice').where({ organization_id: requireOrg() }).orWhere({ id: 1 }); // contextual
  await db('note').leftJoin(db('invoice').select('id').as('i'), 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin(db('invoice').where('organization_id', requireOrg()).select('id').as('i'), 'i.id', 'note.invoice_id');
  await db('note').leftJoin(db('invoice').from('note').select('id').as('i'), 'i.id', 'note.invoice_id');
  await db('note').leftJoin(db.queryBuilder().from('invoice').as('i'), 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin({ i: db('invoice').select('id') }, 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin(dynamicTable ? db('invoice').select('id') : db('catalog').select('id'), 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin({ i: dynamicTable ? db('invoice').select('id') : db('catalog').select('id') }, 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin({ i: true ? db('catalog').select('id') : db('invoice').select('id') }, 'i.id', 'note.invoice_id');
  const nestedInvoice = db('invoice').select('id'); // contextual
  await db('note').leftJoin(nestedInvoice, 'i.id', 'note.invoice_id');
  const shorthandInvoice = db('invoice').select('id'); // contextual
  await db('note').leftJoin({ shorthandInvoice }, 'i.id', 'note.invoice_id');
  await db('note').leftJoin((builder) => builder.from('invoice').as('i'), 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin((builder) => builder.from('invoice').where('organization_id', requireOrg()).as('i'), 'i.id', 'note.invoice_id');
  await db('note').leftJoin(() => db('invoice').select('id'), 'i.id', 'note.invoice_id');
  const storedGetter = { get i() { return db('invoice').select('id'); } }; // contextual
  await db('note').leftJoin(exportedBuilder, 'i.id', 'note.invoice_id');
  await db('note').leftJoin({ ...storedGetter }, 'i.id', 'note.invoice_id');
  await db('note').leftJoin(dynamicTable ? { get i() { return db('invoice').select('id'); } } : { i: db('catalog').select('id') }, 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin(db('invoice').where('organization_id', requireOrg()).leftJoin('catalog', 'catalog.id', 'invoice.id').as('i'), 'i.id', 'note.invoice_id');
  const storedAlias = { i: db('invoice').select('id') }; // contextual
  await db('note').leftJoin({ ...storedAlias }, 'i.id', 'note.invoice_id');
  const movedBuilder = db('invoice').select('id');
  movedBuilder.from('catalog');
  await db('note').leftJoin(movedBuilder, 'i.id', 'note.invoice_id');
  await db('note').leftJoin(db('catalog').union([db('invoice').select('id')]).as('i'), 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin(db('catalog').union([db('invoice').where('organization_id', requireOrg())]).as('i'), 'i.id', 'note.invoice_id');
  await db('note').leftJoin({ [dynamicTable]: db('invoice').select('id') }, 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin({ i: db('invoice').select('id'), ...aliases }, 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin({ ...{ [dynamicTable]: db('invoice').select('id') } }, 'i.id', 'note.invoice_id'); // contextual
  await db('note').leftJoin({ i: db('invoice').select('id'), ...{ i: db('catalog').select('id') } }, 'i.id', 'note.invoice_id');
  await db('note').leftJoin({ get i() { return db('invoice').select('id'); } }, 'i.id', 'note.invoice_id'); // contextual
  const detachedGetter = { get result() { return db('invoice').select('id'); } }; // report
  await db('note').leftJoin({ get i() { return db('invoice').where('organization_id', requireOrg()).select('id'); } }, 'i.id', 'note.invoice_id');
  await db('note').leftJoin({ i: db('invoice').where('organization_id', requireOrg()).select('id') }, 'i.id', 'note.invoice_id');
  await db('note').leftJoin(db('catalog').leftJoin('invoice as inv', 'inv.note_id', 'catalog.id').as('i'), 'i.id', 'note.id'); // contextual
  await db('note').leftJoin(db('catalog').leftJoin('invoice as inv', 'inv.note_id', 'catalog.id').where('inv.organization_id', requireOrg()).as('i'), 'i.id', 'note.id');
  await db('invoice').where('organization_id', requireOrg()).update({ total: 1 });
  await db('invoice').where('organization_id', requireOrg()).update({ total: 1 }, ['id']);
  await db('invoice').where('organization_id', requireOrg()).update({ organization_id: 'other' }, ['id']); // report
  await db('invoice').where({ id: 1 }).del(); // report
  await db('invoice').insert({ organization_id: requireOrg() });
  await db('invoice').insert({ organization_id: requireOrg() }).onConflict('id').merge(); // report
  await db('invoice').insert({ organization_id: requireOrg() }).onConflict('id').ignore();
  await db('invoice').insert({ total: 1 }); // report
  await db('note').where({ id: 1 });
  await db('invoice').from('note').where({ id: 1 });
  await db('note').from('invoice').where({ id: 1 }); // report
  await db('invoice').from(dynamicTable).where({ id: 1 });
  await db('invoice').fromRaw('note').where({ id: 1 });
  await db('note').from('invoice as i').where('i.organization_id', requireOrg());
  await db('note').table('invoice').from('note').where({ id: 1 });
  await db('note').from('note').table('invoice').where({ id: 1 }); // report
  await db('note').into('invoice').insert({ total: 1 }); // report
  await db({ i: 'invoice' }).where({ id: 1 }); // report
  await db('note').from({ i: 'invoice' }).where({ id: 1 }); // report
  await db('note').from({ i: 'invoice' }).where('i.organization_id', requireOrg());
  await db('invoice').from({ n: 'note' }).where({ id: 1 });
  await db('note').from({ i: 'invoice' } as const).where({ id: 1 }); // report
  await db({ i: 'invoice', n: 'note' }).where({ id: 1 }); // report
  await db({ i: 'invoice', n: 'note' }).where('i.organization_id', requireOrg());
  await db({ i: 'invoice', n: 'note' }).where('organization_id', requireOrg()); // report
  await db('invoice').from('note').leftJoin('invoice as i', 'i.note_id', 'note.id'); // report
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg());
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg()).whereRaw('i.id = 1 OR i.id = 2'); // contextual
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg()).whereRaw('(i.id = 1 OR i.id = 2)');
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg()).whereRaw("i.title = 'OR'");
  await db('invoice').where('organization_id', requireOrg()).whereRaw(dynamicTable); // contextual
  await db({ ...aliases, i: 'invoice' }).where({ id: 1 }); // report
  await db({ i: 'invoice', n: dynamicTable }).where({ id: 1 }); // report
  await db({ i: 'invoice', ...aliases }).where({ id: 1 }); // contextual
  await db({ i: 'invoice', [dynamicTable]: 'note' }).where({ id: 1 }); // contextual
  await db({ i: 'billing.invoice' }).where({ id: 1 }); // report
  await db({ i: 'billing.invoice' }).where('i.billing_org', requireOrg());
  await db('invoice').withSchema('billing').where({ id: 1 }); // report
  await db('invoice').withSchema('billing').where('billing_org', requireOrg());
  await db('note').leftJoin('invoice as i', () => {}); // contextual
  await db('note').leftJoin('invoice as i', 'i.organization_id', 'note.organization_id'); // contextual
  await db('note').joinRaw('left join billing.invoice as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw('left join billing.invoices_archive as i on i.note_id = note.id');
  await db({ ...{ i: 'invoice' } }).where({ id: 1 }); // report
  await db({ ...{ i: 'invoice' }, i: 'note' }).where({ id: 1 });
  await db({ ['i']: 'invoice' }).where({ id: 1 }); // report
  await db({ ['__proto__']: 'invoice' }).where({ id: 1 }); // report
  await db({ __proto__: 'invoice' }).where({ id: 1 });
  await db({ ...{ i: 'note' }, i: 'invoice' }).where('organization_id', requireOrg());
  await db({ ...{}, i: 'invoice' }).where('organization_id', requireOrg());
  await db({ ...aliases, i: 'invoice' }).where('organization_id', requireOrg()); // report
  await db('payment').withSchema(dynamicTable).where({ id: 1 }); // contextual
  const schema = 'billing';
  await db('invoice').withSchema(schema).where('organization_id', requireOrg()); // report
  await db('invoice').withSchema(dynamicTable).where('organization_id', requireOrg()); // contextual
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').withSchema('billing').where('i.organization_id', requireOrg());
  await db('note').withSchema('billing').leftJoin('invoice as i', 'i.note_id', 'note.id').withSchema('audit').where('i.organization_id', requireOrg()); // report
  await db('note').joinRaw('join catalog as c on c.id = note.id join "billing"."invoice" as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw("join catalog on catalog.caption = 'join billing.invoice as i on true'");
  await db('note').joinRaw('join catalog on catalog.id = note.id /* join billing.invoice as i on true */');
  await db('invoice').where({ id: 1 }).orWhere({ archived: true }); // report
  await db('invoice').leftJoin('note', 'invoice.note_id', 'note.id'); // report
  await db('note').leftJoin('invoice', 'invoice.note_id', 'note.id').joinRaw('join catalog on catalog.id = note.id'); // report
  await db({ [dynamicTable]: 'invoice' }).where({ id: 1 }); // report
  await db({ ...{ [dynamicTable]: 'invoice' } }).where({ id: 1 }); // report
  await db({ ...{ [dynamicTable]: 'invoice' } }).where('organization_id', requireOrg());
  await db({ ...{ [dynamicTable]: 'invoice' }, i: 'note' }).where({ id: 1 }); // contextual
  await db('note').joinRaw('join \`billing\`.\`invoice\` as i on i.note_id = note.id'); // contextual
  await db({ [dynamicTable]: 'invoice' }).where('organization_id', requireOrg());
  await db({ 'i$': 'invoice' }).where({ id: 1 }); // report
  await db('charge').where({ id: 1 }); // contextual
  await db('note').joinRaw('JOIN ONLY billing.invoice AS i ON i.note_id = note.id'); // contextual
  await db('note').joinRaw('STRAIGHT_JOIN invoice ON invoice.note_id = note.id'); // contextual
  await db('note').joinRaw("join catalog on catalog.caption = $text$it's not join invoice$text$ join billing.invoice on billing.invoice.note_id = note.id"); // contextual
  await db({ '$i': 'invoice' }).where({ id: 1 }); // report
  await db({ 'invoice copy': 'invoice' }).where({ id: 1 }); // report
  await db('note').leftJoin('billing.invoice', 'billing.invoice.note_id', 'note.id').where('billing.invoice.billing_org', requireOrg());
  await db('note').joinRaw('join [billing].[invoice] as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw('join catalog as [caption ]] join billing.invoice on true] on true');
  await db('note').joinRaw('join catalog as [caption [draft] on true join billing.invoice as i on true'); // contextual
  await db('note').joinRaw(', billing.invoice as i'); // contextual
  await db('note').joinRaw(', catalog as c');
  await db('note').joinRaw('join (select id from billing.invoice) as i on i.id = note.invoice_id'); // contextual
  await db('note').joinRaw('join (billing.invoice as i inner join catalog as c on c.id = i.id) on i.id = note.invoice_id'); // contextual
  await db('note').joinRaw('join (select catalog.id from catalog join billing.invoice as i on i.id = catalog.invoice_id) as q on q.id = note.id'); // contextual
  await db('note').joinRaw('join (select catalog.id from catalog, billing.invoice as i where i.id = catalog.invoice_id) as q on q.id = note.id'); // contextual
  await db('note').joinRaw('join (select q.id from (catalog as c join billing.invoice as i on i.id = c.invoice_id) as q) as s on s.id = note.id'); // contextual
  await db('note').joinRaw('join (TABLE billing.invoice) as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw('join (TABLE ONLY billing.invoice) as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw('join (WITH c AS (TABLE billing.invoice) SELECT c.id FROM c) as q on q.id = note.id'); // contextual
  await db('note').joinRaw('join (TABLE catalog) as c on c.id = note.id');
  await db('note').joinRaw('join (select catalog.id, invoice from catalog order by catalog.id, invoice) as q on q.id = note.id');
  await db('note').joinRaw('join ((billing.invoice as i inner join catalog as c on c.id = i.id) inner join record on record.id = i.id) on i.id = note.invoice_id'); // contextual
  await db('note').joinRaw('join (only billing.invoice as i inner join catalog as c on c.id = i.id) on i.id = note.invoice_id'); // contextual
  await db('note').joinRaw('join (generate_series(1, 2) as sequence inner join billing.invoice as i on i.id = sequence.value) on i.id = note.invoice_id'); // contextual
  await db('note').joinRaw('join lateral (values (1), (invoice)) as v(id) on true');
  await db('note').joinRaw('cross apply (select id from billing.invoice) as i'); // contextual
  await db('note').joinRaw('outer apply (select id from [billing].[invoice]) as i'); // contextual
  await db('note').joinRaw('cross apply (select id from catalog) as c');
  await db('note').joinRaw('join (catalog as c inner join records as r on c.labels = ARRAY[r.label, invoice]) on c.id = note.id');
  await db('note').joinRaw('join (select id from catalog) as c on c.id = note.id');
  await db('note').joinRaw("join catalog on catalog.caption = concat('join (select id from billing.invoice)', note.title)");
  await db('note').joinRaw('join catalog as "tail\\\\" on true join billing.invoice as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw("join catalog on catalog.details #>> '{name}' = ? join billing.invoice as i on i.note_id = note.id"); // contextual
  await db('note').joinRaw("join catalog on catalog.details #>> '{name}' = $tag$ ignore $TAG$ JOIN billing.invoice $tag$");
  await db('invoice').where('organization_id', requireOrg()).whereRaw('archived = true || flagged = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('(archived = true || flagged = true)');
  await db('invoice').where('organization_id', requireOrg()).whereRaw('archived = true XOR flagged = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('archived = true /*!50000 XOR flagged = true */'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('archived = true /*!50000 UNION SELECT * FROM invoice */'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('(archived = true XOR flagged = true)');
  await db('invoice').where('organization_id', requireOrg()).whereRaw('xor = true AND invoice.xor = true');
  await db('invoice').where('organization_id', requireOrg()).whereRaw("caption = 'XOR'");
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg()).whereRaw("i.details #>> '{name}' = ? OR i.id = 2"); // contextual
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg()).whereRaw("i.details #- '{name}' = ? OR i.id = 2"); // contextual
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg()).whereRaw("(i.details #>> '{name}' = ? OR i.id = 2)");
  await db('note').joinRaw('/*!50000 JOIN billing.invoice as i on i.note_id = note.id */'); // contextual
  await db('note').joinRaw('/*M!100100 JOIN billing.invoice as i on i.note_id = note.id */'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # 1 = 0 OR id = 2'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # mask = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # mask_fn() = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # :mask = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('active = true XOR :archived'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('active = true XOR .5'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('(active = true XOR .5)');
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flag$ # 1 = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flagé # 1 = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('archived = xor(flagged)');
  await db('note').joinRaw('join catalog on catalog.caption = "quote\\\\" join billing.invoice as i on i.note_id = note.id"');
  await db('invoice').where('organization_id', requireOrg()).whereRaw('(flags # 1 = 0 OR id = 2)');
  await db('invoice').where('organization_id', requireOrg()).whereRaw('id = 1 # ordinary comment mentions OR');
  await db('invoice').where('organization_id', requireOrg()).whereRaw('id = 1 # OR this is a comment');
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags /* left */ # mask = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # /* right */ mask = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # - 1 = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # ~mask = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags # ~ mask = 0');
  await db('invoice').where('organization_id', requireOrg()).whereRaw("flags # '2' = 0 OR active = true"); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flags -- comment.\\n # mask = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw('flagé # 1 = 0 OR active = true'); // contextual
  await db('invoice').where('organization_id', requireOrg()).whereRaw("title = 'literal /*! marker'");
  await db('invoice').where('organization_id', requireOrg()).whereRaw("title = 'tail\\\\' OR (id = 2"); // contextual
  await db('note').joinRaw("join catalog on catalog.caption = 'ordinary text /*!50000 JOIN billing.invoice */'");
  await db('note').joinRaw("join catalog on catalog.caption = 'tail\\\\' join billing.invoice as i on i.note_id = note.id"); // contextual
  await db('note').joinRaw("join catalog on catalog.caption = 'tail\\\\' /*!50000 JOIN billing.invoice as i on i.note_id = note.id */"); // contextual
  await db('note').leftJoin('invoice as i', 'i.note_id', 'note.id').where('i.organization_id', requireOrg()).whereRaw("i.caption = 'tail\\\\' OR i.id = 2"); // contextual
  await db('note').joinRaw("join catalog on catalog.caption = E'quote\\\\' join billing.invoice as i on i.note_id = note.id'");
  await db('note').joinRaw("join catalog on catalog.caption = 'quote\\\\' join billing.invoice as i on i.note_id = note.id'");
  await db('note').joinRaw("join catalog on catalog.caption = 'quote\\\\' tail'");
  await db('note').joinRaw('join (with cte as (select note_id from billing.invoice) select * from cte) as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw('join (billing.invoice as i join catalog on catalog.id = i.note_id) on true'); // contextual
  await db('note').joinRaw('join [foo[bar] on true join billing.invoice as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw('join (WITH invoice AS (SELECT id FROM catalog) SELECT id FROM (TABLE invoice) AS r) AS q ON q.id = note.id');
  await db('note').joinRaw('join (WITH invoice AS (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON q.id = note.id');
  await db('note').joinRaw('join (WITH invoice AS (SELECT id FROM catalog) SELECT id, name FROM invoice) AS q ON q.id = note.id');
  await db('note').joinRaw('join (WITH INVOICE AS (SELECT id FROM catalog) SELECT id FROM Invoice) AS q ON q.id = note.id');
  await db('note').joinRaw('join (WITH a AS (SELECT id FROM catalog), invoice AS (SELECT id FROM a) SELECT id FROM invoice) AS q ON q.id = note.id');
  await db('note').joinRaw('join (WITH invoice AS (SELECT id FROM catalog) SELECT id FROM billing.invoice) AS q ON q.id = note.id'); // contextual
  await db('note').joinRaw('join (WITH c AS (SELECT billing_org FROM billing.invoice) SELECT c.billing_org, c.billing_org FROM c) as q on q.id = note.id'); // contextual
  await db('note').joinRaw('join (TABLE catalog ORDER BY price IS DISTINCT FROM invoice) AS c ON c.id = note.id');
  await db('note').joinRaw('join (TABLE catalog ORDER BY price IS NOT DISTINCT FROM invoice) AS c ON c.id = note.id');
  await db('note').joinRaw('join catalog on note.price is distinct from invoice.price join billing.invoice as i on i.note_id = note.id'); // contextual
  await db('note').joinRaw('join (select 1 AS from, invoice from catalog) as q on true');
  await db('note').joinRaw('join (select catalog.from, invoice from catalog) as q on true');
  await db('note').joinRaw('join (WITH "invoice" AS (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON true');
  await db('note').joinRaw('join (WITH "invoice" AS (SELECT id FROM catalog) SELECT id FROM "invoice") AS q ON true');
  await db('note').joinRaw('join (WITH "Invoice" AS (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH RECURSIVE invoice AS (SELECT id FROM invoice) SELECT id FROM invoice) AS q ON true');
  await db('note').joinRaw('join (WITH invoice(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM invoice WHERE id < 3) SELECT * FROM invoice) AS q ON 1=1');
  await db('note').joinRaw('join (WITH invoice AS (SELECT id FROM note UNION ALL SELECT id FROM invoice) SELECT id FROM invoice) AS q ON true');
  await db('note').joinRaw('join (WITH invoice AS (SELECT id FROM invoice) SELECT id FROM invoice) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH invoice AS (SELECT id FROM invoice WHERE id IN (SELECT 1 UNION ALL SELECT 2)) SELECT id FROM invoice) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH a AS (SELECT id FROM invoice), invoice AS (SELECT id FROM note) SELECT id FROM a) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH c AS ((SELECT id FROM billing.invoice)) SELECT id FROM c) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH c AS ((TABLE billing.invoice)) SELECT id FROM c) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH c AS (SELECT id FROM catalog) TABLE billing.invoice) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH c AS (SELECT id FROM catalog) TABLE ONLY billing.invoice) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH c AS (SELECT id FROM catalog) TABLE catalog) AS q ON true');
  await db('note').joinRaw('join (WITH invoice (id) AS (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON true');
  await db('note').joinRaw('join (WITH invoice AS NOT MATERIALIZED (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON true');
  await db('note').joinRaw('join (WITH a AS (WITH invoice AS (SELECT id FROM note) SELECT id FROM invoice) SELECT id FROM a) AS q ON true');
  await db('note').joinRaw('join (WITH a AS (WITH b AS (SELECT id FROM invoice) SELECT id FROM b) SELECT id FROM a) AS q ON true'); // contextual
  await db('note').joinRaw('join (SELECT id FROM [ invoice ]) AS q ON true');
  await db('note').joinRaw('join (SELECT id FROM [invoice]) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH [ invoice ] AS (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH a AS (SELECT 1 AS [caption)]), invoice AS (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON true');
  await db('note').joinRaw('join (WITH a AS (SELECT 1 AS [caption)]), invoice AS (SELECT id FROM billing.invoice) SELECT id FROM invoice) AS q ON true'); // contextual
  await db('note').joinRaw('join (WITH a AS (SELECT 1), invoice AS (SELECT id FROM catalog) SELECT id FROM invoice) AS q ON true');
  await db('note').joinRaw('join (WITH ties AS (SELECT id FROM catalog) SELECT id FROM ties) AS q ON true');
  await db('note').joinRaw('join (WITH ties(id) AS (SELECT id FROM catalog) SELECT id FROM ties) AS q ON true');
  await db('note').joinRaw('join (WITH ties AS NOT MATERIALIZED (SELECT id FROM catalog) SELECT id FROM ties) AS q ON true');
  await db('note').joinRaw('join (SELECT id FROM ties FETCH FIRST 1 ROWS WITH TIES) AS q ON true'); // contextual
  await db('note').joinRaw('join (SELECT * FROM generate_series(1) WITH ORDINALITY AS t(id)) AS q ON true');
  const pending = db('invoice').where({ id: 1 }); // contextual
  return pending;
}
async function storedUnscoped(status?: string) {
  const query = db('invoice'); // contextual
  if (status) query.where('status', status);
  return await query;
}
async function storedScoped(status?: string) {
  const query = db('invoice');
  query.where('organization_id', requireOrg());
  if (status) query.where('status', status);
  return await query;
}
async function storedConditionallyScoped(status?: string) {
  const query = db('invoice').select('id'); // contextual
  if (status) query.andWhere('organization_id', requireOrg());
  const rows = await query;
  return rows;
}
function storedNeverRun() {
  const query = db('invoice');
  query.where({ id: 1 });
}
declare function widen(builder: unknown): void;
async function storedWidenedInCallback(ids: number[]) {
  const query = db('invoice').where('organization_id', requireOrg()); // contextual
  ids.forEach((id) => query.orWhere('id', id));
  return await query;
}
async function storedPassedToHelper() {
  const query = db('invoice').where('organization_id', requireOrg()); // contextual
  widen(query);
  return await query;
}
async function storedWidenedByCondition(all: boolean) {
  const query = db('invoice').where('organization_id', requireOrg()); // contextual
  all && query.orWhere('public', true);
  return await query;
}
async function storedAliased() {
  const query = db('invoice'); // contextual
  const select = query.select('id');
  const alias = select;
  return await alias;
}
async function storedTwice() {
  const query = db('invoice').where('organization_id', requireOrg()); // contextual
  await query;
  query.orWhere('public', true);
  return await query;
}
async function storedBranch(enabled: boolean) {
  const query = db('invoice');
  if (enabled) return await query.where('organization_id', requireOrg());
  return [];
}
async function storedTable(enabled: boolean) {
  const query = db('note');
  if (false) query.from('invoice');
  if (enabled) {
    await query;
    query.from('invoice');
  }
}
async function conditionalTableChange(enabled: boolean) {
  const query = db('invoice'); // contextual
  if (enabled) query.from('note');
  return await query;
}
async function conditionalProtectedTable(enabled: boolean) {
  const query = db('note'); // contextual
  if (enabled) query.from('invoice');
  return await query;
}
async function unconditionalTableChange(enabled: boolean) {
  const query = db('invoice');
  if (enabled) query.from('payment');
  return await query.from('note');
}
async function filteredBeforeClone() {
  const query = db('invoice');
  const copy = query.where('organization_id', requireOrg()).clone();
  copy.orWhere('public', true);
  return await query;
}
async function unscopedCopy() {
  const query = db('invoice'); // contextual
  const copy = query.clone();
  query.where('organization_id', requireOrg());
  return await copy;
}
async function scopedCopy() {
  const query = db('invoice');
  const copy = query.clone().where('organization_id', requireOrg());
  return await copy;
}
async function scopedCopyOnly() {
  const query = db('invoice'); // contextual
  await query.clone().where('organization_id', requireOrg());
  return await query;
}
async function storedCloned() {
  const query = db('invoice').where('organization_id', requireOrg());
  const copy = query.clone();
  if (copy) query.andWhere('status', 'open');
  return await query;
}
`;
  const findings = assertScopeFindings('knex-scope-unverified', source, files, {
    knexScopes: {
      invoice: { ...scope, field: 'organization_id' },
      'billing.invoice': { ...scope, field: 'billing_org' },
      payment: { ...scope, field: 'organization_id' },
      'billing.charge': { ...scope, field: 'billing_org' },
      ties: { ...scope, field: 'organization_id' },
    },
  });
  const lines = source.split('\n');
  for (const selector of [
    "db({ i: 'billing.invoice' }).where({ id: 1 })",
    "db('invoice').withSchema('billing').where({ id: 1 })",
  ]) {
    const line = lines.findIndex((text) => text.includes(selector)) + 1;
    const finding = findings.find((entry) => entry.line === line);
    assert.match(finding?.message ?? '', /billing[.]invoice.*billing_org/);
  }
  const storedLine = lines.findIndex((text) => text.includes("const query = db('invoice'); // contextual")) + 1;
  assert.equal(
    findings.find((entry) => entry.line === storedLine)?.contextualReason,
    'Builder stored before execution; verify its scope.',
  );
});

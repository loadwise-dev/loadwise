import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import type { TestContext } from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { lint } from '../helpers.js';
import { libraryTransactionFiles } from './library-transaction-fixtures.js';
import type { Finding } from '../../../lib/shared/types.js';

function escapes(source: string, files: Record<string, string> = {}): Finding[] {
  return lint(source, { ...libraryTransactionFiles, ...files }).filter(
    (finding: Finding) => finding.ruleId === 'orm-transaction-client-escape',
  );
}

// The lines that carry a trailing `// report` marker.
function reportLines(source: string): number[] {
  return source.split('\n').flatMap((line, index) => (line.trimEnd().endsWith('// report') ? [index + 1] : []));
}

function assertReports(source: string, files?: Record<string, string>): Finding[] {
  const findings = escapes(source, files);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    reportLines(source),
  );
  return findings;
}

test('reports a Knex write through the outer handle inside knex.transaction', () => {
  const [finding] = assertReports(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      await knex.transaction(async (trx) => {
        await trx('orders').insert(row);
        await knex('audit').insert(row); // report
        await knex('audit').insert(row).transacting(trx);
        await knex('audit').where({ id: 1 });
      });
      await knex('audit').insert(row);
    }`);
  assert.match(finding.message, /Knex transaction/);
  assert.match(finding.message, /transacting\(trx\)/);
});

test('reports a write between knex.transaction() and commit() but not after it', () => {
  assertReports(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      const trx = await knex.transaction();
      await trx('orders').insert(row);
      await knex('audit').insert(row); // report
      await trx.commit();
      await knex('audit').insert(row);
    }`);
});

test('ignores a write through a different Knex instance', () => {
  assertReports(`import { knex as connect } from 'knex';
    const knex = connect({}), reporting = connect({});
    export async function run(row: object) {
      await knex.transaction(async (trx) => {
        await trx('orders').insert(row);
        await reporting('audit').insert(row);
      });
    }`);
});

test('reports an Objection query without the transaction', () => {
  assertReports(`import { Model } from 'objection';
    class Person extends Model {}
    export async function run(row: object) {
      await Person.transaction(async (trx) => {
        await Person.query(trx).insert(row);
        await Person.query().patch(row); // report
        await Person.query().findById(1);
      });
    }`);
});

test('reports a Drizzle write on db inside db.transaction and not on tx', () => {
  assertReports(`import { PgDatabase } from 'drizzle-orm';
    declare const db: PgDatabase;
    declare const users: unknown;
    export async function run(row: object) {
      await db.transaction(async (tx) => {
        await tx.insert(users).values(row);
        await db.insert(users).values(row); // report
      });
    }`);
});

test('reports a Kysely write on db inside transaction().execute()', () => {
  assertReports(`import { Kysely } from 'kysely';
    declare const db: Kysely<unknown>;
    export async function run(row: object) {
      await db.transaction().execute(async (trx) => {
        await trx.insertInto('orders').values(row).execute();
        await db.insertInto('audit').values(row).execute(); // report
      });
    }`);
});

test('reports a Sequelize model write without the transaction option', () => {
  const source = `import { Model, Sequelize } from 'sequelize';
    import { Order } from './models';
    declare const sequelize: Sequelize;
    export async function run(row: object, options: object) {
      await sequelize.transaction(async (t) => {
        await Order.create(row, { transaction: t });
        await Order.create(row); // report
        await Order.destroy({ where: { id: 1 } }); // report
        await Order.create(row, options);
      });
      const t = await sequelize.transaction();
      await Order.create(row); // report
      await t.commit();
    }`;
  assertReports(source, { 'models.ts': `import { Model } from 'sequelize'; export class Order extends Model {}` });
});

test('stays quiet for Sequelize when the project enables CLS', () => {
  const source = `import { Sequelize } from 'sequelize';
    import { Order } from './models';
    declare const sequelize: Sequelize;
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row);
      });
    }`;
  assertReports(source, {
    'models.ts': `import { Model, Sequelize } from 'sequelize'; Sequelize.useCLS({}); export class Order extends Model {}`,
  });
});

test('Sequelize CLS requires the setter to belong to the package class', () => {
  assertReports(
    `import { Model, Sequelize } from 'sequelize';
      import './settings';
      class Order extends Model {}
      declare const sequelize: Sequelize;
      export async function run(row: object) {
        await sequelize.transaction(async () => {
          await Order.create(row); // report
        });
      }`,
    {
      // Loaded at startup, but its useCLS belongs to a local object, not the Sequelize class.
      'settings.ts': `const elsewhere = { useCLS(value: object) { return value; } };
        elsewhere.useCLS({});`,
    },
  );
});

test('reports a Mongoose write without the session and not a bound one', () => {
  assertReports(`import { connection, model } from 'mongoose';
    import type { ClientSession } from 'mongodb';
    const Order = model('Order');
    declare const session: ClientSession;
    export async function run(row: object) {
      await connection.transaction(async (session) => {
        await Order.create(row, { session });
        await Order.updateOne({ id: 1 }, row).session(session);
        await Order.updateOne({ id: 1 }, row); // report
      });
      await session.withTransaction(async () => {
        await Order.create(row, { session });
        await Order.create(row); // report
      });
    }`);
});

test('stays quiet for Mongoose models but not driver writes when transactionAsyncLocalStorage is on', () => {
  assertReports(`import { connection, model, set } from 'mongoose';
    import { Db } from 'mongodb';
    declare const db: Db;
    const Order = model('Order');
    const audit = db.collection('audit');
    set('transactionAsyncLocalStorage', true);
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row);
        await audit.insertOne(row); // report
      });
    }`);
});

test('Mongoose routing requires a call to the package setting API', () => {
  const run = (marker: string) => `import { connection, model } from 'mongoose';
    import './settings';
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row);${marker}
      });
    }`;
  assertReports(run(' // report'), {
    'settings.ts': `const settings = new Map<string, unknown>();
      settings.set('transactionAsyncLocalStorage', true);
      export { settings };`,
  });
  assertReports(run(' // report'), {
    'settings.ts': `export const settings = { transactionAsyncLocalStorage: true };`,
  });
  assertReports(run(''), {
    'settings.ts': `import * as mongoose from 'mongoose';
      mongoose.set({ transactionAsyncLocalStorage: true });`,
  });
  assertReports(run(' // report'), {
    'settings.ts': `import * as mongoose from 'mongoose';
      mongoose.set({ transactionAsyncLocalStorage: false });`,
  });
  for (const enabled of [true, false]) {
    const marker = enabled ? '' : ' // report';
    assertReports(run(marker), {
      'settings.ts': `import * as mongoose from 'mongoose';
        const transactionAsyncLocalStorage = ${enabled};
        mongoose.set({ transactionAsyncLocalStorage });`,
    });
  }
  for (const setting of ['{ transactionAsyncLocalStorage: enabled }', "'transactionAsyncLocalStorage', enabled"]) {
    assertReports(run(' // report'), {
      'settings.ts': `import { set } from 'mongoose';
        const disabled = false;
        const baseline = disabled;
        const enabled = baseline;
        set(${setting});`,
    });
  }
});

test('reports a write in an unmanaged Knex transaction opened with options', () => {
  assertReports(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(row: object) {
      const trx = await knex.transaction({ isolationLevel: 'serializable' });
      await knex('audit').insert(row); // report
      await trx.commit();
    }`);
});

test('reports a MongoDB driver write without the session', () => {
  assertReports(`import { ClientSession, Db } from 'mongodb';
    declare const db: Db;
    const orders = db.collection('orders');
    export async function run(session: ClientSession, row: object) {
      await session.withTransaction(async (session) => {
        await orders.insertOne(row, { session });
        await orders.insertOne(row); // report
      });
    }`);
});

test('reports a pg pool write between BEGIN and COMMIT on a client', () => {
  assertReports(`import { Pool } from 'pg';
    const pool = new Pool();
    export async function run() {
      const client = await pool.connect();
      await client.query('BEGIN');
      await client.query('INSERT INTO orders VALUES (1)');
      await pool.query('INSERT INTO audit VALUES (1)'); // report
      await pool.query('SELECT 1');
      await client.query('COMMIT');
      await pool.query('INSERT INTO audit VALUES (2)');
    }`);
});

test('reports a mysql2 pool write between beginTransaction() and commit()', () => {
  assertReports(`import { Pool } from 'mysql2/promise';
    declare const pool: Pool;
    export async function run() {
      const conn = await pool.getConnection();
      await conn.beginTransaction();
      await conn.execute('UPDATE orders SET paid = 1');
      await pool.execute('UPDATE audit SET seen = 1'); // report
      await conn.commit();
      await pool.query('UPDATE audit SET seen = 2');
    }`);
});

test('reports a postgres.js write through the outer sql inside sql.begin', () => {
  assertReports(`import postgres from 'postgres';
    const sql = postgres();
    export async function run(id: number) {
      await sql.begin(async (tx) => {
        await tx\`insert into orders values (\${id})\`;
        await sql\`insert into audit values (\${id})\`; // report
        await sql\`select 1\`;
      });
      await sql.begin(async (sql) => {
        await sql\`insert into audit values (\${id})\`;
      });
    }`);
});

test('ignores a write from another library inside the transaction', () => {
  assertReports(`import { knex as connect } from 'knex';
    import { model } from 'mongoose';
    const knex = connect({});
    const Audit = model('Audit');
    export async function run(row: object) {
      await knex.transaction(async (trx) => {
        await trx('orders').insert(row);
        await Audit.create(row);
      });
    }`);
});

test('ignores a Kysely query that is only compiled inside the transaction', () => {
  assertReports(
    `import { Kysely } from 'kysely';
    declare const db: Kysely<unknown>;
    export async function run(row: object) {
      await db.transaction().execute(async (trx) => {
        await db.insertInto('audit').values(row).compile();
        await db.insertInto('audit').values(row).execute(); // report
      });
    }`,
    {
      'node_modules/kysely/index.d.ts': `
        export class InsertQueryBuilder {
          values(row: object): InsertQueryBuilder;
          execute(): Promise<unknown>;
          compile(): { sql: string };
        }
        export class Kysely<DB> {
          insertInto(table: string): InsertQueryBuilder;
          transaction(): TransactionBuilder<DB>;
        }
        export class Transaction<DB> extends Kysely<DB> {}
        export class TransactionBuilder<DB> { execute<T>(callback: (trx: Transaction<DB>) => Promise<T>): Promise<T> }
      `,
    },
  );
});

test('ignores a write through a local that rebinds the outer handle name to the transaction', () => {
  assertReports(`import { PgDatabase } from 'drizzle-orm';
    declare const db: PgDatabase;
    declare const users: unknown;
    export async function run(row: object) {
      await db.transaction(async (tx) => {
        const db = tx;
        await db.insert(users).values(row);
      });
    }`);
});

test('requires a proven effective Mongoose routing setting', () => {
  const run = (setting: string) => `import { connection, model, set } from 'mongoose';
    declare const enabled: boolean;
    ${setting}
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row); // report
      });
    }`;
  assertReports(run("set('transactionAsyncLocalStorage', true); set('transactionAsyncLocalStorage', false);"));
  assertReports(run("if (enabled) set('transactionAsyncLocalStorage', true);"));
  assertReports(run("set('transactionAsyncLocalStorage', enabled);"));
  assertReports(
    run("set('transactionAsyncLocalStorage', true);").replace(
      "import { connection, model, set } from 'mongoose';",
      "import { connection, model, set } from 'mongoose';\n    import './override';",
    ),
    {
      'override.ts': "import { set } from 'mongoose'; set('transactionAsyncLocalStorage', false);",
    },
  );
  assertReports(
    run("set('transactionAsyncLocalStorage', false); set('transactionAsyncLocalStorage', true);").replace(
      ' // report',
      '',
    ),
  );
  assertReports(
    run("set('transactionAsyncLocalStorage', true); if (enabled) set('transactionAsyncLocalStorage', false);"),
  );
});

test('conditional or uncalled Sequelize CLS setup does not suppress escape findings', () => {
  const source = `import { Model, Sequelize } from 'sequelize';
    declare const sequelize: Sequelize;
    declare const enabled: boolean;
    CONFIGURE
    class Order extends Model {}
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row); // report
      });
    }`;
  for (const setup of ['if (enabled) Sequelize.useCLS({});', 'function configure() { Sequelize.useCLS({}); }']) {
    assertReports(source.replace('CONFIGURE', setup));
  }
});

test('empty computed options cannot bind an ORM write', () => {
  assertReports(`import { Model, Sequelize } from 'sequelize';
    declare const sequelize: Sequelize;
    class Order extends Model {}
    export async function run(key: string, row: object) {
      await sequelize.transaction(async (transaction) => {
        await Order.create(row, { [key]: undefined }); // report
        await Order.create(row, { [key]: null }); // report
        await Order.create(row, { [key]: transaction });
      });
    }`);
});

test('checks the final value of a binding option after a computed literal override', () => {
  assertReports(`import { Model, Sequelize } from 'sequelize';
    class Order extends Model {}
    declare const sequelize: Sequelize;
    export async function run(row: object) {
      await sequelize.transaction(async (transaction) => {
        await Order.create(row, { transaction: {}, ['transaction']: undefined }); // report
        await Order.create(row, { transaction: {}, ...{ ['transaction']: null } }); // report
        await Order.create(row, { transaction: '', ['transaction']: transaction });
      });
    }`);
});

test('unloaded Mongoose or Sequelize routing setup does not suppress escape findings', () => {
  assertReports(
    `import { connection, model } from 'mongoose';
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row); // report
      });
    }`,
    {
      'unused-mongoose-setup.ts': "import { set } from 'mongoose'; set('transactionAsyncLocalStorage', true);",
    },
  );
  assertReports(
    `import { Model, Sequelize } from 'sequelize';
    class Order extends Model {}
    declare const sequelize: Sequelize;
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row); // report
      });
    }`,
    {
      'unused-cls-setup.ts': "import { Sequelize } from 'sequelize'; Sequelize.useCLS({});",
    },
  );
});

test('routing setup runs from a void expression or a top-level initializer', () => {
  // Both statements execute while the module loads, exactly like a bare call statement.
  const mongooseSource = (setup: string) => `import { connection, model, set } from 'mongoose';
    ${setup}
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row);
      });
    }`;
  for (const setup of [
    `void set('transactionAsyncLocalStorage', true);`,
    `const ignored = set('transactionAsyncLocalStorage', true);`,
  ])
    assertReports(mongooseSource(setup));
  const sequelizeSource = (setup: string) => `import { Model, Sequelize } from 'sequelize';
    class Order extends Model {}
    declare const sequelize: Sequelize;
    ${setup}
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row);
      });
    }`;
  for (const setup of [`void Sequelize.useCLS({});`, `const ignored = Sequelize.useCLS({});`])
    assertReports(sequelizeSource(setup));
});

test('routing setup must load on every entry that starts a shared transaction module', () => {
  const source = `import { Model, Sequelize } from 'sequelize';
    class Order extends Model {}
    declare const sequelize: Sequelize;
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row); // report
      });
    }`;
  const setup = { 'settings.ts': `import { Sequelize } from 'sequelize'; Sequelize.useCLS({});` };
  // One entry enables CLS and another starts the same module without it.
  assertReports(source, {
    ...setup,
    'app-with-cls.ts': `import './settings'; import './main';`,
    'app-without-cls.ts': `import './main';`,
  });
  // The only entry that loads the module enables CLS.
  assertReports(source.replace(' // report', ''), {
    ...setup,
    'app-with-cls.ts': `import './settings'; import './main';`,
  });
});

test('each startup path can prove Sequelize CLS in its own setup module', () => {
  const source = `import { Model, Sequelize } from 'sequelize';
    class Order extends Model {}
    declare const sequelize: Sequelize;
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row);
      });
    }`;
  const setup = (name: string) => ({
    [name]: `import { Sequelize } from 'sequelize'; Sequelize.useCLS({});`,
  });
  // Every entry loads its own setup module, so every startup path enables CLS.
  assertReports(source, {
    ...setup('settings-a.ts'),
    ...setup('settings-b.ts'),
    'app-a.ts': `import './settings-a'; import './main';`,
    'app-b.ts': `import './settings-b'; import './main';`,
  });
  // A path without a setup module still reports.
  assertReports(source.replace('await Order.create(row);', 'await Order.create(row); // report'), {
    ...setup('settings-a.ts'),
    'app-a.ts': `import './settings-a'; import './main';`,
    'app-b.ts': `import './main';`,
  });
});

test('module-loading setup only counts when it runs at startup through the real require binding', () => {
  const source = (loader: string) => `import { Model, Sequelize } from 'sequelize';
    class Order extends Model {}
    declare const sequelize: Sequelize;
    ${loader}
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row); // report
      });
    }`;
  const setup = { 'cls-setup.ts': `import { Sequelize } from 'sequelize'; Sequelize.useCLS({});` };
  for (const loader of [
    `function setup() { require('./cls-setup'); }`,
    `declare const enabled: boolean; if (enabled) require('./cls-setup');`,
    `const require = (name: string) => name; require('./cls-setup');`,
  ]) {
    assertReports(source(loader), setup);
  }
  assertReports(source(`require('./cls-setup');`).replace(' // report', ''), setup);
  for (const [runtime, typed] of [
    ['js', 'ts'],
    ['mjs', 'mts'],
    ['cjs', 'cts'],
  ]) {
    assertReports(source(`require('./cls-setup.${runtime}');`).replace(' // report', ''), {
      [`cls-setup.${typed}`]: setup['cls-setup.ts'],
    });
  }
});

test('a test entry adds no runtime path that has to load routing setup', (context: TestContext) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-routing-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true, maxRetries: 5 }));
  const files: Record<string, string> = {
    'package.json': '{"name":"routing-fixture"}',
    'src/service.ts': `import { Model, Sequelize } from 'sequelize';
      class Order extends Model {}
      declare const sequelize: Sequelize;
      export async function run(row: object) {
        await sequelize.transaction(async () => {
          await Order.create(row);
        });
      }`,
    'src/settings.ts': `import { Sequelize } from 'sequelize'; Sequelize.useCLS({});`,
    'src/app.ts': `import './settings';\nimport './service';`,
    'src/worker.ts': `import './service';`,
    'test/service.test.ts': `import '../src/service';`,
    'node_modules/sequelize/index.d.ts': libraryTransactionFiles['node_modules/sequelize/index.d.ts'],
    'node_modules/mongodb/index.d.ts': libraryTransactionFiles['node_modules/mongodb/index.d.ts'],
  };
  for (const [name, text] of Object.entries(files)) {
    const filename = path.join(root, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, text);
  }
  const analyzeWith = (entries: string[]): number => {
    const program = ts.createProgram(
      entries.map((name) => path.join(root, name)),
      { types: [], module: ts.ModuleKind.CommonJS, moduleResolution: ts.ModuleResolutionKind.Node10 },
    );
    const sourceFile = program.getSourceFile(path.join(root, 'src/service.ts'));
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === 'orm-transaction-client-escape')
      .length;
  };
  // The test entry is not a runtime path, so the routed app entry proves the setting.
  assert.equal(analyzeWith(['src/app.ts', 'test/service.test.ts']), 0);
  // A second production entry starts the module without routing, so the write can still escape.
  assert.equal(analyzeWith(['src/app.ts', 'src/worker.ts', 'test/service.test.ts']), 1);
  // No production entry reaches the module: test-only setup is no proof of the startup configuration.
  assert.equal(analyzeWith(['test/service.test.ts']), 1);
});

test('does not attribute work in an uncalled local helper to the transaction', () => {
  assertReports(`import { connection, model } from 'mongoose';
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        async function write() {
          await Order.create(row);
        }
        let update = async () => {
          await Order.create(row);
        };
        await Promise.resolve(1);
      });
    }`);
  // A helper the callback calls still runs inside the transaction.
  assertReports(`import { connection, model } from 'mongoose';
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        async function write() {
          await Order.create(row); // report
        }
        await write();
      });
    }`);
});

test('reports a write when a later chain step clears the session or transaction binding', () => {
  assertReports(`import { connection, model } from 'mongoose';
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async (session) => {
        await Order.updateOne({ id: 1 }, row).session(session).session(null); // report
        await Order.updateOne({ id: 1 }, row).session(null).session(session);
      });
    }`);
});

test('treats ambient global undefined as empty even when its declaration is resolved', () => {
  assertReports(
    `import { Model, Sequelize } from 'sequelize';
    class Order extends Model {}
    declare const sequelize: Sequelize;
    export async function run(row: object) {
      await sequelize.transaction(async () => {
        await Order.create(row, { transaction: undefined }); // report
      });
    }`,
    {
      'node_modules/@types/globals/index.d.ts': 'declare var undefined: undefined;',
    },
  );
});

test('analyzes all invocation contexts of a named callback across multiple transaction handles', () => {
  assertReports(`import { knex as connect } from 'knex';
    const db1 = connect({});
    const db2 = connect({});
    export async function run(row: object) {
      async function work() {
        await db2('audit').insert(row); // report
      }
      await db1.transaction(work);
      await db2.transaction(work);
    }`);
});

test('keeps the outer transaction of a named callback declared before the transaction starts', () => {
  // The callback body is declared before the transaction opens, but it runs inside it: a write on the
  // outer handle stays inside, and only the root-handle write escapes.
  assertReports(`import { knex as connect, Knex } from 'knex';
    const knex = connect({});
    declare const row: object;
    let trx: Knex.Transaction;
    const work = async (savepoint: Knex.Transaction) => {
      await trx('audit').insert(row);
      await savepoint('audit').insert(row);
      await knex('audit').insert(row); // report
    };
    export async function run() {
      trx = await knex.transaction();
      await trx.transaction(work);
      await trx.commit();
    }`);
});

test('reanchors nested named transaction callbacks at each invocation', () => {
  assertReports(`import { knex as connect, Knex } from 'knex';
    const knex = connect({});
    declare const row: object;
    let trx: Knex.Transaction;
    async function work(savepoint: Knex.Transaction) {
      await savepoint.transaction(async (nested) => {
        await trx('audit').insert(row);
        await knex('audit').insert(row); // report
      });
    }
    export async function run() {
      trx = await knex.transaction();
      await trx.transaction(work);
      await trx.commit();
    }`);
});

test('does not treat a transaction binding used as a computed element-access key as bound', () => {
  assertReports(`import { knex as connect } from 'knex';
    const knex = connect({});
    export async function run(payload: Record<string, object>) {
      await knex.transaction(async (trx) => {
        await knex('audit').insert(payload[trx as unknown as string]); // report
      });
    }`);
});

test('a computed setting name cannot preserve a proven enabled value', () => {
  assertReports(
    `import { connection, model } from 'mongoose';
    import './settings';
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row); // report
      });
    }`,
    {
      'settings.ts': `import * as mongoose from 'mongoose';
        const key = 'transactionAsyncLocalStorage';
        mongoose.set('transactionAsyncLocalStorage', true);
        mongoose.set(key, false);`,
    },
  );
});

test('type-only imports and re-exports do not count as startup loads', () => {
  const settings = {
    'settings.ts': `import { set } from 'mongoose';
      set('transactionAsyncLocalStorage', true);
      export interface Config { value: number }`,
  };
  assertReports(
    `import { connection, model } from 'mongoose';
    import { type Config } from './settings';
    declare const config: Config;
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row); // report
      });
      return config;
    }`,
    settings,
  );
  assertReports(
    `import { connection, model } from 'mongoose';
    export { type Config } from './settings';
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row); // report
      });
    }`,
    settings,
  );
});

test('imports used only in type positions do not count as startup loads', () => {
  const loading = (declaration: string) => ({
    'settings.ts': `import { set } from 'mongoose';
      set('transactionAsyncLocalStorage', true);
      ${declaration}`,
  });
  const source = `import { connection, model } from 'mongoose';
    import { Config } from './settings';
    declare const config: Config;
    const Order = model('Order');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row); // report
      });
      return config;
    }`;
  // An interface is erased at emit; a class used only as a type is erased with it.
  assertReports(source, loading('export interface Config { value: number }'));
  assertReports(source, loading('export class Config { value = 1 }'));
  const namespace = source.replace('{ Config }', '* as settings').replace(': Config', ': settings.nested.Config');
  const nested = loading('export namespace nested { export class Config { value = 1 } }');
  assertReports(namespace, nested);
  assertReports(
    namespace
      .replace('declare const config: settings.nested.Config;', 'const config = new settings.nested.Config();')
      .replace(' // report', ''),
    nested,
  );
});

test('awaited startup dynamic imports count as startup loads', () => {
  const settings = {
    'settings.ts': `import { set } from 'mongoose'; set('transactionAsyncLocalStorage', true);`,
  };
  for (const loader of [
    `await import('./settings');`,
    `const loaded = await import('./settings'); void loaded;`,
    `void import('./settings');`,
  ]) {
    assertReports(
      `import { connection, model } from 'mongoose';
      const Order = model('Order');
      ${loader}
      export async function run(row: object) {
        await connection.transaction(async () => {
          await Order.create(row);
        });
      }`,
      settings,
    );
  }
});

test('test-only startup paths do not prove routing', (context: TestContext) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-routing-test-only-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true, maxRetries: 5 }));
  const files: Record<string, string> = {
    'package.json': '{"name":"routing-test-only-fixture"}',
    'src/service.ts': `import { Model, Sequelize } from 'sequelize';
      class Order extends Model {}
      declare const sequelize: Sequelize;
      export async function run(row: object) {
        await sequelize.transaction(async () => {
          await Order.create(row);
        });
      }`,
    'src/settings.ts': `import { Sequelize } from 'sequelize'; Sequelize.useCLS({});`,
    'test/service.test.ts': `import '../src/service'; import '../src/settings';`,
    'node_modules/sequelize/index.d.ts': libraryTransactionFiles['node_modules/sequelize/index.d.ts'],
    'node_modules/mongodb/index.d.ts': libraryTransactionFiles['node_modules/mongodb/index.d.ts'],
  };
  for (const [name, text] of Object.entries(files)) {
    const filename = path.join(root, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, text);
  }
  const program = ts.createProgram([path.join(root, 'test/service.test.ts')], {
    types: [],
    module: ts.ModuleKind.CommonJS,
    moduleResolution: ts.ModuleResolutionKind.Node10,
  });
  const sourceFile = program.getSourceFile(path.join(root, 'src/service.ts'));
  assert.ok(sourceFile);
  // Only a test entry reaches the module, so its setup cannot prove the startup configuration.
  assert.equal(
    analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === 'orm-transaction-client-escape').length,
    1,
  );
});

test('every startup entry evaluates its own Mongoose setting closure', (context: TestContext) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-routing-entries-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true, maxRetries: 5 }));
  const files: Record<string, string> = {
    'package.json': '{"name":"routing-entries-fixture"}',
    'src/service.ts': `import { connection, model } from 'mongoose';
      const Order = model('Order');
      export async function run(row: object) {
        await connection.transaction(async () => {
          await Order.create(row);
        });
      }`,
    'src/bootstrap.ts': `import { set } from 'mongoose'; set('transactionAsyncLocalStorage', true);`,
    'src/disable.ts': `import { set } from 'mongoose'; set('transactionAsyncLocalStorage', false);`,
    'src/app.ts': `import './bootstrap';\nimport './service';`,
    'src/worker.ts': `import './bootstrap';\nimport './disable';\nimport './service';`,
    'node_modules/mongoose/index.d.ts': libraryTransactionFiles['node_modules/mongoose/index.d.ts'],
    'node_modules/mongodb/index.d.ts': libraryTransactionFiles['node_modules/mongodb/index.d.ts'],
  };
  for (const [name, text] of Object.entries(files)) {
    const filename = path.join(root, name);
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    fs.writeFileSync(filename, text);
  }
  const analyzeWith = (entries: string[]): number => {
    const program = ts.createProgram(
      entries.map((name) => path.join(root, name)),
      { types: [], module: ts.ModuleKind.CommonJS, moduleResolution: ts.ModuleResolutionKind.Node10 },
    );
    const sourceFile = program.getSourceFile(path.join(root, 'src/service.ts'));
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === 'orm-transaction-client-escape')
      .length;
  };
  // The shared bootstrap enables routing on every entry.
  assert.equal(analyzeWith(['src/app.ts']), 0);
  // The worker loads a later module that disables it: the shared enable does not prove the worker.
  assert.equal(analyzeWith(['src/app.ts', 'src/worker.ts']), 1);
});

test('a separately constructed Mongoose instance is not routed by the default setting', () => {
  assertReports(`import { Mongoose, connection, model, set } from 'mongoose';
    set('transactionAsyncLocalStorage', true);
    const Order = model('Order');
    const custom = new Mongoose();
    const CustomOrder = custom.model('CustomOrder');
    export async function run(row: object) {
      await connection.transaction(async () => {
        await Order.create(row);
      });
      await custom.connection.transaction(async () => {
        await CustomOrder.updateOne({ id: 1 }, row); // report
      });
    }`);
});

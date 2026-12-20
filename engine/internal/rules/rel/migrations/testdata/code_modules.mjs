// Migration modules for the code extraction cases: each ORM's builders, raw SQL calls, template literals, chained
// builders, conditionals, helpers, transactions, non-ASCII names and CRLF line endings.
const typeorm = `import { MigrationInterface, QueryRunner, Table, TableColumn, TableIndex } from 'typeorm';

const TABLE = 'café';
const COLUMN_SQL = \`ALTER TABLE "ünï" ADD COLUMN "naïve" text NOT NULL DEFAULT now()\`;

export class Añadir1700000000000 implements MigrationInterface {
  name = 'Añadir1700000000000';

  public async up(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.query(\`CREATE INDEX "idx_😀" ON "\${TABLE}" ("é")\`);
    await queryRunner.query(COLUMN_SQL);
    await queryRunner.query('ALTER TABLE "x" ' + 'DROP COLUMN "ü"');
    await queryRunner.query("ALTER TABLE \\"it's\\" DROP COLUMN \\"q\\"\\n");
    if (process.env.FLAG) {
      await queryRunner.query(\`ALTER TABLE "t" ALTER COLUMN "c" SET NOT NULL\`);
    } else {
      await queryRunner.addColumn('orders', new TableColumn({ name: 'note', type: 'text', isNullable: false, default: "'x'" }));
    }
    await queryRunner.createIndex('orders', new TableIndex({ name: 'idx', columnNames: ['a'], isConcurrent: true }));
    await queryRunner.createIndices('orders', [new TableIndex({ name: 'b', isConcurrent: true }), new TableIndex({ name: 'c' })]);
    await queryRunner.dropIndices('orders', [new TableIndex({ name: 'a', isConcurrent: true }), 'b']);
    await queryRunner.dropIndex(new Table({ name: 'tabla' }), 'idx_old');
    await queryRunner.addColumns('orders', [
      new TableColumn({ name: 'gen', type: 'uuid', isGenerated: true, generationStrategy: 'uuid' }),
      new TableColumn({ name: 'serial', type: 'int', isGenerated: true, isPrimary: true }),
      someColumn,
    ]);
    await queryRunner.createForeignKey('orders', fk);
    await queryRunner.createUniqueConstraints('orders', []);
    await queryRunner.renameColumn('orders', 'a', 'b');
    await queryRunner.renameTable('orders', 'pedidos');
    await queryRunner.changeColumn('orders', 'a', col);
    await queryRunner.dropColumn('orders', 'legacy');
    await queryRunner.dropColumns('orders', ['x', 'y']);
    await queryRunner.createTable(new Table({ name: 'nuevo' }), true);
    await queryRunner.dropTable('viejo');
    await this.helper(queryRunner, 'ALTER TABLE "h" DROP COLUMN "z"');
    await this.helper(queryRunner, \`ALTER TABLE "\${TABLE}" RENAME COLUMN "a" TO "b"\`);
    await queryRunner.manager.transaction(async (manager) => {
      await manager.query('UPDATE t SET a = 1');
    });
    await queryRunner.query(\`SELECT \${dynamic} FROM t\`);
    await queryRunner.query(\`\${only}\`);
    await queryRunner.query(\`ALTER TABLE "t"
      ADD COLUMN "multi" int NOT NULL,
      ADD CONSTRAINT "fk" FOREIGN KEY ("multi") REFERENCES "o" ("id")\`);
    await queryRunner.query('SELEC broken');
  }

  private async helper(runner: QueryRunner, sql: string) {
    await runner.query(sql);
  }

  public async down(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.query('DROP TABLE x');
  }
}
`;

const typeormNoTransaction = `import { MigrationInterface, QueryRunner } from 'typeorm';

export class Concurrent1700000000001 implements MigrationInterface {
  transaction = false as const;

  async up(queryRunner: QueryRunner) {
    await queryRunner.query('CREATE INDEX CONCURRENTLY "i" ON "t" ("a")');
  }
}
`;

const knexJs = `exports.config = { transaction: false };

const ADD = 'ALTER TABLE "a" ADD COLUMN "b" int';

function addIndex(db, name) {
  return db.raw(\`CREATE INDEX "\${name}" ON "t" ("c")\`);
}

exports.up = async function (knex) {
  await knex.schema.createTable('üsers', (t) => {
    t.increments('id');
    t.string('nämé').notNullable().defaultTo('x');
    t.timestamp('at').defaultTo(knex.fn.now());
    t.integer('org').references('orgs.id').index();
    t.uuid('u').primary().defaultTo(knex.raw('gen_random_uuid()'));
  });
  await knex.schema.alterTable('orders', function (table) {
    table.string('a').alter().notNullable().unique();
    table.dropColumn('b', 'c');
    table.renameColumn('d', 'e');
    table.dropNullable('f');
    table.dropIndex(['g'], 'idx_g');
    table.setNullable('h');
    table.timestamps();
    table.index(['i']);
    table.foreign('j');
    table.text(dynamicName);
  });
  await knex.schema.renameTable('a', 'b').dropTableIfExists('c');
  await knex.raw(\`CREATE INDEX CONCURRENTLY "idx_é" ON "t" ("😀")\`);
  await knex.raw(ADD);
  await addIndex(knex, 'helper_idx');
  await knex.transaction(async (trx) => {
    await trx.raw('UPDATE t SET a = 1');
    await trx.schema.createTableIfNotExists('z', () => {});
    await trx.transaction(async (inner) => {
      await inner.raw('UPDATE t SET a = 2');
    });
  });
  if (cond) await knex.schema.dropTable('cond');
  else await knex.schema.table('other', (t) => t.bigIncrements('n'));
};

exports.down = async function (knex) {
  await knex.schema.dropTable('üsers');
};
`;

const knexTs = `import type { Knex } from 'knex';

export const config = { transaction: false };

export async function up(knex: Knex): Promise<void> {\r
  await knex.schema.alterTable('t', (table) => {\r
    table.integer('n').notNullable();\r
  });\r
  await knex.raw(\`ALTER TABLE "t"\r
    ALTER COLUMN "n" SET NOT NULL\`);\r
}\r
`;

const knexCommonJs = `const config = { transaction: false };
module.exports = {
  config,
  async up(knex) {
    await knex.schema.createTable('x', (t) => { t.string('y'); });
  },
};
`;

const sequelize = `'use strict';
module.exports = {
  async up(queryInterface, Sequelize) {
    await queryInterface.createTable('ñ', { id: { type: Sequelize.INTEGER, primaryKey: true, autoIncrement: true } });
    await queryInterface.addColumn('users', 'émail', { type: Sequelize.STRING, allowNull: false, defaultValue: Sequelize.literal('now()') });
    await queryInterface.addColumn('users', 'uuid', { type: Sequelize.UUID, defaultValue: Sequelize.UUIDV4 });
    await queryInterface.addColumn('users', 'dyn', attributes);
    await queryInterface.addIndex('users', ['a'], { concurrently: true });
    await queryInterface.removeIndex('users', 'idx');
    await queryInterface.changeColumn('users', 'a', { type: Sequelize.TEXT, allowNull: false });
    await queryInterface.changeColumn('users', 'b', { type: Sequelize.TEXT });
    await queryInterface.addConstraint('users', { type: 'FOREIGN KEY', fields: ['org'] });
    await queryInterface.addConstraint('users', { fields: ['x'] });
    await queryInterface.bulkInsert('users', []);
    await queryInterface.sequelize.query(\`ALTER TABLE "ü" ADD COLUMN "é" int NOT NULL\`);
    await queryInterface.sequelize.transaction(async (transaction) => {
      await queryInterface.renameColumn('a', 'b', 'c', { transaction });
    });
    await queryInterface.addColumn({ tableName: 'schemaful', schema: 's' }, 'c', { type: Sequelize.DATE, defaultValue: Sequelize.fn('now') });
    await queryInterface.addColumn('t', 'd', { defaultValue: Sequelize.NOW });
    await queryInterface.removeColumn('t', 'old');
    await queryInterface.renameTable('t', 'u');
    await queryInterface.dropTable('gone');
  },
  async down(queryInterface) {
    await queryInterface.dropTable('ñ');
  },
};
`;

const mikroOrm = `import { Migration } from '@mikro-orm/migrations';

export class Migration20240101 extends Migration {
  async up(): Promise<void> {
    this.addSql('alter table "ü" add column "é" text not null;');
    this.addSql(\`create index "i" on "t" ("a");\`);
    this.execute('alter table "t" drop column "z";');
  }

  isTransactional(): boolean {
    return false;
  }
}
`;

export const codeModules = [
  ['typeorm/unicode', 'migrations/1700000000000-Añadir.ts', typeorm, ['postgres', 'mysql']],
  ['typeorm/no-transaction', 'migrations/1700000000001-Concurrent.ts', typeormNoTransaction, ['postgres']],
  ['knex/js', 'migrations/20260101_ü.js', knexJs, ['postgres', 'sqlite']],
  ['knex/ts-crlf', 'migrations/20260102_crlf.ts', knexTs, ['postgres']],
  ['knex/commonjs-config', 'migrations/20260103.cjs', knexCommonJs, ['postgres']],
  ['sequelize/unicode', 'migrations/20260101-ñ.js', sequelize, ['postgres', 'mysql']],
  ['mikro-orm/not-transactional', 'src/migrations/Migration20240101.ts', mikroOrm, ['postgres']],
];

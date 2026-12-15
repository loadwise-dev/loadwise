// PostgreSQL >= 12 migration rules. Each finding reads: observation, fix (snippets in backticks),
// caveat.

import { containsPlaceholder, createFinding } from './operations.js';
import { operationsWithoutLockTimeout } from './postgres-lock-timeout.js';
import { attachedSubtreeWasCreatedInTransaction, tableHistoryInCurrentTransaction } from './postgres-table-history.js';
import {
  createPostgresRegistry,
  hasValidatedNotNullCheck,
  postgresTableIdentity,
  resolveDroppedIndexTable,
  recordOperation,
} from './postgres-registry.js';
import { notNullWithoutDefault, volatileDefault } from './rules-postgres-add-column.js';
import { display, displaySql, displayTable, holdsRows, isExistingTable } from './rules-postgres-shared.js';
import type {
  ColumnType,
  MigrationDialect,
  MigrationFinding,
  MigrationOperation,
  MigrationUnit,
} from '../types/migration-operations.js';
import type { PostgresRegistry } from '../types/postgres-registry.js';

type OperationRule = (
  operation: MigrationOperation,
  unit: MigrationUnit,
  registry: PostgresRegistry,
) => MigrationFinding | null;

const LOCK_TIMEOUT_STATEMENT = "SET lock_timeout = '5s';";

const NON_TRANSACTIONAL_HOW: Record<string, string> = {
  prisma:
    'in a migration file containing only this statement, because Prisma runs a multi-statement file in one transaction',
  drizzle:
    'outside the Drizzle migrator (for example a separate `psql` step), because it runs every migration in one transaction',
  typeorm:
    'in its own migration class with `transaction = false`, because TypeORM wraps each migration in a transaction',
  knex: 'in its own migration with `exports.config = { transaction: false }`, because Knex wraps each migration in a transaction',
  sequelize: 'in a raw query outside any `sequelize.transaction(...)`',
  'mikro-orm':
    'in its own migration class whose `isTransactional()` returns false, because MikroORM wraps each migration in a transaction',
  sql: 'outside any `BEGIN ... COMMIT` block',
};

const LEAVE_TRANSACTION_FIX: Record<string, string> = {
  prisma: 'Move it to a migration file containing only this statement',
  drizzle: 'Run it outside the Drizzle migrator, which wraps every migration in a transaction',
  typeorm: 'Set `transaction = false` on the migration class',
  knex: 'Add `exports.config = { transaction: false };` to this migration',
  sequelize: 'Run it outside `sequelize.transaction(...)`',
  'mikro-orm': 'Override `isTransactional()` to return false on the migration class',
  sql: 'Move it after `COMMIT`',
};

const LOCK_TAKING_KINDS = new Set([
  'create-index',
  'drop-index',
  'add-column',
  'alter-column-type',
  'set-not-null',
  'add-constraint',
  'drop-constraint',
  'rename-constraint',
  'drop-column',
  'drop-table',
  'rename-column',
  'rename-table',
  'alter-table-other',
  'table-rewrite-command',
  'lock-table-access-exclusive',
  'truncate',
]);

function frameworkKey(framework: string): string {
  return NON_TRANSACTIONAL_HOW[framework] ? framework : 'sql';
}

function concurrentIndexSql(operation: MigrationOperation): string | null {
  if (operation.builder || operation.sql === null) return null;
  return operation.sql.replace(/^(\s*CREATE\s+(?:UNIQUE\s+)?INDEX)\s+/i, '$1 CONCURRENTLY ');
}

// DROP INDEX names no table; it is only known when an earlier scanned migration created the index.
function isDropOfUnknownIndex(operation: MigrationOperation): boolean {
  return (
    operation.kind === 'drop-index' &&
    !operation.table &&
    !operation.concurrent &&
    Boolean(operation.index) &&
    !operation.createdInSameUnit &&
    !operation.emptiedInSameUnit
  );
}

function indexNotConcurrent(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  if (operation.kind === 'drop-index') return dropIndexNotConcurrent(operation, unit);
  if (operation.kind !== 'create-index' || operation.concurrent || operation.onlyParent) return null;
  if (!holdsRows(operation)) return null;
  const table = displayTable(operation);
  const label =
    '`' + (operation.builder ? displaySql(operation.sql) : displaySql(operation.sql).split(/ ON /i)[0]) + '`';
  const fixedSql = concurrentIndexSql(operation);
  const fix = operation.builder
    ? builderConcurrentFix(unit.framework, operation)
    : 'Use `' + displaySql(fixedSql) + '`';
  const where = operation.inTransaction
    ? NON_TRANSACTIONAL_HOW[frameworkKey(unit.framework)]
    : 'in this migration, which already runs outside a transaction';
  return createFinding(operation, 'migration-index-not-concurrent', {
    message: `${label} on existing table \`${table}\` blocks writes for the whole build. ${fix} ${where}. A failed concurrent build leaves an invalid index; drop it and retry.`,
    suggestion: `${fix} ${where}.`,
    example: { before: displaySql(operation.sql), after: fixedSql ? displaySql(fixedSql) : fix },
  });
}

function dropIndexNotConcurrent(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  if (operation.concurrent || containsPlaceholder(operation.index)) return null;
  if (!isDropOfUnknownIndex(operation) && !holdsRows(operation)) return null;
  const multiple = (operation.dropIndexes?.length ?? 0) > 1;
  const subject = operation.table
    ? `existing table \`${displayTable(operation)}\``
    : multiple
      ? 'the affected tables'
      : 'its table';
  const original = operation.sql?.trim().replace(/;$/, '') ?? '';
  const fixedSql = concurrentDropSql(operation, original);
  const where = operation.inTransaction
    ? NON_TRANSACTIONAL_HOW[frameworkKey(unit.framework)]
    : 'in this migration, which already runs outside a transaction';
  const fix = dropIndexAdvice(operation, unit.framework, fixedSql, where);
  return createFinding(operation, 'migration-index-not-concurrent', {
    message: `\`${original}\` takes an ACCESS EXCLUSIVE lock on ${subject}, blocking reads and writes while it waits for running queries and while it drops. ${fix}. \`DROP INDEX CONCURRENTLY\` drops one index per statement and does not support \`CASCADE\`.`,
    suggestion: `${fix}.`,
    example: { before: original, after: fixedSql ?? fix },
  });
}

function concurrentDropSql(operation: MigrationOperation, sql: string): string | null {
  if (operation.builder || operation.dropCascade || operation.dropIndexes?.length !== 1) return null;
  const fixed = sql.replace(/^(DROP\s+INDEX)\s+/i, '$1 CONCURRENTLY ');
  return fixed === sql ? null : fixed;
}

function dropIndexAdvice(
  operation: MigrationOperation,
  framework: string,
  fixedSql: string | null,
  where: string,
): string {
  if (operation.builder) return builderConcurrentDropFix(framework, operation) + ' ' + where;
  if (fixedSql) return 'Use `' + fixedSql + '` ' + where;
  return 'Review the affected indexes and plan the drop in a maintenance window';
}

function builderConcurrentDropFix(framework: string, operation: MigrationOperation): string {
  if (framework === 'sequelize')
    return "Pass `{ concurrently: true }` to `queryInterface.removeIndex('" + operation.table + "', ...)`";
  return 'Use a raw `DROP INDEX CONCURRENTLY ...` query';
}

function builderConcurrentFix(framework: string, operation: MigrationOperation): string {
  const table = displayTable(operation);
  if (framework === 'sequelize')
    return "Pass `{ concurrently: true }` to `queryInterface.addIndex('" + operation.table + "', ...)`";
  if (framework === 'knex') return "Use `knex.raw('CREATE INDEX CONCURRENTLY ... ON " + table + " (...)')`";
  return "Use `queryRunner.query('CREATE INDEX CONCURRENTLY ... ON " + table + " (...)')`";
}

function concurrentCommandLabel(operation: MigrationOperation): string {
  if (operation.kind === 'create-index') return 'CREATE INDEX CONCURRENTLY';
  if (operation.kind === 'drop-index') return 'DROP INDEX CONCURRENTLY';
  return 'REINDEX ... CONCURRENTLY';
}

function concurrentInTransaction(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  const concurrentKinds = ['create-index', 'drop-index', 'table-rewrite-command'];
  if (!concurrentKinds.includes(operation.kind) || !operation.concurrent || !operation.inTransaction) return null;
  const label = concurrentCommandLabel(operation);
  const fix =
    operation.explicitTransaction && unit.framework !== 'sequelize'
      ? 'Run it outside the explicit transaction callback and any enclosing migration transaction'
      : LEAVE_TRANSACTION_FIX[frameworkKey(unit.framework)];
  return createFinding(operation, 'migration-concurrent-in-transaction', {
    message: `\`${label}\` cannot run inside a transaction block, so this migration fails when it runs. ${fix}. Each statement then commits on its own, so keep it idempotent (\`IF NOT EXISTS\`).`,
    suggestion: fix + '.',
    example: {
      before: displaySql(operation.sql) + ' -- inside a transaction',
      after: displaySql(operation.sql) + ' -- ' + fix.toLowerCase(),
    },
  });
}

const REWRITE_FIX: Record<string, string> = {
  'VACUUM FULL': 'Use `pg_repack` to rebuild the table online, or run it in a maintenance window',
  CLUSTER: 'Use `pg_repack --order-by` to reorder the table online, or run it in a maintenance window',
  REINDEX: 'Use `REINDEX ... CONCURRENTLY` (PostgreSQL 12+) outside a transaction',
};

function tableRewriteCommand(operation: MigrationOperation): MigrationFinding | null {
  if (operation.kind !== 'table-rewrite-command' || operation.concurrent) return null;
  if (operation.table && !holdsRows(operation)) return null;
  const fix = REWRITE_FIX[operation.command ?? ''];
  const blocked = operation.command === 'REINDEX' ? 'writes (and reads that use the index)' : 'reads and writes';
  const after =
    operation.command === 'REINDEX'
      ? displaySql(operation.sql).replace(/^REINDEX\s+(\w+)/i, 'REINDEX $1 CONCURRENTLY')
      : 'pg_repack --table ' + (operation.table ?? '<table>');
  return createFinding(operation, 'migration-table-rewrite-command', {
    message: `\`${displaySql(operation.sql)}\` holds a lock that blocks ${blocked} until it finishes. ${fix}. Its run time grows with the table size.`,
    suggestion: fix + '.',
    example: { before: displaySql(operation.sql), after },
  });
}

function lockTimeoutFix(framework: string): string {
  if (framework === 'typeorm')
    return `Before the affected DDL, run \`await queryRunner.query("${LOCK_TIMEOUT_STATEMENT}")\``;
  if (framework === 'knex') return `Before the affected DDL, run \`await knex.raw("${LOCK_TIMEOUT_STATEMENT}")\``;
  if (framework === 'mikro-orm') return `Before the affected DDL, run \`this.addSql("${LOCK_TIMEOUT_STATEMENT}")\``;
  if (framework === 'sequelize')
    return `Before the affected DDL, run \`await queryInterface.sequelize.query("${LOCK_TIMEOUT_STATEMENT}")\``;
  return `Before the affected DDL, run \`${LOCK_TIMEOUT_STATEMENT}\``;
}

// Once per file: the first statement that queues for a lock on an existing table with no
// lock_timeout set before it.
function missingLockTimeout(operations: MigrationOperation[], unit: MigrationUnit): MigrationFinding | null {
  for (const operation of operationsWithoutLockTimeout(operations)) {
    if (!LOCK_TAKING_KINDS.has(operation.kind) || operation.concurrent || operation.postgresLockNowait) continue;
    if (!holdsRows(operation) && !isDropOfUnknownIndex(operation)) continue;
    const fix = lockTimeoutFix(unit.framework);
    const lockTarget = operation.table ? `\`${displayTable(operation)}\`` : 'its table';
    return createFinding(operation, 'migration-missing-lock-timeout', {
      message: `\`${displaySql(operation.sql)}\` waits for a lock on ${lockTarget} without a known positive \`lock_timeout\`, and every later query on that table queues behind the wait. ${fix} so a blocked DDL fails fast instead of queueing every query behind it, then retry. Verify the effective timeout on the connection that runs the DDL.`,
      suggestion: fix + '.',
      example: { before: displaySql(operation.sql), after: `${LOCK_TIMEOUT_STATEMENT} ${displaySql(operation.sql)}` },
    });
  }
  return null;
}

const TYPE_NAMES: Record<string, string> = {
  int2: 'smallint',
  int4: 'integer',
  int8: 'bigint',
  float4: 'real',
  float8: 'double precision',
  bool: 'boolean',
  bpchar: 'char',
  varbit: 'bit varying',
};

// Target types where some source types change without a rewrite (longer varchar, wider numeric).
const WIDENING_TYPES = new Set(['varchar', 'text', 'numeric', 'varbit']);

function typeText(type: ColumnType | null | undefined): string {
  if (!type) return 'a new type';
  const name = String((type.name === null ? undefined : TYPE_NAMES[type.name]) ?? type.name);
  const modifiers = type.modifiers.filter((modifier) => modifier !== null);
  return name + (modifiers.length > 0 ? `(${modifiers.join(',')})` : '') + (type.array ? '[]' : '');
}

function sameModifiers(left: (number | null)[], right: (number | null)[]): boolean {
  return left.length === right.length && left.every((value, index: number) => value === right[index]);
}

function isSafeTypeChange(previous: ColumnType, next: ColumnType): boolean {
  if (previous.array !== next.array) return false;
  if (previous.name === next.name && sameModifiers(previous.modifiers, next.modifiers)) return true;
  const textual = new Set<string | null>(['varchar', 'text']);
  if (next.name === 'text') return textual.has(previous.name);
  if (next.name === 'varchar' && textual.has(previous.name)) {
    if (next.modifiers.length === 0) return true;
    return (
      previous.name === 'varchar' &&
      previous.modifiers.length > 0 &&
      (next.modifiers[0] ?? 0) >= (previous.modifiers[0] ?? 0)
    );
  }
  if (next.name === previous.name && next.name !== null && ['numeric', 'varbit'].includes(next.name)) {
    if (next.modifiers.length === 0) return true;
    if (previous.modifiers.length === 0) return false;
    const sameScale = (next.modifiers[1] ?? 0) === (previous.modifiers[1] ?? 0);
    return sameScale && (next.modifiers[0] ?? 0) >= (previous.modifiers[0] ?? 0);
  }
  return false;
}

function columnTypeRewrite(
  operation: MigrationOperation,
  unit: MigrationUnit,
  registry: PostgresRegistry,
): MigrationFinding | null {
  if (operation.kind !== 'alter-column-type' || !holdsRows(operation)) return null;
  if (containsPlaceholder(operation.columnName) || containsPlaceholder(JSON.stringify(operation.type ?? null)))
    return null;
  const tableIdentity = postgresTableIdentity(operation);
  const previous =
    (tableIdentity === null ? undefined : registry.columnTypes.get(tableIdentity))?.get(operation.columnName) ?? null;
  const next = operation.type;
  if (previous && next && !operation.hasUsing && isSafeTypeChange(previous, next)) return null;
  const table = displayTable(operation);
  const column = display(operation.columnName);
  const change = previous && next ? ` from \`${typeText(previous)}\` to \`${typeText(next)}\`` : '';
  const label = operation.builder
    ? `\`${displaySql(operation.sql)}\``
    : `\`ALTER COLUMN ${column} TYPE ${typeText(next)}\`${change}`;
  const fix = 'Add a new column, dual-write, backfill in batches, switch reads, then drop the old column';
  const caveat =
    !previous && next && next.name !== null && WIDENING_TYPES.has(next.name) && !operation.hasUsing
      ? ` If \`${operation.columnName}\` is currently a shorter \`varchar\` or a narrower \`numeric\`, this is metadata-only and safe; mark it reviewed.`
      : operation.builder
        ? ' If only nullability or the default changes, use `ALTER COLUMN ... SET/DROP NOT NULL` or `SET DEFAULT` instead, which do not rewrite.'
        : '';
  return createFinding(operation, 'migration-column-type-rewrite', {
    message: `${label} rewrites \`${table}\` and rebuilds its indexes under an ACCESS EXCLUSIVE lock, blocking reads and writes until it finishes. ${fix}.${caveat}`,
    suggestion: fix + '.',
    example: {
      before: displaySql(operation.sql),
      after: `ADD COLUMN ${display((operation.columnName ?? 'column') + '_new')} ${typeText(next)}; dual-write; backfill in batches; swap`,
    },
  });
}

function setNotNullScan(
  operation: MigrationOperation,
  unit: MigrationUnit,
  registry: PostgresRegistry,
): MigrationFinding | null {
  if (operation.kind !== 'set-not-null' || !holdsRows(operation)) return null;
  if (containsPlaceholder(operation.columnName)) return null;
  if (hasValidatedNotNullCheck(registry, operation)) return null;
  const table = displayTable(operation);
  const column = display(operation.columnName);
  const constraint = display(`${operation.table}_${operation.columnName}_not_null`);
  const steps = `\`ALTER TABLE ${table} ADD CONSTRAINT ${constraint} CHECK (${column} IS NOT NULL) NOT VALID;\`, then in a later migration \`ALTER TABLE ${table} VALIDATE CONSTRAINT ${constraint};\` and \`SET NOT NULL\``;
  return createFinding(operation, 'migration-set-not-null-scan', {
    message: `\`SET NOT NULL\` on \`${table}.${column}\` scans the whole table under an ACCESS EXCLUSIVE lock to prove it has no NULLs. Instead: ${steps} (PostgreSQL 12+ then skips the scan), and finally drop the check. The column must be backfilled first either way.`,
    suggestion: `${steps}.`,
    example: {
      before: displaySql(operation.sql),
      after: `ADD CONSTRAINT ${constraint} CHECK (${column} IS NOT NULL) NOT VALID; -- later: VALIDATE CONSTRAINT ${constraint}; SET NOT NULL`,
    },
  });
}

const CONSTRAINT_LOCKS: Record<string, string> = {
  foreign: 'a SHARE ROW EXCLUSIVE lock on it and on the referenced table, blocking writes to both',
  check: 'an ACCESS EXCLUSIVE lock, blocking reads and writes',
};

function constraintLabel(operation: MigrationOperation): string {
  if (operation.builder) return '`' + displaySql(operation.sql) + '`';
  const kind = operation.constraintType === 'foreign' ? 'FOREIGN KEY' : 'CHECK';
  return (
    '`ADD CONSTRAINT' + (operation.constraintName ? ' ' + display(operation.constraintName) : '') + ' ' + kind + '`'
  );
}

function addedWithoutNotValid(operation: MigrationOperation): MigrationFinding {
  const table = displayTable(operation);
  const name = display(operation.constraintName ?? `${operation.table}_constraint`);
  const inline = operation.kind === 'add-column';
  const locks =
    inline && operation.constraintType === 'foreign'
      ? 'an ACCESS EXCLUSIVE lock on it (from `ADD COLUMN`) and a SHARE ROW EXCLUSIVE lock on the referenced table'
      : CONSTRAINT_LOCKS[operation.constraintType ?? ''];
  const fix = inline
    ? `Drop the inline constraint from \`ADD COLUMN\`, add it with \`ALTER TABLE ${table} ADD CONSTRAINT ${name} ... NOT VALID;\` (a column definition cannot carry \`NOT VALID\`), then run \`ALTER TABLE ${table} VALIDATE CONSTRAINT ${name};\` in a later migration`
    : operation.builder
      ? `Add it with a raw query ending in \`NOT VALID\`, then run \`ALTER TABLE ${table} VALIDATE CONSTRAINT ${name};\` in a later migration`
      : `Add \`NOT VALID\`, then run \`ALTER TABLE ${table} VALIDATE CONSTRAINT ${name};\` in a later migration`;
  return createFinding(operation, 'migration-constraint-not-valid', {
    message: `${constraintLabel(operation)} on existing table \`${table}\` checks every row while holding ${locks}. ${fix}; validation takes a lock that allows reads and writes. New and updated rows are checked as soon as the \`NOT VALID\` constraint exists.`,
    suggestion: fix + '.',
    example: {
      before: displaySql(operation.sql),
      after:
        operation.builder || inline
          ? `ALTER TABLE ${table} ADD CONSTRAINT ${name} ... NOT VALID; -- later: VALIDATE CONSTRAINT ${name}`
          : `${displaySql(operation.sql)} NOT VALID; -- later: ALTER TABLE ${table} VALIDATE CONSTRAINT ${name}`,
    },
  });
}

function wasAddedInCurrentTransaction(operation: MigrationOperation, unit: MigrationUnit): boolean | 'possible-alias' {
  if (containsPlaceholder(operation.table) || containsPlaceholder(operation.constraintName)) return false;
  for (const { earlier, matchesAlias } of tableHistoryInCurrentTransaction(operation, unit)) {
    if (earlier.constraintName !== operation.constraintName) continue;
    if (earlier.kind === 'add-constraint') return earlier.notValid && (matchesAlias ? 'possible-alias' : true);
    if (earlier.kind === 'drop-constraint' || earlier.kind === 'rename-constraint') return false;
  }
  return false;
}

function validatedInSameTransaction(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  if (!operation.inTransaction || !operation.constraintName) return null;
  const match = wasAddedInCurrentTransaction(operation, unit);
  if (!match) return null;
  const name = display(operation.constraintName);
  const ambiguous = match === 'possible-alias';
  const finding = createFinding(operation, 'migration-constraint-not-valid', {
    message: ambiguous
      ? `\`VALIDATE CONSTRAINT ${name}\` may validate a constraint added in the same transaction. If both references resolve to the same table, the add's lock is held through validation.`
      : `\`VALIDATE CONSTRAINT ${name}\` runs in the same transaction as its \`NOT VALID\` add, so the add's lock is held for the whole validation scan and \`NOT VALID\` gains nothing. Move \`VALIDATE CONSTRAINT ${name}\` to a later migration (or commit between the two). The constraint already applies to new rows after the add.`,
    suggestion: `Move \`VALIDATE CONSTRAINT ${name}\` to a later migration.`,
    example: {
      before: `ADD CONSTRAINT ${name} ... NOT VALID; VALIDATE CONSTRAINT ${name}; -- one transaction`,
      after: `ADD CONSTRAINT ${name} ... NOT VALID; -- next migration: VALIDATE CONSTRAINT ${name}`,
    },
  });
  if (ambiguous)
    finding.contextualReason =
      'The search path determines whether these qualified and unqualified references name the same table.';
  return finding;
}

function hasNonNullDefaultOrComputed(operation: MigrationOperation): boolean {
  if (operation.identity || operation.generatedStored) return true;
  if (!operation.hasDefault) return false;
  const raw = operation.defaultExpression;
  const aConst = raw && typeof raw === 'object' && 'A_Const' in raw ? raw.A_Const : undefined;
  return !(aConst && typeof aConst === 'object' && 'isnull' in aConst && aConst.isnull === true);
}

function constraintNotValid(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  if (operation.kind === 'validate-constraint') return validatedInSameTransaction(operation, unit);
  if (operation.kind === 'add-column' && holdsRows(operation) && operation.inlineConstraints?.length) {
    for (const inline of operation.inlineConstraints) {
      if (inline.notValid) continue;
      if (inline.constraintType === 'foreign' && !hasNonNullDefaultOrComputed(operation)) continue;
      if (CONSTRAINT_LOCKS[inline.constraintType]) {
        return addedWithoutNotValid({
          ...operation,
          constraintType: inline.constraintType,
          constraintName: inline.constraintName,
        });
      }
    }
    return null;
  }
  if (operation.kind !== 'add-constraint' || operation.notValid || !holdsRows(operation)) return null;
  if (!CONSTRAINT_LOCKS[operation.constraintType ?? '']) return null;
  return addedWithoutNotValid(operation);
}

function constraintWithoutIndex(operation: MigrationOperation): MigrationFinding | null {
  if (!holdsRows(operation)) return null;
  if (operation.kind === 'add-column') {
    const key = operation.inlineConstraints?.find(
      ({ constraintType }) => constraintType === 'primary' || constraintType === 'unique',
    );
    if (!key) return null;
    const kind = key.constraintType === 'primary' ? 'PRIMARY KEY' : 'UNIQUE';
    const table = displayTable(operation);
    const suggestion = `Add the column without ${kind}. In a separate migration outside a transaction, use CREATE UNIQUE INDEX CONCURRENTLY with the same uniqueness options, then attach it with ADD CONSTRAINT ... ${kind} USING INDEX where supported.`;
    return createFinding(operation, 'migration-constraint-without-index', {
      message: `\`ADD COLUMN ... ${kind}\` on existing table \`${table}\` builds an index and blocks reads and writes for the whole build.`,
      suggestion,
      example: { before: displaySql(operation.sql), after: `-- ${suggestion}` },
    });
  }
  if (operation.kind !== 'add-constraint' || operation.usingIndex) return null;
  if (!operation.constraintType || !['unique', 'primary'].includes(operation.constraintType)) return null;
  const table = displayTable(operation);
  const kind = operation.constraintType === 'primary' ? 'PRIMARY KEY' : 'UNIQUE';
  const index = display(
    operation.constraintName ?? `${operation.table}_${operation.constraintType === 'primary' ? 'pkey' : 'key'}`,
  );
  const unique = `\`CREATE UNIQUE INDEX CONCURRENTLY ${index} ON ${table} (...);\``;
  const attach = `\`ALTER TABLE ${table} ADD CONSTRAINT ${index} ${kind} USING INDEX ${index};\``;
  const caveat =
    operation.constraintType === 'primary'
      ? ' A primary key also needs NOT NULL columns; prove them first with a validated `CHECK (... IS NOT NULL)`.'
      : ' A duplicate makes the concurrent build fail and leaves an invalid index to drop.';
  return createFinding(operation, 'migration-constraint-without-index', {
    message: `\`ADD ${kind}\` on existing table \`${table}\` builds its index while blocking reads and writes for the whole build. Build the index first with ${unique} (outside a transaction), then ${attach}, which only takes a brief lock.${caveat}`,
    suggestion: `${unique} then ${attach}`,
    example: {
      before: displaySql(operation.sql),
      after: `CREATE UNIQUE INDEX CONCURRENTLY ${index} ON ${table} (...); ALTER TABLE ${table} ADD CONSTRAINT ${index} ${kind} USING INDEX ${index}`,
    },
  });
}

function dropTarget(operation: MigrationOperation, dialect: MigrationDialect): { label: string; subject: string } {
  const table = displayTable(operation, dialect);
  if (operation.kind === 'drop-table') return { label: `DROP TABLE ${table}`, subject: `\`${table}\`` };
  const column = display(operation.columnName, dialect);
  return { label: `DROP COLUMN ${column}`, subject: `\`${table}.${column}\`` };
}

function breakingDrop(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  if (!['drop-column', 'drop-table'].includes(operation.kind) || !isExistingTable(operation)) return null;
  if (operation.renamedInSameUnit) return null;
  const { label, subject } = dropTarget(operation, unit.dialect);
  const fix = 'Remove all reads and writes (and the ORM field), deploy, then drop it in a later release';
  return createFinding(operation, 'migration-breaking-drop', {
    message: `\`${label}\` breaks app versions still running during the deploy, because they still read or write ${subject}. ${fix}. If no deployed version uses it any more, mark it reviewed.`,
    suggestion: fix + '.',
    example: {
      before: `${displaySql(operation.sql)} -- same release as the code change`,
      after: `release N: stop using ${subject.replaceAll('`', '')}; release N+1: ${label}`,
    },
  });
}

function breakingRename(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  if (!['rename-column', 'rename-table'].includes(operation.kind) || !isExistingTable(operation)) return null;
  if (operation.nameRecreatedInSameUnit) return null;
  const dialect = unit.dialect;
  const table = displayTable(operation, dialect);
  const isColumn = operation.kind === 'rename-column';
  const from = isColumn ? display(operation.columnName, dialect) : table;
  const to = display(operation.newName, dialect);
  const fix = isColumn
    ? `Add ${to}, dual-write both columns, switch reads to ${to}, then drop ${from} in a later release`
    : `Create ${to} (or a view named ${from} over it), switch reads and writes, then drop ${from} in a later release`;
  return createFinding(operation, 'migration-breaking-rename', {
    message: `\`RENAME ${isColumn ? `COLUMN ${from}` : table} TO ${to}\` breaks app versions still running during the deploy, because they still use \`${from}\`. ${fix}. If every running version already uses the new name, mark it reviewed.`,
    suggestion: fix + '.',
    example: { before: displaySql(operation.sql), after: `${fix.split(',')[0]}; ...` },
  });
}

function accessExclusiveLock(operation: MigrationOperation, unit: MigrationUnit): MigrationFinding | null {
  if (operation.kind !== 'lock-table-access-exclusive' || !isExistingTable(operation, false)) return null;
  let mayReachExistingDescendants = false;
  for (const { earlier, reachesDescendant } of tableHistoryInCurrentTransaction(operation, unit)) {
    if (reachesDescendant && !attachedSubtreeWasCreatedInTransaction(earlier, operation, unit)) {
      mayReachExistingDescendants = true;
      break;
    }
    if (earlier.kind === 'create-table' && !earlier.createIfAbsent) return null;
  }
  const suggestion = 'Check whether a weaker lock protects the migration, or keep the locking transaction short.';
  const table = displayTable(operation);
  const lockTarget = mayReachExistingDescendants
    ? `table \`${table}\` and its descendants`
    : `existing table \`${table}\``;
  return createFinding(operation, 'migration-table-access-exclusive-lock', {
    message: `Locking ${lockTarget} in ACCESS EXCLUSIVE mode blocks reads and writes until the transaction releases the lock. ${suggestion}`,
    suggestion,
    example: { before: displaySql(operation.sql), after: 'Review the lock mode and the work performed before COMMIT.' },
  });
}

function unparsedStatement(operation: MigrationOperation): MigrationFinding | null {
  if (operation.kind !== 'unparsed' || !operation.parseError) return null;
  const { message, line } = operation.parseError;
  const finding = createFinding(operation, 'migration-unparsed', {
    message: `The PostgreSQL parser rejected this statement (\`${message}\` at line ${line}), so no migration rule checked it. Fix the SQL, or review it by hand if it uses grammar from a newer server or an extension.`,
    suggestion: `Check the SQL at line ${line}.`,
    example: { before: displaySql(operation.sql), after: 'SQL that PostgreSQL 18 parses' },
  });
  if (operation.dynamic) finding.contextualReason = 'Statement contains interpolated values the parser cannot see.';
  return finding;
}

const OPERATION_RULES: OperationRule[] = [
  breakingDrop,
  breakingRename,
  unparsedStatement,
  indexNotConcurrent,
  concurrentInTransaction,
  tableRewriteCommand,
  accessExclusiveLock,
  notNullWithoutDefault,
  volatileDefault,
  columnTypeRewrite,
  setNotNullScan,
  constraintNotValid,
  constraintWithoutIndex,
];

const INTERPOLATED_TABLE_REASON =
  'The table name is interpolated, so the checker cannot tell which table this runs on or whether it already holds rows.';

function runRules(operation: MigrationOperation, unit: MigrationUnit, registry: PostgresRegistry): MigrationFinding[] {
  return OPERATION_RULES.map((rule) => rule(operation, unit, registry)).filter(
    (finding): finding is MigrationFinding => finding !== null,
  );
}

// A statement on an interpolated table name is checked as if the table existed, and reported as
// contextual.
function operationFindings(
  operation: MigrationOperation,
  unit: MigrationUnit,
  registry: PostgresRegistry,
): MigrationFinding[] {
  if (
    !containsPlaceholder(operation.table) ||
    (operation.createdInSameUnit && operation.kind !== 'lock-table-access-exclusive')
  )
    return runRules(operation, unit, registry);
  operation.assumeTableExists = true;
  const findings = runRules(operation, unit, registry);
  delete operation.assumeTableExists;
  for (const finding of findings) finding.contextualReason ??= INTERPOLATED_TABLE_REASON;
  return findings;
}

// unit: { file, framework, operations } with operations already annotated by annotateUnit.
function checkPostgresUnit(
  unit: MigrationUnit,
  registry: PostgresRegistry = createPostgresRegistry(),
): MigrationFinding[] {
  const findings: MigrationFinding[] = [];
  for (const operation of unit.operations) {
    resolveDroppedIndexTable(operation, unit, registry);
    findings.push(...operationFindings(operation, unit, registry));
    recordOperation(registry, operation);
  }
  const lockTimeout = missingLockTimeout(unit.operations, unit);
  if (lockTimeout) findings.push(lockTimeout);
  return findings.sort((left, right) => left.line - right.line || left.column - right.column);
}

export {
  checkPostgresUnit,
  createPostgresRegistry,
  breakingDrop,
  breakingRename,
  display,
  displaySql,
  isExistingTable,
};

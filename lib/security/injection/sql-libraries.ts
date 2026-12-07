// SQL-text sinks of the libraries whose unsafe APIs are few and named: postgres.js `sql.unsafe`,
// SQLite clients (better-sqlite3, sqlite3, sqlite and node:sqlite), Kysely `sql.raw` and its
// identifier helpers, MikroORM raw SQL, and Objection `raw`. Each sink needs import or type evidence
// for its package; tagged templates such as postgres.js `sql\`...\`` bind their values and are never
// sinks. `sql.ts` decides whether the text is dynamic.
import { ts } from '../../performance/engine/compiler.js';
import { calledExport, createdBy, initializerOf, methodName } from './shared.js';
import type { CallExpression, Expression, NewExpression } from 'typescript';
import type { CheckerAdapter, LibraryCall, SecurityRuleContext } from '../../shared/types.js';

/** One SQL-text argument and its rule. `tracedOnly` sinks report only request-derived text. */
interface SqlTextTarget {
  ruleId: string;
  text: Expression | undefined;
  tracedOnly?: boolean;
}

const maxChainDepth = 4;
const sqliteModules = new Set(['better-sqlite3', 'sqlite3', 'sqlite']);
// better-sqlite3 and node:sqlite take SQL text only on the database; sqlite3 and the `sqlite`
// wrapper also run text directly. A statement's `run`, `get` and `all` take bound values instead.
const sqliteTextMethods = new Set(['prepare', 'exec']);
const sqliteDirectMethods = new Set(['run', 'get', 'all', 'each']);
const sqliteDatabaseTypes = new Set(['Database', 'DatabaseSync']);
// Kysely helpers that place their argument in the query unbound: identifiers and literals.
const kyselyUnboundHelpers = new Set(['lit', 'ref', 'id', 'table']);
// MikroORM's `orderBy` takes an object map, so only the conditions accept SQL text.
const mikroBuilderConditions = new Set(['where', 'andWhere', 'orWhere', 'having', 'andHaving', 'orHaving']);
const mikroBuilderFactories = new Set(['createQueryBuilder', 'qb']);

const librarySqlMethods = new Set([
  'unsafe',
  ...sqliteTextMethods,
  ...sqliteDirectMethods,
  ...kyselyUnboundHelpers,
  ...mikroBuilderConditions,
]);

const libraryMessages: Record<string, (suffix: string) => string> = {
  'pg-dynamic-query-text': (suffix) =>
    `This postgres.js \`unsafe\` call builds SQL text from a runtime value${suffix}. Use the \`sql\` tagged template so values are bound, and pass identifiers to \`sql(name)\` from a fixed allowlist.`,
  'sqlite-dynamic-query-text': (suffix) =>
    `This SQLite query builds SQL text from a runtime value${suffix}. Use \`?\` or named parameters and pass the values separately; choose identifiers from a fixed allowlist.`,
  'kysely-sql-raw-dynamic': (suffix) =>
    `This Kysely \`sql\` helper puts a runtime value${suffix} into the query without binding it. Use the \`sql\` template tag for values, and pick names for \`sql.ref\`, \`sql.id\` or \`sql.table\` from a fixed allowlist.`,
  'mikro-orm-dynamic-query-text': (suffix) =>
    `This MikroORM query builds SQL text from a runtime value${suffix}. Use \`?\` placeholders with a params array or the \`sql\` tag; choose identifiers from a fixed allowlist.`,
};

function receiverOf(call: CallExpression): Expression | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee.expression : undefined;
}

function isMikroModule(module: string | undefined) {
  return !!module?.startsWith('@mikro-orm/');
}

// `sql.unsafe(text)` on a client from `postgres(...)`, typed from the `postgres` package or created
// by its factory.
function postgresJsTargets(
  call: CallExpression,
  method: string | undefined,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): SqlTextTarget[] {
  if (method !== 'unsafe') return [];
  const recognised =
    library?.module === 'postgres' ||
    createdBy(
      receiverOf(call),
      (created) => ts.isCallExpression(created) && context.libraryCall(created)?.module === 'postgres',
      context.checker,
    );
  return recognised ? [{ ruleId: 'pg-dynamic-query-text', text: call.arguments[0] }] : [];
}

// The SQLite package a database handle comes from: its declared `Database` type, or the
// `new Database(...)` or `open(...)` that created it. A statement handle is not a database.
function sqliteDatabaseModule(
  call: CallExpression,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): string | undefined {
  if (library?.module && sqliteModules.has(library.module)) {
    // better-sqlite3's default export is its `Database` class, so `db: Database` names it.
    const isDatabase =
      sqliteDatabaseTypes.has(library.exported ?? '') ||
      (library.module === 'better-sqlite3' && library.exported === 'default');
    return isDatabase ? library.module : undefined;
  }
  let module: string | undefined;
  const isDatabaseFactory = (created: CallExpression | NewExpression) => {
    const factory = context.libraryCall(created);
    if (!factory?.module || !sqliteModules.has(factory.module)) return false;
    const opensDatabase =
      ts.isNewExpression(created) || (factory.module === 'sqlite' && calledExport(factory) === 'open');
    if (opensDatabase) module = factory.module;
    return opensDatabase;
  };
  return createdBy(receiverOf(call), isDatabaseFactory, context.checker) ? module : undefined;
}

function sqliteTargets(
  call: CallExpression,
  method: string | undefined,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): SqlTextTarget[] {
  if (!method || !(sqliteTextMethods.has(method) || sqliteDirectMethods.has(method))) return [];
  const module = sqliteDatabaseModule(call, library, context);
  if (!module) return [];
  if (sqliteDirectMethods.has(method) && module === 'better-sqlite3') return [];
  return [{ ruleId: 'sqlite-dynamic-query-text', text: call.arguments[0] }];
}

// `sql.raw(text)` and `CompiledQuery.raw(text)` run text as written; `sql.lit`, `sql.ref`, `sql.id`
// and `sql.table` quote their argument, so only a request value reaching them is reported.
function kyselyTargets(
  method: string | undefined,
  library: LibraryCall | undefined,
  call: CallExpression,
): SqlTextTarget[] {
  if (library?.module !== 'kysely' || !method) return [];
  if (method === 'raw' && (library.exported === 'sql' || library.exported === 'CompiledQuery'))
    return [{ ruleId: 'kysely-sql-raw-dynamic', text: call.arguments[0] }];
  if (library.exported === 'sql' && kyselyUnboundHelpers.has(method))
    return [{ ruleId: 'kysely-sql-raw-dynamic', text: call.arguments[0], tracedOnly: true }];
  return [];
}

// The receiver chain starts at a MikroORM `createQueryBuilder(...)` or `qb(...)`, in the same chain or
// through a local `const qb = ...`.
function isMikroBuilderChain(expression: Expression, context: SecurityRuleContext, depth = 0): boolean {
  let node = ts.skipOuterExpressions(expression);
  while (ts.isCallExpression(node) || ts.isPropertyAccessExpression(node)) {
    if (ts.isCallExpression(node) && mikroBuilderFactories.has(methodName(node) ?? ''))
      return isMikroModule(context.libraryCall(node)?.module);
    node = ts.skipOuterExpressions(node.expression);
  }
  if (!ts.isIdentifier(node) || depth >= maxChainDepth) return false;
  const initializer = initializerOf(node, context.checker);
  return !!initializer && isMikroBuilderChain(initializer, context, depth + 1);
}

// A condition given as text: an object condition binds its values.
function isTextArgument(argument: Expression | undefined, checker: CheckerAdapter) {
  if (!argument) return false;
  const node = ts.skipOuterExpressions(argument);
  if (ts.isStringLiteralLike(node) || ts.isTemplateExpression(node)) return true;
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) return true;
  return !!(checker.getTypeAtLocation(node).flags & ts.TypeFlags.StringLike);
}

// `em.execute(text)` and `em.getConnection().execute(text)`; a query builder's `execute('all')`
// takes a result mode, not SQL.
function isMikroExecute(call: CallExpression, library: LibraryCall | undefined) {
  if (!isMikroModule(library?.module)) return false;
  const receiver = receiverOf(call);
  const node = receiver && ts.skipOuterExpressions(receiver);
  if (!node) return false;
  if (ts.isCallExpression(node)) return methodName(node) === 'getConnection';
  return /(?:EntityManager|Connection)$/.test(library?.exported ?? '');
}

function mikroTargets(
  call: CallExpression,
  method: string | undefined,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): SqlTextTarget[] {
  const target = (text: Expression | undefined) => [{ ruleId: 'mikro-orm-dynamic-query-text', text }];
  const [first] = call.arguments;
  if (isMikroModule(library?.module) && calledExport(library) === 'raw') return target(first);
  if (method === 'execute' && isMikroExecute(call, library)) return target(first);
  if (!method || !mikroBuilderConditions.has(method) || !isTextArgument(first, context.checker)) return [];
  const receiver = receiverOf(call);
  const fromBuilder =
    (isMikroModule(library?.module) && (library?.exported ?? '').endsWith('QueryBuilder')) ||
    (receiver !== undefined && isMikroBuilderChain(receiver, context));
  return fromBuilder ? target(first) : [];
}

// Objection's `raw(text)` export and `Model.raw(text)` hand the text to Knex.
function objectionTargets(library: LibraryCall | undefined, call: CallExpression): SqlTextTarget[] {
  if (library?.module !== 'objection' || calledExport(library) !== 'raw') return [];
  return [{ ruleId: 'knex-raw-dynamic-text', text: call.arguments[0] }];
}

function libraryTextTargets(
  call: CallExpression,
  method: string | undefined,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): SqlTextTarget[] {
  for (const targets of [
    postgresJsTargets(call, method, library, context),
    sqliteTargets(call, method, library, context),
    kyselyTargets(method, library, call),
    mikroTargets(call, method, library, context),
    objectionTargets(library, call),
  ])
    if (targets.length) return targets;
  return [];
}

export { libraryTextTargets, librarySqlMethods, libraryMessages };
export type { SqlTextTarget };

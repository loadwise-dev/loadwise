import { testPathKindInProject } from '../../shared/analysis/execution-context.js';
import { ts } from '../engine/compiler.js';
import { testRelativePath } from '../request/node-fs-context.js';
import { enclosingTransaction, isAwaited, isSharedReceiver, mentions, WRITE_SQL } from './transaction-io.js';
import { handleTexts, libraryOf, methodName, transactionOpener } from './library-transactions.js';
import type { CallExpression, Expression, Node, TaggedTemplateExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';
import type { TransactionLibrary } from './library-transactions.js';

/** A write found in an awaited chain, with what it needs to be proven outside the transaction. */
interface LibraryWrite {
  library: TransactionLibrary;
  // Builder libraries are instance-bound: only a write on the transaction's own handle escapes it.
  sameHandle: boolean;
  label: string;
}

const RULE_ID = 'orm-transaction-client-escape';
// Write methods by package, with the argument index of the options that carry the session or
// transaction (-1 when the transaction binds through the chain instead).
const WRITE_METHODS: Readonly<Record<string, Readonly<Record<string, number>>>> = {
  Knex: { insert: -1, update: -1, del: -1, delete: -1, upsert: -1, increment: -1, decrement: -1, truncate: -1 },
  Objection: {
    insert: -1,
    insertAndFetch: -1,
    insertGraph: -1,
    insertGraphAndFetch: -1,
    upsertGraph: -1,
    upsertGraphAndFetch: -1,
    update: -1,
    updateAndFetch: -1,
    updateAndFetchById: -1,
    patch: -1,
    patchAndFetch: -1,
    patchAndFetchById: -1,
    delete: -1,
    deleteById: -1,
    relate: -1,
    unrelate: -1,
  },
  Drizzle: { insert: -1, update: -1, delete: -1 },
  Kysely: { insertInto: -1, replaceInto: -1, updateTable: -1, deleteFrom: -1, mergeInto: -1 },
  Sequelize: {
    create: 1,
    bulkCreate: 1,
    update: 1,
    destroy: 0,
    upsert: 1,
    increment: 1,
    decrement: 1,
    restore: 0,
    findOrCreate: 0,
  },
  Mongoose: {
    create: 1,
    insertMany: 1,
    updateOne: 2,
    updateMany: 2,
    replaceOne: 2,
    deleteOne: 1,
    deleteMany: 1,
    findOneAndUpdate: 2,
    findOneAndReplace: 2,
    findOneAndDelete: 1,
    findByIdAndUpdate: 2,
    findByIdAndDelete: 1,
    bulkWrite: 1,
  },
  MongoDB: {
    insertOne: 1,
    insertMany: 1,
    updateOne: 2,
    updateMany: 2,
    replaceOne: 2,
    deleteOne: 1,
    deleteMany: 1,
    findOneAndUpdate: 2,
    findOneAndReplace: 2,
    findOneAndDelete: 1,
    bulkWrite: 1,
  },
};
const SQL_METHODS: Readonly<Record<string, ReadonlySet<string>>> = {
  pg: new Set(['query']),
  mysql2: new Set(['query', 'execute']),
};
const SAME_HANDLE_LIBRARIES = new Set(['Knex', 'Drizzle', 'Kysely', 'postgres.js']);
// Chain steps that bind a query to a connection, transaction or session the rule cannot follow.
const BINDING_STEPS = new Set(['transacting', 'session', 'bindKnex', 'bindTransaction', 'connection']);
// Final steps that only render the statement, so nothing runs on the connection.
const RENDERING_STEPS = new Set(['compile', 'toSQL', 'toQuery', 'toString']);
const BINDING_OPTIONS = new Set(['transaction', 'session']);
// Settings that route every query in a callback to its transaction without passing it.
const CONTEXT_ROUTING: Readonly<Record<string, RegExp>> = {
  Sequelize: /\buseCLS\s*\(/,
  // Mongoose binds its own models only; MongoDB driver writes still need the session.
  Mongoose: /\btransactionAsyncLocalStorage\b/,
};
const FIXES: Readonly<Record<string, string>> = {
  Knex: 'Run it on the transaction instead (`trx(table)` or `.transacting(trx)`).',
  Objection: 'Pass the transaction to the query: `Model.query(trx)`.',
  Drizzle: 'Run it through the transaction the callback receives (`tx.insert(...)`).',
  Kysely: 'Run it through the transaction the callback receives (`trx.insertInto(...)`).',
  'postgres.js': 'Use the `sql` that `begin()` passes to the callback.',
  Sequelize: 'Pass the transaction in the options: `{ transaction: t }`.',
  Mongoose: 'Pass the session in the options: `{ session }`.',
  MongoDB: 'Pass the session in the options: `{ session }`.',
  pg: 'Run it on the client that ran `BEGIN`.',
  mysql2: 'Run it on the connection that ran `beginTransaction()`.',
};

const routedPrograms = new WeakMap<ProgramAdapter, Map<string, boolean>>();

// Sequelize CLS and Mongoose `transactionAsyncLocalStorage` bind queries without an argument, so a
// project that enables one anywhere gets no findings for that library.
function isContextRouted(library: string, context: PerformanceRuleContext, sourceText: string): boolean {
  const pattern = CONTEXT_ROUTING[library];
  if (!pattern) return false;
  let cache = routedPrograms.get(context.program);
  if (!cache) routedPrograms.set(context.program, (cache = new Map()));
  let routed = cache.get(library);
  if (routed === undefined) {
    // The native engine lists project sources through getToolingSourceFiles only.
    const files = context.program.getToolingSourceFiles?.() ?? context.program.getSourceFiles?.() ?? [];
    routed = files.some((file) => !file.isDeclarationFile && pattern.test(file.text));
    cache.set(library, routed);
  }
  return routed || pattern.test(sourceText);
}

function chainCalls(node: Expression): CallExpression[] {
  const calls: CallExpression[] = [];
  for (let current: Node = ts.skipOuterExpressions(node); ;) {
    if (ts.isCallExpression(current)) calls.push(current);
    else if (!ts.isPropertyAccessExpression(current) && !ts.isElementAccessExpression(current)) return calls;
    current = ts.skipOuterExpressions(current.expression);
  }
}

function hasOptionsBinding(call: CallExpression, optionsIndex: number): boolean {
  const options = call.arguments[optionsIndex];
  if (!options) return false;
  const literal = ts.skipOuterExpressions(options);
  // Options built elsewhere can carry the transaction.
  if (!ts.isObjectLiteralExpression(literal)) return true;
  return literal.properties.some(
    (property) =>
      ts.isSpreadAssignment(property) ||
      (property.name !== undefined && ts.isIdentifier(property.name) && BINDING_OPTIONS.has(property.name.text)),
  );
}

function sqlText(argument: Expression | undefined): string | undefined {
  return argument && ts.isStringLiteralLike(argument) ? argument.text : undefined;
}

function templateWrite(node: TaggedTemplateExpression, checker: CheckerAdapter): LibraryWrite | undefined {
  const library = libraryOf(node, checker);
  if (library?.name !== 'postgres.js') return;
  const template = node.template;
  const head = ts.isNoSubstitutionTemplateLiteral(template) ? template.text : template.head.text;
  if (!WRITE_SQL.test(head)) return;
  return { library, sameHandle: true, label: `${node.tag.getText()}\`${head.trim().split(/\s+/)[0]} ...\`` };
}

// The library write an awaited chain runs, if every step that could bind it is visible.
function chainWrite(node: CallExpression, checker: CheckerAdapter): LibraryWrite | undefined {
  const calls = chainCalls(node);
  if (RENDERING_STEPS.has(methodName(node) ?? '')) return;
  if (calls.some((call) => BINDING_STEPS.has(methodName(call) ?? ''))) return;
  for (const call of calls) {
    const name = methodName(call);
    const library = name === undefined ? undefined : libraryOf(call, checker);
    if (!name || !library) continue;
    const sqlMethods = SQL_METHODS[library.name];
    if (sqlMethods) {
      const sql = sqlText(call.arguments[0]);
      if (!sqlMethods.has(name) || sql === undefined || !WRITE_SQL.test(sql)) return;
      return { library, sameHandle: false, label: `${ts.skipOuterExpressions(call.expression).getText()}()` };
    }
    const optionsIndex = WRITE_METHODS[library.name]?.[name];
    if (optionsIndex === undefined) continue;
    if (optionsIndex >= 0 && hasOptionsBinding(call, optionsIndex)) return;
    // An Objection query is bound by the transaction passed to `Model.query(trx)`.
    if (library.name === 'Objection' && !calls.some((step) => methodName(step) === 'query' && !step.arguments.length))
      return;
    const sameHandle = SAME_HANDLE_LIBRARIES.has(library.name);
    return { library, sameHandle, label: `${ts.skipOuterExpressions(call.expression).getText()}()` };
  }
}

// The declaration a chain's root identifier binds to, as a stable key.
function rootBinding(expression: Expression, checker: CheckerAdapter): string | undefined {
  let root: Node = ts.skipOuterExpressions(expression);
  while (
    ts.isCallExpression(root) ||
    ts.isPropertyAccessExpression(root) ||
    ts.isElementAccessExpression(root) ||
    ts.isTaggedTemplateExpression(root)
  )
    root = ts.skipOuterExpressions(ts.isTaggedTemplateExpression(root) ? root.tag : root.expression);
  if (!ts.isIdentifier(root)) return root.kind === ts.SyntaxKind.ThisKeyword ? 'this' : undefined;
  const [declaration] = checker.getSymbolAtLocation(root)?.declarations ?? [];
  return declaration && `${declaration.getSourceFile().fileName}:${declaration.pos}`;
}

// Equal handle text is not enough: `const db = tx` inside the callback names the transaction `db`.
function sameRootBinding(write: Expression, opener: Expression, checker: CheckerAdapter): boolean {
  const binding = rootBinding(write, checker);
  return binding !== undefined && binding === rootBinding(opener, checker);
}

function isClassReference(expression: Expression, checker: CheckerAdapter): boolean {
  let root = ts.skipOuterExpressions(expression);
  while (ts.isPropertyAccessExpression(root) || ts.isCallExpression(root))
    root = ts.skipOuterExpressions(root.expression);
  const [declaration] = (ts.isIdentifier(root) && checker.getSymbolAtLocation(root)?.declarations) || [];
  return !!declaration && ts.isClassDeclaration(declaration);
}

// The names the transaction is reachable under inside the scope: every callback parameter, the
// session a `withTransaction` runs on, or the client of an unmanaged transaction.
function boundNames(opener: CallExpression, client: string | undefined, checker: CheckerAdapter): string[] {
  const names = client ? [client] : [];
  const callback = transactionOpener(opener, checker)?.callback;
  for (const parameter of callback?.parameters ?? [])
    if (ts.isIdentifier(parameter.name)) names.push(parameter.name.text);
  if (methodName(opener) === 'withTransaction') names.push(...handleTexts(opener).slice(1));
  return names;
}

function message(write: LibraryWrite, transactionLibrary: TransactionLibrary, client: string | undefined): string {
  const handle = client ? `the transaction's \`${client}\`` : 'the transaction';
  return `Awaiting \`${write.label}\` inside a ${transactionLibrary.name} transaction writes through ${write.library.name} without ${handle}, so it runs outside the transaction on another pooled connection or session. It is not rolled back when the transaction fails, it can wait on rows the transaction has locked, and each request holds two connections. ${FIXES[write.library.name]}`;
}

function checkLibraryTransactionEscape(
  node: CallExpression | TaggedTemplateExpression,
  context: PerformanceRuleContext,
) {
  const { checker } = context;
  if (!isAwaited(node) || testPathKindInProject(node.getSourceFile().fileName, testRelativePath)) return;
  // Most awaited calls run outside a transaction, so that is ruled out before resolving the chain.
  const transaction = enclosingTransaction(node, checker);
  const transactionLibrary = transaction && libraryOf(transaction.opener, checker);
  if (!transaction || !transactionLibrary) return;
  const write = ts.isTaggedTemplateExpression(node) ? templateWrite(node, checker) : chainWrite(node, checker);
  if (write?.library.family !== transactionLibrary.family) return;
  const { opener } = transaction;
  if (boundNames(opener, transaction.client, checker).some((name) => mentions(node, name))) return;
  if (write.sameHandle) {
    const openerHandles = handleTexts(opener);
    if (!handleTexts(node).some((text) => openerHandles.includes(text))) return;
    if (!sameRootBinding(node, opener, checker)) return;
  } else if (!isSharedReceiver(node, checker) && !isClassReference(node, checker)) return;
  if (isContextRouted(write.library.name, context, node.getSourceFile().text)) return;
  const reportNode = ts.isTaggedTemplateExpression(node) ? node.tag : node.expression;
  context.report(reportNode, RULE_ID, message(write, transactionLibrary, transaction.client));
}

export { checkLibraryTransactionEscape };

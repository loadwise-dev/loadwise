import { effectiveProperty, symbolOf } from '../../shared/analysis/ast-semantics.js';
import { testPathKindInProject } from '../../shared/analysis/execution-context.js';
import { ts } from '../../shared/analysis/compiler.js';
import { testRelativePath } from '../request/node-fs-context.js';
import { awaitedTransactions, enclosingTransactions, isSharedReceiver, mentions } from './transaction-io.js';
import { handleTexts, libraryOf, methodName } from './library-transactions.js';
import { isContextRouted, usesSeparateMongooseInstance } from './transaction-context-routing.js';
import { isAmbient, isWriteSql, propertyKey } from './transaction-flow.js';
import type { CallExpression, Expression, Node, TaggedTemplateExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { TransactionLibrary } from './library-transactions.js';

type EnclosingTransaction = ReturnType<typeof enclosingTransactions>[number];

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

function chainCalls(node: Expression): CallExpression[] {
  const calls: CallExpression[] = [];
  for (let current: Node = ts.skipOuterExpressions(node); ;) {
    if (ts.isCallExpression(current)) calls.push(current);
    else if (!ts.isPropertyAccessExpression(current) && !ts.isElementAccessExpression(current)) return calls;
    current = ts.skipOuterExpressions(current.expression);
  }
}

// `undefined`, `null` or `void 0`: a binding that binds nothing.
function isEmptyValue(node: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!node) return true;
  const value = ts.skipOuterExpressions(node);
  return (
    value.kind === ts.SyntaxKind.NullKeyword ||
    ts.isVoidExpression(value) ||
    (ts.isIdentifier(value) &&
      value.text === 'undefined' &&
      (!checker.getSymbolAtLocation(value)?.declarations?.length || isAmbient(value, checker)))
  );
}

function hasOptionsBinding(call: CallExpression, optionsIndex: number, checker: CheckerAdapter): boolean {
  const options = call.arguments[optionsIndex];
  if (!options) return false;
  const literal = ts.skipOuterExpressions(options);
  // Options built elsewhere can carry the transaction.
  if (!ts.isObjectLiteralExpression(literal)) return true;
  for (const key of BINDING_OPTIONS) {
    const property = effectiveProperty(literal, key, { guardSpreadGetters: true });
    if (property === undefined) continue;
    if (property !== 'unknown') {
      if (!ts.isPropertyAssignment(property) || !isEmptyValue(property.initializer, checker)) return true;
      continue;
    }
    // A dynamic key or opaque spread can still supply the binding. An empty value cannot.
    if (
      literal.properties.some((candidate) => {
        if (ts.isSpreadAssignment(candidate)) return true;
        if (ts.isPropertyAssignment(candidate) && isEmptyValue(candidate.initializer, checker)) return false;
        const candidateName = candidate.name && propertyKey(candidate.name);
        return candidateName === key || (candidateName === undefined && candidate.name !== undefined);
      })
    )
      return true;
  }
  return false;
}

function sqlText(argument: Expression | undefined): string | undefined {
  return argument && ts.isStringLiteralLike(argument) ? argument.text : undefined;
}

// The SQL a postgres.js template runs, with each interpolation as a placeholder.
function templateSql(node: TaggedTemplateExpression): string {
  const template = node.template;
  if (ts.isNoSubstitutionTemplateLiteral(template)) return template.text;
  return template.head.text + template.templateSpans.map((span) => `$1${span.literal.text}`).join('');
}

function templateWrite(node: TaggedTemplateExpression, checker: CheckerAdapter): LibraryWrite | undefined {
  const library = libraryOf(node, checker);
  if (library?.name !== 'postgres.js') return;
  const sql = templateSql(node);
  if (!isWriteSql(sql)) return;
  return { library, sameHandle: true, label: `${node.tag.getText()}\`${sql.trim().split(/\s+/)[0]} ...\`` };
}

// The library write an awaited chain runs, if every step that could bind it is visible.
function chainWrite(node: CallExpression, checker: CheckerAdapter): LibraryWrite | undefined {
  const calls = chainCalls(node);
  if (RENDERING_STEPS.has(methodName(node) ?? '')) return;
  // `calls` is outermost-first, so the first binding step found is the final one in execution order.
  const finalBindingStep = calls.find((call) => BINDING_STEPS.has(methodName(call) ?? ''));
  if (finalBindingStep && !isEmptyValue(finalBindingStep.arguments[0], checker)) return;
  for (const call of calls) {
    const name = methodName(call);
    const library = name === undefined ? undefined : libraryOf(call, checker);
    if (!name || !library) continue;
    const sqlMethods = SQL_METHODS[library.name];
    if (sqlMethods) {
      const sql = sqlText(call.arguments[0]);
      if (!sqlMethods.has(name) || sql === undefined || !isWriteSql(sql, library.name === 'mysql2')) return;
      return { library, sameHandle: false, label: `${ts.skipOuterExpressions(call.expression).getText()}()` };
    }
    const optionsIndex = WRITE_METHODS[library.name]?.[name];
    if (optionsIndex === undefined) continue;
    if (optionsIndex >= 0 && hasOptionsBinding(call, optionsIndex, checker)) return;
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

// A transaction is bound to its callback parameters, its unmanaged client, or its session.
function transactionBindings(chain: readonly EnclosingTransaction[], checker: CheckerAdapter): Set<SymbolAdapter> {
  const bindings = new Set<SymbolAdapter>();
  for (const { opener, callback, clientBinding } of chain) {
    if (clientBinding) bindings.add(clientBinding);
    for (const parameter of callback?.parameters ?? []) {
      const binding = ts.isIdentifier(parameter.name) && symbolOf(parameter.name, checker);
      if (binding) bindings.add(binding);
    }
    const callee = ts.skipOuterExpressions(opener.expression);
    if (methodName(opener) !== 'withTransaction' || !ts.isPropertyAccessExpression(callee)) continue;
    const session = ts.skipOuterExpressions(callee.expression);
    const binding = ts.isIdentifier(session) && symbolOf(session, checker);
    if (binding) bindings.add(binding);
  }
  return bindings;
}

function message(write: LibraryWrite, transactionLibrary: TransactionLibrary, client: string | undefined): string {
  const handle = client ? `the transaction's \`${client}\`` : 'the transaction';
  return `Awaiting \`${write.label}\` inside a ${transactionLibrary.name} transaction writes through ${write.library.name} without ${handle}, so it runs outside the transaction on another pooled connection or session. It is not rolled back when the transaction fails, it can wait on rows the transaction has locked, and each request holds two connections. ${FIXES[write.library.name]}`;
}

// Where the node sits in the caller: a named callback body runs at the transaction call that passes
// it, not at the body's declaration position, so its parents are checked at that invocation. An
// inline callback is part of the opening call, so its own position already orders it in the caller.
function coverageNode(innermost: EnclosingTransaction, node: Node): Node {
  const { callback, opener } = innermost;
  if (!callback) return node;
  if (
    opener.getSourceFile() === callback.getSourceFile() &&
    opener.getStart() <= callback.getStart() &&
    callback.end <= opener.end
  )
    return node;
  return opener;
}

// The transaction paths around a node and the ones they nest in as savepoints, innermost first. A
// transaction whose unmanaged range already ended before the node does not nest it: committing an
// alias ends the transaction it captured, not a later one that the same binding was assigned.
function transactionChains(
  innermost: EnclosingTransaction,
  node: CallExpression | TaggedTemplateExpression,
  checker: CheckerAdapter,
): EnclosingTransaction[][] {
  const chains: EnclosingTransaction[][] = [];
  function extend(chain: EnclosingTransaction[], visited: Set<CallExpression>, child: Node): void {
    const current = chain[chain.length - 1];
    const covered = coverageNode(current, child);
    const parents = enclosingTransactions(current.opener, checker).filter(
      (parent) => !visited.has(parent.opener) && stillCovers(covered, parent),
    );
    if (parents.length === 0) {
      chains.push(chain);
      return;
    }
    for (const parent of parents) {
      const nextVisited = new Set(visited);
      nextVisited.add(parent.opener);
      extend([...chain, parent], nextVisited, covered);
    }
  }
  extend([innermost], new Set([innermost.opener]), node);
  return chains;
}

// An unmanaged range holds the node only while it is open: not after its end, and not in a stretch
// that a commit on another branch already closed.
function stillCovers(node: Node, transaction: EnclosingTransaction): boolean {
  const { span } = transaction;
  if (!span) return true;
  if (node.getSourceFile() !== transaction.opener.getSourceFile()) return false;
  const position = node.getStart();
  return (
    span.start <= position &&
    node.end <= span.end &&
    !span.committed.some(({ from, to }) => from <= position && node.end <= to)
  );
}

// A builder write runs on the handle of one of the transactions it sits in, not on that transaction.
function runsOnOpenerHandle(node: Expression, chain: readonly EnclosingTransaction[], checker: CheckerAdapter) {
  const writeHandles = handleTexts(node);
  return chain.some(({ opener }) => {
    const openerHandles = handleTexts(opener);
    return writeHandles.some((text) => openerHandles.includes(text)) && sameRootBinding(node, opener, checker);
  });
}

// Overridden binding steps (such as `.session(session).session(null)`) do not bind the write.
function mentionsActiveBinding(
  node: CallExpression | TaggedTemplateExpression,
  bindings: ReadonlySet<SymbolAdapter>,
  checker: CheckerAdapter,
): boolean {
  if (ts.isTaggedTemplateExpression(node)) return mentions(node, bindings, checker);
  for (const call of chainCalls(node)) {
    if (BINDING_STEPS.has(methodName(call) ?? '')) continue;
    if (call.arguments.some((argument) => mentions(argument, bindings, checker))) return true;
  }
  return mentions(rootExpression(node), bindings, checker);
}

function rootExpression(expression: Expression): Expression {
  let root: Expression = ts.skipOuterExpressions(expression);
  while (ts.isCallExpression(root) || ts.isPropertyAccessExpression(root) || ts.isElementAccessExpression(root)) {
    root = ts.skipOuterExpressions(root.expression);
  }
  return root;
}

function escapesOnChain(
  node: CallExpression | TaggedTemplateExpression,
  write: LibraryWrite,
  rawChain: readonly EnclosingTransaction[],
  context: PerformanceRuleContext,
): boolean {
  const { checker } = context;
  const chain = rawChain.filter((enclosing) => libraryOf(enclosing.opener, checker)?.family === write.library.family);
  const bindings = transactionBindings(chain, checker);
  if (bindings.size > 0 && mentionsActiveBinding(node, bindings, checker)) return false;
  if (write.sameHandle) {
    if (!runsOnOpenerHandle(node, chain, checker)) return false;
  } else if (!isSharedReceiver(node, checker) && !isClassReference(node, checker)) return false;
  // The package default's setting does not route a separate Mongoose instance's writes.
  if (
    write.library.name === 'Mongoose' &&
    usesSeparateMongooseInstance([node, ...chain.map(({ opener }) => opener)], checker)
  )
    return true;
  return !isContextRouted(write.library.name, context, node.getSourceFile());
}

function escapingTransaction(
  node: CallExpression | TaggedTemplateExpression,
  write: LibraryWrite,
  transactions: readonly EnclosingTransaction[],
  context: PerformanceRuleContext,
): { transaction: EnclosingTransaction; library: TransactionLibrary } | undefined {
  const { checker } = context;
  for (const transaction of transactions) {
    if (transaction.beforeHandlerRollback) continue;
    const library = libraryOf(transaction.opener, checker);
    if (!library || write.library.family !== library.family) continue;
    if (transactionChains(transaction, node, checker).some((chain) => escapesOnChain(node, write, chain, context))) {
      return { transaction, library };
    }
  }
}

function checkLibraryTransactionEscape(
  node: CallExpression | TaggedTemplateExpression,
  context: PerformanceRuleContext,
) {
  const { checker } = context;
  if (testPathKindInProject(node.getSourceFile().fileName, testRelativePath)) return;
  // Most awaited calls run outside a transaction, so that is ruled out before resolving the chain.
  // A write in a catch or finally block before the rollback is often meant to outlive it.
  const transactions = awaitedTransactions(node, checker);
  if (transactions.length === 0) return;
  const write = ts.isTaggedTemplateExpression(node) ? templateWrite(node, checker) : chainWrite(node, checker);
  if (!write) return;
  const escaped = escapingTransaction(node, write, transactions, context);
  if (!escaped) return;
  const reportNode = ts.isTaggedTemplateExpression(node) ? node.tag : node.expression;
  context.report(reportNode, RULE_ID, message(write, escaped.library, escaped.transaction.client));
}

export { checkLibraryTransactionEscape };

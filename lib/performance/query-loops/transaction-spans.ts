import { ts } from '../../shared/analysis/compiler.js';
import { declarationOf, isInPackages } from './package-declarations.js';
import { libraryTransactionEnd, libraryTransactionStart, methodName } from './library-transactions.js';
import { maskSql } from './transaction-flow.js';
import type { CallExpression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

/** The source range between `startTransaction()` and `commitTransaction()` on one client. */
interface TransactionSpan {
  client: string;
  clientBinding: SymbolAdapter;
  opener: CallExpression;
  start: number;
  end: number;
  rollback: boolean;
  // Ranges after an earlier commit of the same start on another branch, up to the end of its block.
  committed: readonly { from: number; to: number }[];
}

const POSTGRES_PACKAGES = ['pg/', '@types/pg/'];
const TYPEORM_PACKAGES = ['typeorm/'];
const SQL_COMMENT_START = /\/\*|--/;
const BEGIN_SQL = /^\s*(?:begin|start\s+transaction)\b/i;
// COMMIT, END, ROLLBACK or ABORT ends the transaction; ROLLBACK TO a savepoint does not.
const COMMIT_SQL = /^\s*(?:commit|end)\b/i;
const ROLLBACK_SQL = /^\s*(?:abort|rollback(?!\s+(?:work\s+|transaction\s+)?to\b))\b/i;

const queryRunnerSpans = new WeakMap<FunctionWithBody, TransactionSpan[]>();

function queryRunnerCall(node: Node, checker: CheckerAdapter, method: string): Identifier | undefined {
  if (!ts.isCallExpression(node)) return;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== method) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (!ts.isIdentifier(receiver) || !isInPackages(declarationOf(node, checker), TYPEORM_PACKAGES)) return;
  return receiver;
}

// `client.query('BEGIN')` or `client.query('COMMIT')` on a checked-out pg client.
function postgresControlCall(node: Node, checker: CheckerAdapter, statement: RegExp): Identifier | undefined {
  if (!ts.isCallExpression(node)) return;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'query') return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  const [sql] = node.arguments;
  if (!ts.isIdentifier(receiver) || !sql || !ts.isStringLiteralLike(sql)) return;
  if (!statement.test(SQL_COMMENT_START.test(sql.text) ? maskSql(sql.text) : sql.text)) return;
  if (!isInPackages(declarationOf(node, checker), POSTGRES_PACKAGES)) return;
  return receiver;
}

/** The client a start binds, and whether it is one persistent handle or a captured transaction object. */
interface TransactionStart {
  client: Identifier;
  // A pg client, QueryRunner or mysql2 connection stays the same handle across transactions. A Knex
  // or Sequelize `transaction()` returns a new object each time, so an alias captured the old one.
  persistent: boolean;
}

function transactionStart(node: Node, checker: CheckerAdapter): TransactionStart | undefined {
  const queryRunner = queryRunnerCall(node, checker, 'startTransaction');
  if (queryRunner) return { client: queryRunner, persistent: true };
  const postgres = postgresControlCall(node, checker, BEGIN_SQL);
  if (postgres) return { client: postgres, persistent: true };
  const client = libraryTransactionStart(node, checker);
  if (!client) return;
  return { client, persistent: ts.isCallExpression(node) && methodName(node) === 'beginTransaction' };
}

function transactionEnd(node: Node, checker: CheckerAdapter): { client: Identifier; rollback: boolean } | undefined {
  if (!ts.isCallExpression(node)) return;
  const libraryClient = libraryTransactionEnd(node, checker);
  if (libraryClient) return { client: libraryClient, rollback: methodName(node) === 'rollback' };
  const committed =
    queryRunnerCall(node, checker, 'commitTransaction') ?? postgresControlCall(node, checker, COMMIT_SQL);
  if (committed) return { client: committed, rollback: false };
  const rolledBack =
    queryRunnerCall(node, checker, 'rollbackTransaction') ?? postgresControlCall(node, checker, ROLLBACK_SQL);
  if (rolledBack) return { client: rolledBack, rollback: true };
}

// The end of the branch a commit sits on: its block, its switch case, or the statement itself in the unbraced
// body of an `if` (`if (done) await trx.commit();` leaves the main path inside the transaction).
function branchEnd(commit: Node): number | undefined {
  for (let child: Node = commit, parent = commit.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isCaseClause(parent) || ts.isDefaultClause(parent)) return parent.end;
    if (ts.isIfStatement(parent) && child !== parent.expression) return child.end;
    if (!ts.isBlock(parent)) continue;
    const holder = parent.parent;
    // Plain lexical blocks do not end a branch. Keep the boundary of a handler, loop or function body.
    if (
      ts.isTryStatement(holder) ||
      ts.isCatchClause(holder) ||
      ts.isIterationStatement(holder, false) ||
      ts.isLabeledStatement(holder) ||
      ts.isFunctionLike(holder)
    )
      return parent.end;
  }
}

// A commit or rollback through `const alias = client` ends the transaction `client` started. The
// alias keeps the handle value it captured: `capturedAt` is where it read that value, so a later
// assignment to the original binding does not make the alias commit the new transaction.
interface HandleBinding {
  binding: SymbolAdapter;
  capturedAt: number | undefined;
}

function handleBinding(client: Identifier, checker: CheckerAdapter): HandleBinding | undefined {
  let binding = checker.getSymbolAtLocation(client);
  const seen = new Set<SymbolAdapter>();
  let capturedAt: number | undefined;
  while (binding && !seen.has(binding)) {
    seen.add(binding);
    const declaration = binding.valueDeclaration ?? binding.declarations?.[0];
    const initializer = declaration && ts.isVariableDeclaration(declaration) && declaration.initializer;
    const value = initializer && ts.skipOuterExpressions(initializer);
    if (!value || !ts.isIdentifier(value) || value.getSourceFile() !== client.getSourceFile()) break;
    const target = checker.getSymbolAtLocation(value);
    if (!target || target === binding) break;
    capturedAt = value.getStart();
    binding = target;
  }
  return binding ? { binding, capturedAt } : undefined;
}

// Source ranges between the start and the commit of a transaction in one function body.
function transactionSpans(owner: FunctionWithBody, checker: CheckerAdapter): TransactionSpan[] {
  const known = queryRunnerSpans.get(owner);
  if (known) return known;
  const starts: {
    client: string;
    binding: SymbolAdapter;
    persistent: boolean;
    opener: CallExpression;
    start: number;
    committed: { from: number; to: number }[];
    ended: boolean;
  }[] = [];
  const spans: TransactionSpan[] = [];
  (function visit(node: Node): void {
    if (node !== owner.body && ts.isFunctionLike(node)) return;
    const started = transactionStart(node, checker);
    const startBinding = started && checker.getSymbolAtLocation(started.client);
    if (started && startBinding && ts.isCallExpression(node))
      starts.push({
        client: started.client.text,
        binding: startBinding,
        persistent: started.persistent,
        opener: node,
        start: node.end,
        committed: [],
        ended: false,
      });
    const ended = transactionEnd(node, checker);
    const handle = ended && handleBinding(ended.client, checker);
    // The innermost transaction this handle left open. When all its starts already ended, the latest
    // one pairs instead: a commit on one branch does not close another branch's transaction. A start
    // after the alias captured the handle belongs to a later transaction the alias never held, but a
    // persistent client is one handle, so the alias still names its later transaction.
    const startsOfHandle = handle ? starts.filter((span) => span.binding === handle.binding) : [];
    const captured = handle?.capturedAt;
    const capturedStarts =
      captured === undefined
        ? startsOfHandle
        : startsOfHandle.filter((span) => span.persistent || span.opener.getStart() <= captured);
    const pairing = capturedStarts.length > 0 ? capturedStarts : startsOfHandle;
    const open = pairing.findLast((span) => !span.ended);
    const paired = open ?? pairing[pairing.length - 1];
    if (ended && handle && paired) {
      spans.push({
        client: paired.client,
        clientBinding: paired.binding,
        opener: paired.opener,
        start: paired.start,
        end: node.getStart(),
        rollback: ended.rollback,
        committed: [...paired.committed],
      });
      paired.ended = true;
      // A later commit of the same start sits on another branch; the rest of this commit's block runs
      // after the transaction ended. An outer start of the same handle is still open, so its window
      // keeps covering the work between the two ends (nesting savepoints or a reassigned handle).
      const outerStillOpen = starts.some((span) => span.binding === handle.binding && !span.ended);
      const to = outerStillOpen ? undefined : branchEnd(node);
      if (to !== undefined) paired.committed.push({ from: node.end, to });
    }
    ts.forEachChild(node, visit);
  })(owner.body);
  queryRunnerSpans.set(owner, spans);
  return spans;
}

export { transactionSpans };

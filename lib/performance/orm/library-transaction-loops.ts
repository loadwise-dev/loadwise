import { ts } from '../../shared/analysis/compiler.js';
import { libraryOf, methodName, transactionOpener } from '../query-loops/library-transactions.js';
import { transactionSpans } from '../query-loops/transaction-io.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

/**
 * The library of a transaction a statement expression opens, other than TypeORM: a callback
 * transaction, or a Prisma `$transaction([...])` batch.
 */
function libraryTransactionName(expression: Expression, checker: CheckerAdapter): string | undefined {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call)) return;
  const opened = transactionOpener(call, checker)?.library.name;
  if (opened) return opened;
  if (methodName(call) !== '$transaction' || !call.arguments.length) return;
  return libraryOf(call, checker)?.name === 'Prisma' ? 'Prisma' : undefined;
}

/**
 * The library of an unmanaged transaction a function body opens and commits: pg `BEGIN` and
 * `COMMIT`, mysql2 `beginTransaction()` and `commit()`, or a Knex or Sequelize transaction object.
 */
function spanTransactionName(body: FunctionWithBody, checker: CheckerAdapter): string | undefined {
  for (const span of transactionSpans(body, checker)) {
    const name = libraryOf(span.opener, checker)?.name;
    if (name) return name;
  }
}

function loopMessage(name: string, library: string, isolated: boolean): string {
  return isolated
    ? `${name}() opens a ${library} transaction for every item, costing a transaction start and commit round trip per item on top of the work inside. The per-item try/catch keeps one failed item from undoing the others, so do not just wrap the loop in one transaction: load the per-item reads in bulk before the loop, or process bounded chunks in one transaction.`
    : `${name}() can open a ${library} transaction on every iteration, costing a transaction start and commit round trip per item. Open one transaction around the loop, or process bounded chunks with one batched write; keep per-item rollback needs.`;
}

export { libraryTransactionName, loopMessage as libraryLoopMessage, spanTransactionName };

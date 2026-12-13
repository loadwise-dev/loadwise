import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { findRepeatOwner, outerExpression } from '../collections/repeated.js';
import { isBatchCollection, shouldReportLoopQuery } from '../query-loops/query-loops.js';
import { catchesItemFailure } from '../query-loops/sequential-loops.js';
import type {
  Block,
  CallExpression,
  Expression,
  MethodDeclaration,
  Node,
  PropertyAccessExpression,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { MethodCall } from '../types/method-call.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { hasBitFlag, isMemberCall } from '../../shared/analysis/ast-helpers.js';
import { libraryLoopMessage, libraryTransactionName, spanTransactionName } from './library-transaction-loops.js';
import { cacheWithin } from './scoped-caches.js';

type MethodWithBody = MethodDeclaration & { body: Block };

/** A per-item call of a private method that only runs a transaction. */
interface TransactionLoopTarget {
  access: PropertyAccessExpression;
  owner: RepeatOwner;
  savepointManager: string | undefined;
  library: string;
}

/** The transaction a helper runs: a TypeORM `transaction()` call, or another library's. */
interface ExecutedTransaction {
  typeorm: MethodCall | undefined;
  library: string;
}

function isMethodWithBody(node: Node): node is MethodWithBody {
  return ts.isMethodDeclaration(node) && node.body !== undefined;
}

function typeormTransactionCall(expression: Expression, checker: CheckerAdapter): MethodCall | undefined {
  const call = ts.skipOuterExpressions(expression);
  if (!isMemberCall(call)) return;
  if (call.expression.name.text !== 'transaction' || !call.arguments.length) return;
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isMethodDeclaration(declaration)) return;
  const owner = declaration.parent;
  if (
    !ts.isClassDeclaration(owner) ||
    owner.name === undefined ||
    !['DataSource', 'EntityManager'].includes(owner.name.text)
  )
    return;
  const file = declaration.getSourceFile();
  const path = normalizeSlashes(file.fileName);
  const marker = '/node_modules/';
  const start = path.lastIndexOf(marker);
  const isTypeormDeclaration =
    file.isDeclarationFile && start >= 0 && path.slice(start + marker.length).startsWith('typeorm/');
  return isTypeormDeclaration ? call : undefined;
}

function isTypeormTransaction(expression: Expression, checker: CheckerAdapter): boolean {
  return typeormTransactionCall(expression, checker) !== undefined;
}

// The expression a statement runs: a returned or evaluated expression, or the initializer of a
// single declaration (`const result = await db.transaction(...)` before `return result`).
function statementExpression(statement: Statement): Expression | undefined {
  if (ts.isReturnStatement(statement) || ts.isExpressionStatement(statement)) return statement.expression;
  if (!ts.isVariableStatement(statement)) return;
  const [declaration, ...others] = statement.declarationList.declarations;
  return others.length ? undefined : declaration?.initializer;
}

// The transaction a method runs as its work, if it only wraps one, or an unmanaged transaction it
// opens and commits.
function executedTransaction(method: MethodWithBody, checker: CheckerAdapter): ExecutedTransaction | undefined {
  for (const statement of method.body.statements) {
    const written = statementExpression(statement);
    if (written || ts.isReturnStatement(statement)) {
      let expression = written && ts.skipOuterExpressions(written);
      if (expression && ts.isAwaitExpression(expression)) expression = expression.expression;
      const transaction = expression && typeormTransactionCall(expression, checker);
      if (transaction) return { typeorm: transaction, library: 'TypeORM' };
      const library = expression && libraryTransactionName(expression, checker);
      if (library) return { typeorm: undefined, library };
      if (ts.isReturnStatement(statement)) return;
    }
    if (ts.isThrowStatement(statement)) return;
  }
  const library = spanTransactionName(method, checker);
  return library ? { typeorm: undefined, library } : undefined;
}

// `manager.transaction()` on a manager parameter that the loop fills with the manager of an
// enclosing
// `transaction(async (manager) => ...)` callback: TypeORM runs the nested call as a SAVEPOINT.
function nestedManager(
  call: CallExpression,
  method: MethodWithBody,
  transaction: MethodCall,
  checker: CheckerAdapter,
): string | undefined {
  const receiver = ts.skipOuterExpressions(transaction.expression.expression);
  if (!ts.isIdentifier(receiver)) return;
  const index = method.parameters.findIndex(
    (parameter) => ts.isIdentifier(parameter.name) && parameter.name.text === receiver.text,
  );
  const argument = index >= 0 && call.arguments[index] && ts.skipOuterExpressions(call.arguments[index]);
  if (!argument || !ts.isIdentifier(argument)) return;
  const parameter = checker.getSymbolAtLocation(argument)?.valueDeclaration;
  const callback = parameter && ts.isParameter(parameter) ? parameter.parent : undefined;
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  const opener = outerExpression(callback).parent;
  if (ts.isCallExpression(opener) && isTypeormTransaction(opener, checker)) return receiver.text;
}

function receivesBatch(argument: Expression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (isBatchCollection(argument, owner, checker)) return true;
  // A row worker and a chunk worker can be called with the same map/forEach syntax.
  if (!ts.isFunctionLike(owner)) return false;
  const symbol = checker.getTypeAtLocation(argument).getSymbol();
  return (
    (symbol?.name === 'Array' || symbol?.name === 'ReadonlyArray') &&
    symbol.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile())) === true
  );
}

// The transaction call resolves through the receiver's declaration, which can live in another file.
const transactionWrappersByChecker = new WeakMap<
  CheckerAdapter,
  WeakMap<MethodWithBody, ExecutedTransaction | undefined>
>();

// The private same-class method a per-item loop calls when that method only runs a TypeORM
// transaction.
function transactionLoopTarget(call: CallExpression, checker: CheckerAdapter): TransactionLoopTarget | undefined {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || access.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  if (!ts.isAwaitExpression(call.parent) || !call.arguments.length) return;
  const owner = findRepeatOwner(call, checker);
  if (!owner || !shouldReportLoopQuery(call, checker, { owner })) return;
  // An explicit retry or polling loop can require a fresh transaction on each attempt.
  if (
    !ts.isFunctionLike(owner) &&
    !ts.isForOfStatement(owner) &&
    !(
      ts.isForStatement(owner) &&
      owner.condition &&
      ts.isBinaryExpression(owner.condition) &&
      ts.isPropertyAccessExpression(owner.condition.right) &&
      owner.condition.right.name.text === 'length'
    )
  )
    return;
  const method = checker.getSymbolAtLocation(access.name)?.valueDeclaration;
  if (!method || !isMethodWithBody(method) || method.asteriskToken) return;
  if (
    !hasBitFlag(ts.getCombinedModifierFlags(method), ts.ModifierFlags.Private) &&
    !ts.isPrivateIdentifier(method.name)
  )
    return;
  if (method.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.Decorator)) return;
  if (method.parent !== ts.findAncestor(call, ts.isClassLike)) return;
  const transactionWrappers = cacheWithin(transactionWrappersByChecker, checker);
  if (!transactionWrappers.has(method)) transactionWrappers.set(method, executedTransaction(method, checker));
  const transaction = transactionWrappers.get(method);
  if (!transaction || call.arguments.some((argument) => receivesBatch(argument, owner, checker))) return;
  const savepointManager = transaction.typeorm && nestedManager(call, method, transaction.typeorm, checker);
  return { access, owner, savepointManager, library: transaction.library };
}

function loopMessage(name: string, isolated: boolean, savepointManager: string | undefined): string {
  if (savepointManager) {
    const nested = `${name}() runs \`${savepointManager}.transaction()\` on the surrounding transaction's manager for every item, which TypeORM sends as a SAVEPOINT and RELEASE SAVEPOINT round trip pair per item on top of the work inside.`;
    return isolated
      ? `${nested} The savepoint and the per-item try/catch keep one failed item from undoing the others, so keep them where rows can fail; to cut round trips, load the per-item reads in bulk before the loop or validate rows up front.`
      : `${nested} Nothing in the loop catches a failed item, so the savepoint isolates nothing and the error still rolls back the outer transaction: run the work on the outer manager directly, or batch it with \`manager.insert()\`.`;
  }
  // A per-item try/catch keeps one failed item from rolling back the others, which one transaction
  // around the loop would break, so the advice differs.
  return isolated
    ? `${name}() opens a TypeORM transaction for every item, costing a BEGIN and COMMIT round trip per item on top of the work inside. The per-item try/catch keeps one failed item from undoing the others, so do not just wrap the loop in one transaction: load the per-item reads in bulk before the loop, or process bounded chunks in one transaction with a savepoint per item.`
    : `${name}() can open a TypeORM transaction on every iteration, costing a BEGIN and COMMIT round trip per item. Open one transaction around the loop, or process bounded chunks with \`manager.insert()\`; keep per-item rollback needs.`;
}

function createTransactionLoopCheck(
  sourceFile: SourceFile,
  checker: CheckerAdapter,
): ((call: CallExpression, context: PerformanceRuleContext) => void) | undefined {
  // The call and the implementation must occur in this file.
  if (!/transaction|begin/i.test(sourceFile.text)) return;
  return (call: CallExpression, context: PerformanceRuleContext) => {
    const target = transactionLoopTarget(call, checker);
    if (!target) return;
    const name = target.access.name.text;
    const isolated = catchesItemFailure(call, target.owner);
    if (target.library !== 'TypeORM') {
      context.report(target.access.name, 'orm-transaction-in-loop', libraryLoopMessage(name, target.library, isolated));
      return;
    }
    context.report(
      target.access.name,
      'typeorm-transaction-in-loop',
      loopMessage(name, isolated, target.savepointManager),
    );
  };
}

export { createTransactionLoopCheck, transactionLoopTarget };

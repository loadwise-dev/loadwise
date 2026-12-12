import type { Expression, NewExpression } from 'typescript';
import { isDefaultLibrary, ts } from '../performance/engine/compiler.js';
import { isUnshadowedGlobal, singleUseConstValue, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';

// Only credit a deadline when the race is the sole consumer. A second await on the original
// promise can still hang even if a timeout wins the race.
function racePeer(promise: NewExpression, checker: CheckerAdapter): Expression | undefined {
  const declaration = promise.parent;
  if (!ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return;
  const statements = statement.parent.statements;
  const next = statements[statements.indexOf(statement) + 1];
  if (!next || !ts.isReturnStatement(next) || !next.expression) return;
  const returned = unwrapExpression(next.expression);
  const call = ts.isAwaitExpression(returned) ? unwrapExpression(returned.expression) : returned;
  if (!ts.isCallExpression(call) || call.arguments.length !== 1) return;
  const method = call.expression;
  if (
    !ts.isPropertyAccessExpression(method) ||
    method.name.text !== 'race' ||
    !isUnshadowedGlobal(method.expression, 'Promise', checker)
  )
    return;
  const signature = checker.getResolvedSignature(call)?.declaration;
  if (!signature || !isDefaultLibrary(checker, signature.getSourceFile())) return;
  const entries = unwrapExpression(call.arguments[0]);
  if (!ts.isArrayLiteralExpression(entries) || entries.elements.length !== 2) return;
  const [a, b] = entries.elements.map((entry) => singleUseConstValue(entry, checker));
  return a === promise ? b : b === promise ? a : undefined;
}

export function raceTimeoutExecutor(promise: NewExpression, checker: CheckerAdapter) {
  const peer = racePeer(promise, checker);
  if (!peer || !ts.isNewExpression(peer) || !isUnshadowedGlobal(peer.expression, 'Promise', checker)) return;
  const executor = unwrapExpression(peer.arguments?.[0]);
  if (
    !executor ||
    !(ts.isArrowFunction(executor) || ts.isFunctionExpression(executor)) ||
    executor.modifiers?.length ||
    ('asteriskToken' in executor && executor.asteriskToken)
  )
    return;
  // A single timer registration cannot pass its handle to cancellation or settle another way first.
  if (!ts.isBlock(executor.body)) return executor;
  const statements = executor.body.statements;
  if (statements.length === 1 && ts.isExpressionStatement(statements[0])) return executor;
}

// A concrete payload narrows the warning, but the runtime object might still carry a hidden then.
export function typedRacePayload(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(value)) return false;
  const type = checker.getTypeAtLocation(value);
  return (
    !!(type.flags & ts.TypeFlags.Object) &&
    !!type.getSymbol() &&
    !type.getProperty('then') &&
    !checker.getIndexInfosOfType(type).length
  );
}

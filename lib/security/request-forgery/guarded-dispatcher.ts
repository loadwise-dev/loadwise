// A `fetch` call whose `dispatcher` option is an undici Agent built with a custom `connect` function.
// The connector decides which addresses the request may reach, redirect hops included. Its body is
// not checked here, so the finding stays visible with a reason.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { effectiveProperty, staticNullish, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../bindings.js';
import type { CallExpression, Expression, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const maxDepth = 4;

const guardedDispatcherReason =
  'The request goes through an undici dispatcher with a custom connect function. Confirm that it rejects private and loopback addresses on every connection, redirect hops included.';

function constValue(identifier: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isIdentifier(identifier)) return;
  let symbol = checker.getSymbolAtLocation(identifier);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) &&
    declaration.initializer
  )
    return unwrapExpression(declaration.initializer);
}

function returnedExpression(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration) || !('body' in declaration) || !declaration.body) return;
  const { body } = declaration;
  if (!ts.isBlock(body)) return unwrapExpression(body);
  const [statement] = body.statements;
  if (body.statements.length === 1 && ts.isReturnStatement(statement) && statement.expression)
    return unwrapExpression(statement.expression);
}

function optionsOf(argument: Expression | undefined, checker: CheckerAdapter): ObjectLiteralExpression | undefined {
  const value = argument && unwrapExpression(argument);
  const resolved = value && ts.isIdentifier(value) ? constValue(value, checker) : value;
  return resolved && ts.isObjectLiteralExpression(resolved) ? resolved : undefined;
}

function isCustomConnectAgent(expression: Expression, checker: CheckerAdapter, depth: number): boolean {
  const value = unwrapExpression(expression);
  if (depth >= maxDepth) return false;
  if (ts.isNewExpression(value)) {
    const callee = unwrapExpression(value.expression);
    const binding = ts.isIdentifier(callee) ? importedFrom(callee, checker) : undefined;
    const options = optionsOf(value.arguments?.[0], checker);
    if (binding?.module !== 'undici' || binding.exported !== 'Agent' || !options) return false;
    const connect = effectiveProperty(options, 'connect', { guardSpreadGetters: true });
    return connect !== undefined && connect !== 'unknown';
  }
  if (ts.isIdentifier(value)) {
    const initializer = constValue(value, checker);
    return initializer !== undefined && isCustomConnectAgent(initializer, checker, depth + 1);
  }
  if (ts.isCallExpression(value)) {
    const returned = returnedExpression(value, checker);
    return returned !== undefined && isCustomConnectAgent(returned, checker, depth + 1);
  }
  if (ts.isConditionalExpression(value)) {
    // An opt-out branch (`flag ? undefined : agent`) still leaves the guarded branch as the default.
    const branches = [value.whenTrue, value.whenFalse];
    const guarded = branches.filter((branch) => isCustomConnectAgent(branch, checker, depth + 1));
    return guarded.length > 0 && branches.every((branch) => guarded.includes(branch) || staticNullish(branch, checker));
  }
  return false;
}

function usesGuardedDispatcher(call: CallExpression, context: SecurityRuleContext): boolean {
  const options = optionsOf(call.arguments[1], context.checker);
  const dispatcher = options && effectiveProperty(options, 'dispatcher', { guardSpreadGetters: true });
  if (!dispatcher || dispatcher === 'unknown') return false;
  const value = ts.isPropertyAssignment(dispatcher)
    ? dispatcher.initializer
    : ts.isShorthandPropertyAssignment(dispatcher)
      ? dispatcher.name
      : undefined;
  return value !== undefined && isCustomConnectAgent(value, context.checker, 0);
}

export { guardedDispatcherReason, usesGuardedDispatcher };

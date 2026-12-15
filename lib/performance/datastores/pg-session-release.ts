import { ts } from '../../shared/analysis/compiler.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { newSessionEffects, recordSessionEffects } from './pg-session-sql.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  Statement,
  VariableDeclaration,
  VariableStatement,
} from 'typescript';
import type { RuleContext, SymbolAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

interface SessionReleaseContext {
  context: RuleContext;
  isCheckout: (call: CallExpression, pool: Expression) => boolean;
  isClientQuery: (call: CallExpression, client: Expression) => boolean;
  queryText: (call: CallExpression) => string | undefined;
}

function expressionCall(statement: Statement): CallExpression | undefined {
  if (!ts.isExpressionStatement(statement)) return;
  const expression = ts.skipOuterExpressions(statement.expression);
  const call = ts.isAwaitExpression(expression) ? ts.skipOuterExpressions(expression.expression) : expression;
  return ts.isCallExpression(call) ? call : undefined;
}

function checkoutDeclaration(
  declaration: VariableDeclaration,
  probe: SessionReleaseContext,
): VariableStatement | undefined {
  if (!declaration.initializer || !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return;
  const acquisition = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isAwaitExpression(acquisition)) return;
  const call = ts.skipOuterExpressions(acquisition.expression);
  if (!ts.isCallExpression(call)) return;
  const access = ts.skipOuterExpressions(call.expression);
  if (
    (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) ||
    staticMemberName(access) !== 'connect'
  )
    return;
  if (call.arguments.length || !probe.isCheckout(call, access.expression)) return;
  const statement = declaration.parent.parent;
  if (ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1) return statement;
}

function visiblePath(start: Statement, end: Statement): readonly Statement[] | undefined {
  const block = start.parent;
  if (!ts.isBlock(block)) return;
  const statementsAfterCheckout = block.statements.slice(block.statements.indexOf(start) + 1);
  if (end.parent === block) return statementsAfterCheckout.slice(0, statementsAfterCheckout.indexOf(end));
  const cleanup = end.parent;
  if (!ts.isBlock(cleanup) || !ts.isTryStatement(cleanup.parent)) return;
  const attempt = cleanup.parent;
  // The successful path reaches finally without executing the error handler.
  if (attempt.parent !== block || attempt.finallyBlock !== cleanup) return;
  const position = statementsAfterCheckout.indexOf(attempt);
  if (position < 0) return;
  return [
    ...statementsAfterCheckout.slice(0, position),
    ...attempt.tryBlock.statements,
    ...cleanup.statements.slice(0, cleanup.statements.indexOf(end)),
  ];
}

function statementMentionsClient(statement: Node, client: SymbolAdapter, context: RuleContext): boolean {
  if (
    ts.isIdentifier(statement) &&
    statement.text === client.name &&
    context.checker.getSymbolAtLocation(statement) === client
  )
    return true;
  return ts.forEachChild(statement, (child) => statementMentionsClient(child, client, context) || undefined) === true;
}

const eventMethods = new Set(['on', 'once', 'off', 'addListener', 'removeListener']);

function visibleClientSql(
  statement: Statement,
  client: SymbolAdapter,
  probe: SessionReleaseContext,
): string | undefined {
  const call = expressionCall(statement);
  const access = call && ts.skipOuterExpressions(call.expression);
  if (!access || (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access))) return;
  if (probe.context.checker.getSymbolAtLocation(ts.skipOuterExpressions(access.expression)) !== client) return;
  const method = staticMemberName(access);
  if (method && eventMethods.has(method)) {
    return call?.arguments.some((argument) => statementMentionsClient(argument, client, probe.context))
      ? undefined
      : '';
  }
  const expression = ts.isExpressionStatement(statement) && ts.skipOuterExpressions(statement.expression);
  if (
    method === 'query' &&
    expression &&
    ts.isAwaitExpression(expression) &&
    call &&
    probe.isClientQuery(call, access.expression)
  )
    return probe.queryText(call);
}

function releaseStatement(call: CallExpression): Statement | undefined {
  if (ts.isExpressionStatement(call.parent)) return call.parent;
  if (ts.isAwaitExpression(call.parent) && ts.isExpressionStatement(call.parent.parent)) return call.parent.parent;
}

// Follow only straight-line operations and an explicit finally block on one local checkout.
// Unknown control flow or a reference that could hand off the client ends the proof.
export function effectsAtOrdinaryRelease(call: CallExpression, receiver: Identifier, probe: SessionReleaseContext) {
  const destroy = call.arguments[0];
  if (destroy && ts.skipOuterExpressions(destroy).kind !== ts.SyntaxKind.FalseKeyword) return;
  const client = probe.context.checker.getSymbolAtLocation(receiver);
  const declaration = client?.valueDeclaration;
  const end = releaseStatement(call);
  if (!client || !declaration || !ts.isVariableDeclaration(declaration) || !end) return;
  const start = checkoutDeclaration(declaration, probe);
  const statements = start && visiblePath(start, end);
  if (!start || !statements) return;
  if (
    ts.isBlock(start.parent) &&
    start.parent.statements.some(
      (statement) => statement.end <= start.getStart() && statementMentionsClient(statement, client, probe.context),
    )
  )
    return;

  const effects = newSessionEffects();
  for (const statement of statements) {
    if (!statementMentionsClient(statement, client, probe.context)) continue;
    const sql = visibleClientSql(statement, client, probe);
    if (sql === undefined || !recordSessionEffects(sql, effects)) return;
  }
  return effects;
}

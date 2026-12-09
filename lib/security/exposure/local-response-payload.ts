// Proof of a definite write to a field of a local object before it is sent as a response.
import { ts } from '../../performance/engine/compiler.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { nameText, unwrap } from './literals.js';
import type { Expression, Identifier, Node, ObjectLiteralExpression, Statement, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

function isPrimitiveLiteral(expression: Expression): boolean {
  const value = unwrap(expression);
  return (
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword
  );
}

// A direct return or h3 createError with only this data reference and literal options. These shapes
// cannot execute another argument expression between the write and the consumption of the object.
function payloadUseStatement(reference: Identifier): Statement | undefined {
  let outer: Node = reference.parent;
  while (ts.isParenthesizedExpression(outer)) outer = outer.parent;
  if (ts.isReturnStatement(outer)) return outer;
  const property = reference.parent;
  if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
  const options = property.parent;
  if (!ts.isObjectLiteralExpression(options)) return;
  const call = options.parent;
  if (!ts.isCallExpression(call) || call.arguments.length !== 1) return;
  const callee = unwrap(call.expression);
  if (
    !ts.isIdentifier(callee) &&
    !(ts.isPropertyAccessExpression(callee) && ts.isIdentifier(unwrap(callee.expression)))
  )
    return;
  const statement = call.parent;
  if (!ts.isReturnStatement(statement) && !ts.isThrowStatement(statement)) return;
  if (
    options.properties.every(
      (entry) =>
        entry === property ||
        (ts.isPropertyAssignment(entry) && nameText(entry.name) !== undefined && isPrimitiveLiteral(entry.initializer)),
    )
  )
    return statement;
}

function assignedLiteralKey(
  statement: Statement,
  declaration: VariableDeclaration,
  checker: CheckerAdapter,
): string | undefined {
  if (!ts.isExpressionStatement(statement)) return;
  const assignment = unwrap(statement.expression);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = unwrap(assignment.left);
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return;
  const object = unwrap(target.expression);
  if (!ts.isIdentifier(object) || checker.getSymbolAtLocation(object)?.valueDeclaration !== declaration) return;
  if (isPrimitiveLiteral(assignment.right)) return staticMemberName(target);
}

function isAliasDeclaration(statement: Statement, declaration: VariableDeclaration, checker: CheckerAdapter): boolean {
  if (!ts.isVariableStatement(statement)) return false;
  const list = statement.declarationList;
  if (!hasBitFlag(list.flags, ts.NodeFlags.Const) || list.declarations.length !== 1) return false;
  const alias = list.declarations[0];
  if (!ts.isIdentifier(alias.name) || !alias.initializer) return false;
  const target = unwrap(alias.initializer);
  return ts.isIdentifier(target) && checker.getSymbolAtLocation(target)?.valueDeclaration === declaration;
}

function overwrittenKeys(reference: Identifier, body: ObjectLiteralExpression, checker: CheckerAdapter) {
  const declaration = body.parent;
  if (!ts.isVariableDeclaration(declaration)) return;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || list.declarations.length !== 1) return;
  const declared = list.parent;
  if (!ts.isVariableStatement(declared) || !ts.isBlock(declared.parent)) return;
  const used = payloadUseStatement(reference);
  if (!used || used.parent !== declared.parent) return;
  const statements = declared.parent.statements;
  const writeStart = statements.indexOf(declared) + 1;
  const writeEnd = statements.indexOf(used);
  if (writeStart >= writeEnd) return;

  const ownKeys = new Set<string>();
  for (const property of body.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    const key = nameText(property.name);
    if (key === undefined || key === '__proto__') return;
    ownKeys.add(key);
  }
  const written = new Set<string>();
  for (const statement of statements.slice(writeStart, writeEnd)) {
    if (isAliasDeclaration(statement, declaration, checker)) continue;
    const key = assignedLiteralKey(statement, declaration, checker);
    // An unmodelled statement may alias the object or replace a field again.
    if (key === undefined || !ownKeys.has(key)) return;
    written.add(key);
  }
  return written;
}

const suppressedNodes = new WeakMap<SecurityRuleContext, (node: Node) => boolean>();

function isSuppressedPayloadNode(node: Node, context: SecurityRuleContext): boolean {
  return suppressedNodes.get(context)?.(node) ?? false;
}

function localResponseContext(
  body: Expression,
  reference: Expression,
  context: SecurityRuleContext,
): SecurityRuleContext {
  if (!ts.isIdentifier(reference) || !ts.isObjectLiteralExpression(body)) return context;
  const overwritten = overwrittenKeys(reference, body, context.checker);
  if (!overwritten) return context;
  const isSuppressed = (node: Node) => {
    const property = ts.findAncestor(node, (candidate: Node) => candidate.parent === body);
    if (!property || (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property))) return false;
    const key = nameText(property.name);
    return key !== undefined && overwritten.has(key);
  };
  const wrapped: SecurityRuleContext = {
    ...context,
    report(node, ...details) {
      if (isSuppressed(node)) return;
      context.report(node, ...details);
    },
  };
  suppressedNodes.set(wrapped, isSuppressed);
  return wrapped;
}

export { isSuppressedPayloadNode, localResponseContext };

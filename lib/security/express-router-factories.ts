import { ts } from '../shared/analysis/compiler.js';
import { constInitializer, forEachExecutedNode, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  Block,
  CallExpression,
  Expression,
  ExpressionStatement,
  FunctionDeclaration,
  SwitchStatement,
  VariableDeclaration,
} from 'typescript';

// Only a synchronous factory whose sole return is this router can link a mount to its route declarations.
export function returnedRouter(factory: FunctionDeclaration, checker: CheckerAdapter): VariableDeclaration | undefined {
  const body = factory.body;
  if (!body || factory.asteriskToken || ts.getCombinedModifierFlags(factory) & ts.ModifierFlags.Async) return;
  const last = body.statements.at(-1);
  if (!last || !ts.isReturnStatement(last) || !last.expression || !ts.isIdentifier(last.expression)) return;
  const router = checker.getSymbolAtLocation(last.expression)?.valueDeclaration;
  if (
    !router ||
    !ts.isVariableDeclaration(router) ||
    !(router.parent.flags & ts.NodeFlags.Const) ||
    router.parent.parent.parent !== body
  )
    return;
  let otherReturn = false;
  forEachExecutedNode(body, (node) => {
    if (ts.isReturnStatement(node) && node !== last) otherReturn = true;
  });
  return otherReturn ? undefined : router;
}

function importedFactory(value: Expression, checker: CheckerAdapter): FunctionDeclaration | undefined {
  const call = unwrapExpression(value);
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) return;
  const symbol = checker.getSymbolAtLocation(call.expression);
  const specifier = symbol?.declarations?.[0];
  if (!symbol || !specifier || !ts.isImportSpecifier(specifier)) return;
  const module = specifier.parent.parent.parent.moduleSpecifier;
  if (
    specifier.isTypeOnly ||
    specifier.parent.parent.isTypeOnly ||
    !ts.isStringLiteral(module) ||
    !module.text.startsWith('.')
  )
    return;
  const factory = checker.getAliasedSymbol(symbol).valueDeclaration;
  return factory && ts.isFunctionDeclaration(factory) ? factory : undefined;
}

function switchCaseFactories(
  choose: SwitchStatement,
  matches: (expression: Expression) => boolean,
  checker: CheckerAdapter,
): FunctionDeclaration[] {
  const factories: FunctionDeclaration[] = [];
  const cases = new Set<string>();
  for (const clause of choose.caseBlock.clauses) {
    if (!ts.isCaseClause(clause) || !ts.isStringLiteralLike(clause.expression) || cases.has(clause.expression.text))
      return [];
    cases.add(clause.expression.text);
    const [set, stop] = clause.statements;
    if (
      clause.statements.length !== 2 ||
      !ts.isExpressionStatement(set) ||
      !ts.isBreakStatement(stop) ||
      stop.label ||
      !ts.isBinaryExpression(set.expression) ||
      set.expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
      !matches(set.expression.left)
    )
      return [];
    const factory = importedFactory(set.expression.right, checker);
    if (!factory) return [];
    factories.push(factory);
  }
  return factories;
}

function selectedLoopFactories(
  statement: ExpressionStatement,
  block: Block,
  value: Expression,
  checker: CheckerAdapter,
): FunctionDeclaration[] {
  if (!ts.isForOfStatement(block.parent) || !ts.isSourceFile(block.parent.parent) || !ts.isIdentifier(value)) return [];
  const position = block.statements.indexOf(statement);
  if (position < 3) return [];
  const [declare, choose, guard] = block.statements.slice(position - 3, position);
  if (
    !ts.isVariableStatement(declare) ||
    !(declare.declarationList.flags & ts.NodeFlags.Let) ||
    declare.declarationList.declarations.length !== 1 ||
    !ts.isSwitchStatement(choose) ||
    !ts.isIfStatement(guard) ||
    guard.elseStatement ||
    !ts.isPrefixUnaryExpression(guard.expression) ||
    guard.expression.operator !== ts.SyntaxKind.ExclamationToken ||
    !ts.isBlock(guard.thenStatement)
  )
    return [];
  const loop = block.parent;
  const source = unwrapExpression(loop.expression);
  const providers = ts.isIdentifier(source) ? constInitializer(source, checker) : source;
  const selector = unwrapExpression(choose.expression);
  if (
    !providers ||
    !ts.isCallExpression(providers) ||
    !ts.isVariableDeclarationList(loop.initializer) ||
    !ts.isPropertyAccessExpression(selector) ||
    !ts.isIdentifier(selector.expression) ||
    checker.getSymbolAtLocation(selector.expression)?.valueDeclaration !== loop.initializer.declarations[0]
  )
    return [];
  const binding = declare.declarationList.declarations[0];
  const matches = (expression: Expression) =>
    ts.isIdentifier(expression) && checker.getSymbolAtLocation(expression)?.valueDeclaration === binding;
  const exit = guard.thenStatement.statements.at(-1);
  if (
    binding.initializer ||
    !matches(value) ||
    !matches(guard.expression.operand) ||
    !exit ||
    !ts.isContinueStatement(exit) ||
    exit.label
  )
    return [];
  return switchCaseFactories(choose, matches, checker);
}

// Link the factory selected at this mount. Require a fresh binding, one assignment per case
// and a guard that skips unassigned iterations.
export function mountedFactories(call: CallExpression, checker: CheckerAdapter): FunctionDeclaration[] {
  const [prefix, value] = call.arguments;
  if (
    call.arguments.length !== 2 ||
    !ts.isExpressionStatement(call.parent) ||
    !(
      ts.isStringLiteralLike(prefix) ? prefix.text : ts.isTemplateExpression(prefix) ? prefix.head.text : ''
    ).startsWith('/')
  )
    return [];
  const block = call.parent.parent;
  if (ts.isSourceFile(block)) {
    const factory = importedFactory(value, checker);
    return factory ? [factory] : [];
  }
  return ts.isBlock(block) ? selectedLoopFactories(call.parent, block, value, checker) : [];
}

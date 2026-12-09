import { ts } from '../performance/engine/compiler.js';
import {
  effectiveProperty,
  outermostExpression,
  resolveImportedBinding,
  resolveRequiredModule,
  staticMemberName,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { identifiersByName } from '../performance/request/phase5-ast.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  ArrowFunction,
  CallExpression,
  ConstructorDeclaration,
  ExportDeclaration,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  MethodDeclaration,
  Node,
  SourceFile,
  VariableDeclaration,
  VariableStatement,
} from 'typescript';

type ActionFunction =
  FunctionDeclaration | FunctionExpression | ArrowFunction | MethodDeclaration | ConstructorDeclaration;
const KNEX_FILTERS = new Set(['where', 'whereIn', 'andWhere']);
const KNEX_FILTER_CHAIN = new Set([
  ...KNEX_FILTERS,
  'whereNot',
  'whereNotIn',
  'whereBetween',
  'whereNotBetween',
  'whereRaw',
  'whereNull',
  'whereNotNull',
  'whereExists',
  'whereNotExists',
  'whereLike',
  'whereILike',
  'andWhereIn',
  'andWhereNot',
  'andWhereNotIn',
  'andWhereBetween',
  'andWhereNotBetween',
  'andWhereRaw',
  'andWhereNull',
  'andWhereNotNull',
  'andWhereExists',
  'andWhereNotExists',
  'andWhereLike',
  'andWhereILike',
  'orWhere',
  'orWhereNot',
  'orWhereRaw',
  'orWhereNull',
  'orWhereNotNull',
  'orWhereIn',
  'orWhereNotIn',
  'orWhereBetween',
  'orWhereNotBetween',
  'orWhereExists',
  'orWhereNotExists',
  'orWhereLike',
  'orWhereILike',
  'limit',
  'orderBy',
  'returning',
  'transacting',
  'forUpdate',
  'forShare',
  'clearWhere',
  'clone',
  'modify',
]);
const MAX_VALUE_HOPS = 16;

function actionFunction(node: Node): node is ActionFunction {
  return (
    ts.isFunctionDeclaration(node) ||
    ts.isFunctionExpression(node) ||
    ts.isArrowFunction(node) ||
    ts.isMethodDeclaration(node)
  );
}

function readsDuringModuleInitialization(reference: Identifier, file: Node): boolean {
  if (reference.getSourceFile() !== file || ts.findAncestor(reference.parent, ts.isFunctionLike)) return false;
  const statement = ts.findAncestor(
    reference.parent,
    (node) => ts.isVariableStatement(node) || ts.isExpressionStatement(node),
  );
  return statement?.parent === file;
}

function moduleBindingValue(
  declaration: FunctionDeclaration | VariableDeclaration,
  initial: Node | undefined,
  reference: Identifier,
  checker: CheckerAdapter,
): Node | undefined {
  const isFunction = ts.isFunctionDeclaration(declaration);
  const file = isFunction ? declaration.parent : declaration.parent.parent.parent;
  if (!declaration.name || !ts.isIdentifier(declaration.name) || !ts.isSourceFile(file))
    return isFunction ? initial : undefined;
  const snapshot = reference !== declaration.name && readsDuringModuleInitialization(reference, file);
  const before = snapshot ? reference.getStart() : Number.POSITIVE_INFINITY;
  let value = initial;
  const matching = identifiersByName(file).get(declaration.name.text) ?? [];
  for (const occurrence of matching) {
    if (occurrence.getStart() >= before || symbolOf(occurrence, checker)?.valueDeclaration !== declaration) continue;
    const target = outermostExpression(occurrence);
    if (!ts.isAssignmentTarget(target)) continue;
    const assignment = target.parent;
    if (
      !ts.isBinaryExpression(assignment) ||
      assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
      !ts.isExpressionStatement(assignment.parent) ||
      assignment.parent.parent !== file
    )
      return;
    value = assignment.right;
  }
  return value;
}

// Resolve local and project-file imports through the compiler. Mutable values and declarations
// from dependencies are opaque to the route rule.
function declaredValue(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  let symbol = symbolOf(identifier, checker);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration) return;
  const file = declaration.getSourceFile();
  if (file.isDeclarationFile || /(?:^|[\\/])node_modules[\\/]/.test(file.fileName)) return;
  if (actionFunction(declaration) && declaration.body) {
    return ts.isFunctionDeclaration(declaration)
      ? moduleBindingValue(declaration, declaration, identifier, checker)
      : declaration;
  }
  if (ts.isVariableDeclaration(declaration)) {
    if (declaration.parent.flags & ts.NodeFlags.Const) return declaration.initializer;
    return moduleBindingValue(declaration, declaration.initializer, identifier, checker);
  }
}

function singleUseObject(receiver: Node, checker: CheckerAdapter) {
  const value = unwrapExpression(receiver);
  if (ts.isObjectLiteralExpression(value)) return value;
  if (!ts.isIdentifier(value)) return;
  const symbol = symbolOf(value, checker);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !(declaration.parent.flags & ts.NodeFlags.Const) ||
    declaration.getSourceFile() !== value.getSourceFile() ||
    ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export
  )
    return;
  const object = unwrapExpression(declaration.initializer);
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  // A const holds the same object, but aliases, exports and other calls can replace its methods.
  const references = identifiersByName(value.getSourceFile()).get(value.text) ?? [];
  if (
    references.some(
      (reference) => reference !== value && reference !== declaration.name && symbolOf(reference, checker) === symbol,
    )
  )
    return;
  return object;
}

function stableMember(access: Node, checker: CheckerAdapter): Node | undefined {
  if (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) return;
  const key = staticMemberName(access);
  const object = singleUseObject(access.expression, checker);
  if (!object || key === undefined) return;
  const property = effectiveProperty(object, key);
  if (!property || property === 'unknown') return;
  if (ts.isPropertyAssignment(property)) return property.initializer;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  return actionFunction(property) ? property : undefined;
}

// A local identity wrapper is provably transparent. Leave other wrappers unresolved because
// their returned function may have added a guard.
function transparentArgument(wrapper: Node, checker: CheckerAdapter): number | undefined {
  const handler = resolveRouteValue(wrapper, checker, false);
  if (
    !actionFunction(handler) ||
    !handler.body ||
    (ts.canHaveModifiers(handler) &&
      ts.getModifiers(handler)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
  )
    return;
  if ('asteriskToken' in handler && handler.asteriskToken) return;
  if (
    handler.parameters.some(
      (parameter) =>
        !ts.isIdentifier(parameter.name) ||
        parameter.name.text === 'this' ||
        parameter.initializer ||
        parameter.dotDotDotToken,
    )
  )
    return;
  const body = handler.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const value = unwrapExpression(
    ts.isBlock(body) ? (statement && ts.isReturnStatement(statement) ? statement.expression : undefined) : body,
  );
  if (!value || !ts.isIdentifier(value)) return;
  const position = handler.parameters.findIndex(
    (parameter) => ts.isIdentifier(parameter.name) && !parameter.dotDotDotToken && parameter.name.text === value.text,
  );
  return position < 0 ? undefined : position;
}

function resolveRouteValue(
  input: Node,
  checker: CheckerAdapter,
  followWrappers = true,
  onBudgetExhausted?: () => void,
): Node {
  let value = unwrapExpression(input);
  const seen = new Set<Node>();
  let completed = false;
  for (; seen.size < MAX_VALUE_HOPS && !seen.has(value);) {
    seen.add(value);
    let next: Node | undefined;
    if (ts.isIdentifier(value)) {
      next = declaredValue(value, checker);
    } else if (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) {
      next = stableMember(value, checker);
    } else if (followWrappers && ts.isCallExpression(value)) {
      const position = transparentArgument(value.expression, checker);
      if (position !== undefined && !value.arguments.some(ts.isSpreadElement)) next = value.arguments[position];
    }
    if (!next) {
      completed = true;
      break;
    }
    value = unwrapExpression(next);
  }
  if (!completed && !seen.has(value) && seen.size >= MAX_VALUE_HOPS) onBudgetExhausted?.();
  return value;
}

function isExported(declaration: FunctionDeclaration | VariableDeclaration): boolean {
  return (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0;
}

// Exported values by name. An export specifier stays anchored at the route, even when the
// checker resolves it to an implementation in a different project file.
function recordVariableExports(statement: VariableStatement, exports: Map<string, Node>): void {
  for (const declaration of statement.declarationList.declarations) {
    if (ts.isIdentifier(declaration.name) && isExported(declaration))
      exports.set(declaration.name.text, declaration.name);
  }
}

function recordNamedExports(statement: ExportDeclaration, exports: Map<string, Node>): void {
  const clause = statement.exportClause;
  if (statement.isTypeOnly || !clause || !ts.isNamedExports(clause)) return;
  for (const element of clause.elements) {
    if (!element.isTypeOnly) exports.set(element.name.text, element.name);
  }
}

function routeExports(sourceFile: SourceFile): Map<string, Node> {
  const exports = new Map<string, Node>();
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name && isExported(statement)) {
      const exportName =
        (ts.getCombinedModifierFlags(statement) & ts.ModifierFlags.Default) !== 0 ? 'default' : statement.name.text;
      exports.set(exportName, statement.name);
    } else if (ts.isVariableStatement(statement)) {
      recordVariableExports(statement, exports);
    } else if (ts.isExportDeclaration(statement)) {
      recordNamedExports(statement, exports);
    }
  }
  return exports;
}

function forwardedExport(
  sourceFile: SourceFile,
  name: string,
  checker: CheckerAdapter,
  active = new Set<SourceFile>(),
  onBudgetExhausted?: () => void,
): { value: Node; anchor: Node } | undefined {
  if (active.has(sourceFile)) return;
  if (active.size >= MAX_VALUE_HOPS) {
    onBudgetExhausted?.();
    return;
  }
  active.add(sourceFile);
  try {
    let result: { value: Node; anchor: Node } | undefined;
    for (const statement of sourceFile.statements) {
      if (
        !ts.isExportDeclaration(statement) ||
        statement.isTypeOnly ||
        statement.exportClause ||
        !statement.moduleSpecifier
      )
        continue;
      const project = checker.getSymbolAtLocation(statement.moduleSpecifier)?.declarations?.find(ts.isSourceFile);
      if (!project || project.isDeclarationFile || /(?:^|[\\/])node_modules[\\/]/.test(project.fileName)) continue;
      const value =
        routeExports(project).get(name) ?? forwardedExport(project, name, checker, active, onBudgetExhausted)?.value;
      if (!value) continue;
      if (result && resolveRouteValue(result.value, checker) !== resolveRouteValue(value, checker)) return;
      result = { value, anchor: statement };
    }
    return result;
  } finally {
    active.delete(sourceFile);
  }
}

function isKnexFactory(value: Node, checker: CheckerAdapter): boolean {
  return (resolveImportedBinding(value, checker) ?? resolveRequiredModule(value, checker))?.module === 'knex';
}

function isKnexBuilder(receiver: CallExpression, checker: CheckerAdapter): boolean {
  let builder: Node = receiver;
  const seen = new Set<Node>();
  while (ts.isCallExpression(builder) && !seen.has(builder)) {
    seen.add(builder);
    const callee = unwrapExpression(builder.expression);
    if (isKnexFactory(callee, checker)) return true;
    const initializer = resolveRouteValue(callee, checker, false);
    if (ts.isCallExpression(initializer) && isKnexFactory(unwrapExpression(initializer.expression), checker))
      return true;
    if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
    if (!KNEX_FILTER_CHAIN.has(staticMemberName(callee) ?? '')) return false;
    builder = resolveRouteValue(callee.expression, checker, false);
  }
  return false;
}

function routeLocalsArgument(argument: Expression, handler: ActionFunction, checker: CheckerAdapter): boolean {
  let root = argument;
  if (ts.isPropertyAccessExpression(argument) || ts.isElementAccessExpression(argument)) {
    if (staticMemberName(argument) !== 'locals') return false;
    root = unwrapExpression(argument.expression);
  } else if (!ts.isIdentifier(argument) || argument.text !== 'locals') {
    return false;
  }
  if (!ts.isIdentifier(root)) return false;
  let declaration = checker.getSymbolAtLocation(root)?.valueDeclaration;
  while (declaration && ts.isBindingElement(declaration)) declaration = declaration.parent.parent;
  return Boolean(declaration && ts.isParameter(declaration) && declaration.parent === handler);
}

export {
  actionFunction,
  forwardedExport,
  isKnexBuilder,
  KNEX_FILTERS,
  resolveRouteValue,
  routeExports,
  routeLocalsArgument,
};
export type { ActionFunction };

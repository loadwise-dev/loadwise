import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  outermostExpression,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { typeFromPackage } from '../../performance/analysis/package-types.js';
import { declaredInPackage, stringValue } from '../../performance/schema/ts-helpers.js';
import { resolvedDeclaration } from './object-filter.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionExpression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const { plain } = scopeEvidence();

export const knexPackages = ['knex'];
export const knexJoins = /Join$|^join(?:Raw)?$/;

// `'invoice'` or `'invoice as i'`: the table and its optional alias.
const tableReference = /^([a-z_]\w*(?:\.[a-z_]\w*)?)(?:\s+as\s+([a-z_$][\w$]*))?$/i;
const tableSteps = new Set(['from', 'table', 'into', 'fromRaw']);

export interface Step {
  conditional?: boolean;
  name: string;
  call: CallExpression;
}

export interface TableTarget {
  table: string;
  alias: string | undefined;
  requireQualifier?: boolean;
  unknownAlias?: boolean;
  maybeOverridden?: boolean;
}

export interface KnexQuery {
  tables: TableTarget[];
  steps: Step[];
  site: Node;
}

export function isKnexMethod(name: Node, checker: CheckerAdapter): boolean {
  return declaredInPackage(name, checker, knexPackages);
}

function isKnexInstance(node: Expression, checker: CheckerAdapter): boolean {
  return typeFromPackage(checker.getTypeAtLocation(node), knexPackages, ['Knex', 'Transaction']);
}

function collectAliases(object: ObjectLiteralExpression, aliases: Set<string>): number {
  let unresolvedAliases = 0;
  for (const property of object.properties) {
    if (ts.isSpreadAssignment(property)) {
      const spread = ts.skipOuterExpressions(property.expression);
      if (ts.isObjectLiteralExpression(spread)) unresolvedAliases += collectAliases(spread, aliases);
      // An opaque spread can contribute multiple aliases.
      else unresolvedAliases += 2;
      continue;
    }
    const name = staticPropertyName(property.name);
    if (name === undefined) {
      unresolvedAliases++;
      continue;
    }
    if (name === '__proto__' && ts.isPropertyAssignment(property) && !ts.isComputedPropertyName(property.name))
      continue;
    aliases.add(name);
  }
  return unresolvedAliases;
}

function tableReferenceText(argument: Expression | undefined, checker: CheckerAdapter): string | undefined {
  let value = argument && ts.skipOuterExpressions(argument);
  const visited = new Set<Expression>();
  while (value && ts.isIdentifier(value) && !visited.has(value)) {
    visited.add(value);
    value = constInitializer(value, checker);
  }
  return stringValue(value);
}

// Knex accepts literal table references and object maps of aliases to tables.
function tableOfAlias(property: Node, checker: CheckerAdapter): string | undefined {
  const value = ts.isPropertyAssignment(property)
    ? property.initializer
    : ts.isShorthandPropertyAssignment(property)
      ? property.name
      : undefined;
  const table = tableReferenceText(value, checker);
  const match = table && tableReference.exec(table);
  if (match && !match[2]) return match[1];
}

export function readTableReferences(argument: Expression | undefined, checker: CheckerAdapter): TableTarget[] {
  if (!argument) return [];
  const value = ts.skipOuterExpressions(argument);
  const reference = tableReferenceText(value, checker);
  if (reference !== undefined) {
    const match = tableReference.exec(reference);
    return match ? [{ table: match[1], alias: match[2] }] : [];
  }
  if (!ts.isObjectLiteralExpression(value)) return [];
  const aliases = new Set<string>();
  const unresolvedAliases = collectAliases(value, aliases);
  const targets: TableTarget[] = [];
  const requireQualifier = aliases.size + unresolvedAliases > 1;
  const uncertainAliases = new Set<string>();
  for (const alias of aliases) {
    const property = effectiveProperty(value, alias);
    if (property === 'unknown') {
      uncertainAliases.add(alias);
      continue;
    }
    if (!property) continue;
    const table = tableOfAlias(property, checker);
    if (table) targets.push({ table, alias, requireQualifier });
  }
  const collectPossibleAliases = (object: ObjectLiteralExpression, laterMayOverride = false): void => {
    for (const property of object.properties) {
      const maybeOverridden = laterMayOverride || property !== object.properties.at(-1);
      if (ts.isSpreadAssignment(property)) {
        const spread = ts.skipOuterExpressions(property.expression);
        if (ts.isObjectLiteralExpression(spread)) collectPossibleAliases(spread, maybeOverridden);
        continue;
      }
      if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) continue;
      const alias = staticPropertyName(property.name);
      if (alias !== undefined && !uncertainAliases.has(alias)) continue;
      const table = tableOfAlias(property, checker);
      if (table && !targets.some((target) => target.table === table && target.alias === alias))
        targets.push({
          table,
          alias,
          unknownAlias: alias === undefined,
          requireQualifier,
          maybeOverridden: maybeOverridden || alias !== undefined,
        });
    }
  };
  collectPossibleAliases(value);
  return targets;
}

function selectedTables(reference: Expression | undefined, steps: readonly Step[], checker: CheckerAdapter) {
  // A conditional setter may leave the previous selection intact. Only an unconditional one
  // replaces every earlier possibility, including a callable Knex root.
  const tables: TableTarget[] = [];
  for (let index = steps.length - 1; index >= 0; index--) {
    const step = steps[index];
    if (!tableSteps.has(step.name)) continue;
    if (step.name !== 'fromRaw') tables.push(...readTableReferences(step.call.arguments[0], checker));
    if (!step.conditional) return tables;
  }
  if (reference) tables.push(...readTableReferences(reference, checker));
  return tables;
}

// Walks from the outermost call down to `db('invoice')` or `db.from('invoice')`. Later steps come from
// statements that change a stored builder before it runs.
export function readQuery(
  top: CallExpression,
  checker: CheckerAdapter,
  laterSteps: readonly Step[] = [],
): KnexQuery | undefined {
  const steps: Step[] = [];
  let reference: Expression | undefined;
  let current: Expression = top;
  while (ts.isCallExpression(current)) {
    const callee = plain(current.expression);
    // `db('invoice')` or `this.knex('invoice')`.
    if (isKnexInstance(callee, checker)) {
      reference = current.arguments[0];
      break;
    }
    if (!ts.isPropertyAccessExpression(callee) || !declaredInPackage(callee.name, checker, knexPackages)) return;
    const name = callee.name.text;
    steps.unshift({ name, call: current });
    current = plain(callee.expression);
  }
  steps.push(...laterSteps);
  const tables = selectedTables(reference, steps, checker);
  const site = ts.isPropertyAccessExpression(top.expression) ? top.expression.name : top.expression;
  return { tables, steps, site };
}

// The chain ends here and its result is awaited, returned or chained with `then`.
function isComposedArgument(expression: Expression, checker: CheckerAdapter): boolean {
  let argument = outermostExpression(expression);
  while (true) {
    const parent = argument.parent;
    if (
      (ts.isSpreadAssignment(parent) || ts.isPropertyAssignment(parent)) &&
      ts.isObjectLiteralExpression(parent.parent)
    )
      argument = outermostExpression(parent.parent);
    else if (ts.isSpreadElement(parent) && ts.isArrayLiteralExpression(parent.parent))
      argument = outermostExpression(parent.parent);
    else if (ts.isArrayLiteralExpression(parent)) argument = outermostExpression(parent);
    else if (ts.isConditionalExpression(parent) && (argument === parent.whenTrue || argument === parent.whenFalse))
      argument = outermostExpression(parent);
    else if (ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name) && parent.initializer === argument) {
      const use = singleLocalReference(parent, checker);
      if (!use) return false;
      argument = outermostExpression(use);
    } else break;
  }
  const composition = argument.parent;
  if (
    !ts.isCallExpression(composition) ||
    !ts.isPropertyAccessExpression(composition.expression) ||
    !declaredInPackage(composition.expression.name, checker, knexPackages)
  )
    return false;
  const method = composition.expression.name.text;
  if (method === 'union' || method === 'unionAll') return composition.arguments.some((item) => item === argument);
  return method !== 'joinRaw' && knexJoins.test(method) && composition.arguments[0] === argument;
}

export function executedTop(call: CallExpression, checker: CheckerAdapter): boolean {
  const node = outermostExpression(call);
  const parent = node.parent;
  // The composition checks callback-owned builders and getter results where they are consumed.
  if (ts.isReturnStatement(parent)) {
    const owner = ts.findAncestor(parent, ts.isFunctionLike);
    if (
      owner &&
      ts.isGetAccessorDeclaration(owner) &&
      ts.isObjectLiteralExpression(owner.parent) &&
      isComposedArgument(owner.parent, checker)
    )
      return false;
    if (owner && (ts.isFunctionExpression(owner) || ts.isArrowFunction(owner)) && isComposedArgument(owner, checker))
      return false;
  }
  if (ts.isArrowFunction(parent) && isComposedArgument(parent, checker)) return false;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === node) return parent.name.text === 'then';
  return (
    ts.isAwaitExpression(parent) || ts.isReturnStatement(parent) || (ts.isArrowFunction(parent) && parent.body === node)
  );
}

function builderDeclaration(name: Identifier, checker: CheckerAdapter): Node | undefined {
  if (ts.isShorthandPropertyAssignment(name.parent))
    return checker.getShorthandAssignmentValueSymbol(name.parent)?.valueDeclaration;
  return resolvedDeclaration(name, checker);
}

function singleLocalReference(declaration: VariableDeclaration, checker: CheckerAdapter): Identifier | undefined {
  const source = declaration.getSourceFile();
  const statement = declaration.parent.parent;
  if (
    !ts.isIdentifier(declaration.name) ||
    !ts.isVariableStatement(statement) ||
    !hasBitFlag(statement.declarationList.flags, ts.NodeFlags.Const) ||
    ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword) ||
    (ts.isSourceFile(statement.parent) && !ts.isExternalModule(source))
  )
    return;
  const name = declaration.name;
  let use: Identifier | undefined;
  const visit = (node: Node): true | undefined => {
    if (
      node !== name &&
      ts.isIdentifier(node) &&
      node.text === name.text &&
      builderDeclaration(node, checker) === declaration
    ) {
      if (use) return true;
      use = node;
    }
    return ts.forEachChild(node, visit);
  };
  if (!visit(source)) return use;
}

function singleUseInitializer(name: Identifier, checker: CheckerAdapter): Expression | undefined {
  const declaration = builderDeclaration(name, checker);
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    declaration.getSourceFile() === name.getSourceFile() &&
    declaration.pos < name.pos &&
    singleLocalReference(declaration, checker) === name
  )
    return declaration.initializer;
}

function callbackBuilder(
  callback: ArrowFunction | FunctionExpression,
  checker: CheckerAdapter,
): CallExpression | undefined {
  const body = callback.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const expression = ts.isBlock(body)
    ? statement && (ts.isExpressionStatement(statement) || ts.isReturnStatement(statement))
      ? statement.expression
      : undefined
    : body;
  const call = expression && plain(expression);
  if (!call || !ts.isCallExpression(call)) return;
  let root: Expression = call;
  while (ts.isCallExpression(root) && ts.isPropertyAccessExpression(root.expression))
    root = plain(root.expression.expression);
  if (root.kind === ts.SyntaxKind.ThisKeyword && ts.isFunctionExpression(callback)) return call;
  const parameter = callback.parameters.find(
    (candidate) => !(ts.isIdentifier(candidate.name) && candidate.name.text === 'this'),
  );
  if (parameter && ts.isIdentifier(root) && resolvedDeclaration(root, checker) === parameter) return call;
}

export function composedBuilders(argument: Expression | undefined, checker: CheckerAdapter): CallExpression[] {
  const builders: CallExpression[] = [];
  const addBuilder = (expression: Expression | undefined): void => {
    const candidate = expression && ts.skipOuterExpressions(expression);
    if (!candidate) return;
    if (ts.isCallExpression(candidate)) builders.push(candidate);
    else if (ts.isIdentifier(candidate)) addBuilder(singleUseInitializer(candidate, checker));
    else if (ts.isArrowFunction(candidate) || ts.isFunctionExpression(candidate))
      addBuilder(callbackBuilder(candidate, checker));
    else if (ts.isConditionalExpression(candidate)) {
      const condition = ts.skipOuterExpressions(candidate.condition);
      if (condition.kind !== ts.SyntaxKind.FalseKeyword) addBuilder(candidate.whenTrue);
      if (condition.kind !== ts.SyntaxKind.TrueKeyword) addBuilder(candidate.whenFalse);
    } else if (ts.isArrayLiteralExpression(candidate)) {
      for (const item of candidate.elements) addBuilder(ts.isSpreadElement(item) ? item.expression : item);
    } else if (ts.isObjectLiteralExpression(candidate)) visitAliases(candidate, candidate);
  };
  const visitReturn = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) addBuilder(node.expression);
    else ts.forEachChild(node, visitReturn);
  };
  const visitAliases = (object: ObjectLiteralExpression, root: ObjectLiteralExpression): void => {
    for (const property of object.properties) {
      if (ts.isSpreadAssignment(property)) {
        const expression = ts.skipOuterExpressions(property.expression);
        const spread = ts.isIdentifier(expression) ? singleUseInitializer(expression, checker) : expression;
        if (spread && ts.isObjectLiteralExpression(spread)) visitAliases(spread, root);
        continue;
      }
      const name = staticPropertyName(property.name);
      const selected = name === undefined ? undefined : effectiveProperty(root, name);
      if (name !== undefined && selected !== property && selected !== 'unknown') continue;
      if (ts.isPropertyAssignment(property)) addBuilder(property.initializer);
      if (ts.isShorthandPropertyAssignment(property)) addBuilder(singleUseInitializer(property.name, checker));
      if (ts.isGetAccessorDeclaration(property) && property.body) visitReturn(property.body);
    }
  };
  addBuilder(argument);
  return builders;
}

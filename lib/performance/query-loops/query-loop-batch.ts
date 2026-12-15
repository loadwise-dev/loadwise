import { isDefaultLibrary, ts } from '../../shared/analysis/compiler.js';
import { fixedBatchSize, localInitializer, readProperty, sameBinding } from './query-loop-helpers.js';
import { hasShortPageExit, isPageScan } from './query-loop-pagination.js';
import { isSequentialByDesign } from './sequential-loops.js';
import { isStandardArrayCall, outerExpression } from '../collections/repeated.js';
import type { CallExpression, Expression, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { singleUseConstValue } from '../../shared/analysis/ast-const-references.js';

const elementMutators = new Set(['push', 'unshift', 'splice', 'fill', 'copyWithin']);
const maximumCompoundSelectorDepth = 4;

// Whether `body` grows or rewrites the array bound to `name` (chunk.push(x), chunk[0] = x).
function mutatesElement(body: Node, name: string): boolean {
  function visit(node: Node): boolean | undefined {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const receiver = ts.skipOuterExpressions(node.expression.expression);
      if (ts.isIdentifier(receiver) && receiver.text === name && elementMutators.has(node.expression.name.text)) {
        return true;
      }
    }
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const target = ts.skipOuterExpressions(node.left);
      if (ts.isElementAccessExpression(target)) {
        const receiver = ts.skipOuterExpressions(target.expression);
        if (ts.isIdentifier(receiver) && receiver.text === name) return true;
      }
    }
    return ts.forEachChild(node, visit);
  }
  return !!visit(body);
}

// A collection of singleton arrays stops being one when a later step pushes into its elements.
function elementsMayChange(declaration: VariableDeclaration, symbol: unknown, checker: CheckerAdapter): boolean {
  function visit(node: Node): boolean | undefined {
    if (ts.isIdentifier(node) && node !== declaration.name && checker.getSymbolAtLocation(node) === symbol) {
      const parent = node.parent;
      if (ts.isElementAccessExpression(parent) && parent.expression === node) return true;
      if (ts.isForOfStatement(parent) && parent.expression === node) {
        const variable = ts.isVariableDeclarationList(parent.initializer)
          ? parent.initializer.declarations[0].name
          : undefined;
        if (variable && ts.isIdentifier(variable) && mutatesElement(parent.statement, variable.text)) return true;
      }
      if (ts.isPropertyAccessExpression(parent) && parent.expression === node && ts.isCallExpression(parent.parent)) {
        const callback = parent.parent.arguments[0] && ts.skipOuterExpressions(parent.parent.arguments[0]);
        const parameter = callback && ts.isFunctionLike(callback) ? callback.parameters[0]?.name : undefined;
        if (callback && parameter && ts.isIdentifier(parameter) && mutatesElement(callback, parameter.text))
          return true;
      }
    }
    return ts.forEachChild(node, visit);
  }
  return !!visit(declaration.getSourceFile());
}

function projectsSingletons(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > 6) return false;
  const value = ts.skipOuterExpressions(expression);
  const singleton = (item: Node): boolean =>
    ts.isArrayLiteralExpression(item) && item.elements.length <= 1 && !item.elements.some(ts.isSpreadElement);
  if (ts.isArrayLiteralExpression(value)) return value.elements.every(singleton);
  if (ts.isCallExpression(value) && ts.isPropertyAccessExpression(value.expression)) {
    const callback = value.arguments[0];
    if (value.expression.name.text === 'map' && callback && ts.isArrowFunction(callback)) {
      const result = ts.skipOuterExpressions(callback.body);
      return (
        singleton(result) ||
        (ts.isBlock(result) &&
          result.statements.length === 1 &&
          ts.isReturnStatement(result.statements[0]) &&
          !!result.statements[0].expression &&
          singleton(result.statements[0].expression))
      );
    }
    return (
      ['filter', 'slice'].includes(value.expression.name.text) &&
      projectsSingletons(value.expression.expression, checker, depth + 1)
    );
  }
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  return (
    !!declaration &&
    ts.isVariableDeclaration(declaration) &&
    !!(declaration.parent.flags & ts.NodeFlags.Const) &&
    !!declaration.initializer &&
    projectsSingletons(declaration.initializer, checker, depth + 1) &&
    !elementsMayChange(declaration, checker.getSymbolAtLocation(value), checker)
  );
}

function projectsItem(callback: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!callback || !ts.isArrowFunction(callback) || !callback.parameters.length) return false;
  const parameter = callback.parameters[0];
  const body = ts.skipOuterExpressions(callback.body);
  if (ts.isBlock(body)) return false;
  function usesParameter(node: Node): boolean | undefined {
    if (ts.isIdentifier(node)) {
      const symbol =
        ts.isShorthandPropertyAssignment(node.parent) && node.parent.name === node
          ? checker.getShorthandAssignmentValueSymbol(node.parent)
          : checker.getSymbolAtLocation(node);
      const binding = symbol?.valueDeclaration;
      return (
        !!binding &&
        binding.getSourceFile() === parameter.getSourceFile() &&
        binding.pos >= parameter.pos &&
        binding.end <= parameter.end
      );
    }
    return ts.forEachChild(node, (child) => usesParameter(child) || undefined);
  }
  return !!usesParameter(body);
}

function iteratedCollection(value: Expression, owner: RepeatOwner, checker: CheckerAdapter): Expression | undefined {
  if (
    ts.isForOfStatement(owner) &&
    ts.isVariableDeclarationList(owner.initializer) &&
    sameBinding(value, owner.initializer.declarations[0].name, checker)
  ) {
    return owner.expression;
  }
  if (!ts.isArrowFunction(owner) && !ts.isFunctionExpression(owner)) return;
  const callback = outerExpression(owner);
  const call = callback.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== callback || !isStandardArrayCall(call, checker)) return;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const method = ts.isPropertyAccessExpression(callee)
    ? callee.name.text
    : ts.isStringLiteralLike(callee.argumentExpression)
      ? callee.argumentExpression.text
      : undefined;
  if (!method || method === 'sort' || method === 'toSorted') return;
  const parameter = owner.parameters[method === 'reduce' || method === 'reduceRight' ? 1 : 0]?.name;
  if (parameter && sameBinding(value, parameter, checker)) return callee.expression;
}

function sliceEnd(bound: Expression, receiver: Expression, checker: CheckerAdapter): Expression {
  const value = ts.skipOuterExpressions(bound);
  if (!ts.isCallExpression(value) || value.arguments.length !== 2 || !ts.isPropertyAccessExpression(value.expression))
    return value;
  const { name, expression } = value.expression;
  if (name.text !== 'min' || !ts.isIdentifier(expression) || expression.text !== 'Math') return value;
  const origin = checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (!origin || !isDefaultLibrary(checker, origin.getSourceFile())) return value;
  for (const [index, argument] of value.arguments.entries()) {
    if (
      ts.isPropertyAccessExpression(argument) &&
      argument.name.text === 'length' &&
      sameBinding(receiver, argument.expression, checker)
    )
      return ts.skipOuterExpressions(value.arguments[1 - index]);
  }
  return value;
}

// A bounded fetch in a drain loop can end on an empty page instead of a short page.
function isDrainPage(initializer: Expression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (!ts.isAwaitExpression(initializer)) return false;
  const fetch = ts.skipOuterExpressions(initializer.expression);
  return (
    ts.isCallExpression(fetch) &&
    ts.isPropertyAccessExpression(fetch.expression) &&
    fetch.expression.name.text === 'findMany' &&
    fixedBatchSize(readProperty(fetch.arguments[0], 'take'), checker) !== undefined &&
    isSequentialByDesign(fetch, owner)
  );
}

function isBatchCollection(
  expression: Expression | undefined,
  owner: RepeatOwner,
  checker: CheckerAdapter,
  depth = 0,
): boolean {
  if (!expression || depth > 8) return false;
  const value = ts.skipOuterExpressions(expression);
  const follows = (child: Expression | undefined): boolean => isBatchCollection(child, owner, checker, depth + 1);
  if (ts.isIdentifier(value)) {
    const collection = iteratedCollection(value, owner, checker);
    if (collection) {
      const type = checker.getTypeAtLocation(value).getSymbol();
      return (
        !!type &&
        (type.name === 'Array' || type.name === 'ReadonlyArray') &&
        !!type.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile())) &&
        !projectsSingletons(collection, checker)
      );
    }
    const initializer = localInitializer(value, owner, checker);
    if (!initializer) return false;
    if (isPageScan(owner) && ts.isAwaitExpression(initializer) && hasShortPageExit(value, owner, checker)) return true;
    if (isDrainPage(initializer, owner, checker)) return true;
    return follows(initializer);
  }
  if (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    ['map', 'flatMap', 'filter'].includes(value.expression.name.text) &&
    isStandardArrayCall(value, checker)
  ) {
    return (
      (value.expression.name.text === 'filter' || projectsItem(value.arguments[0], checker)) &&
      follows(value.expression.expression)
    );
  }
  if (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'slice' &&
    ts.isForStatement(owner) &&
    owner.incrementor &&
    ts.isBinaryExpression(owner.incrementor) &&
    owner.incrementor.operatorToken.kind === ts.SyntaxKind.PlusEqualsToken &&
    value.arguments.length === 2
  ) {
    const [start, bound] = value.arguments;
    const end = sliceEnd(bound, value.expression.expression, checker);
    const stride = fixedBatchSize(owner.incrementor.right, checker);
    return (
      stride !== undefined &&
      sameBinding(start, owner.incrementor.left, checker) &&
      ts.isBinaryExpression(end) &&
      end.operatorToken.kind === ts.SyntaxKind.PlusToken &&
      sameBinding(start, end.left, checker) &&
      fixedBatchSize(end.right, checker) === stride &&
      isStandardArrayCall(value, checker)
    );
  }
  if (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.arguments.length === 1 &&
    value.expression.name.text === 'from' &&
    ts.isIdentifier(value.expression.expression) &&
    value.expression.expression.text === 'Array'
  ) {
    const origin = checker.getSymbolAtLocation(value.expression.expression)?.valueDeclaration;
    return !!origin && isDefaultLibrary(checker, origin.getSourceFile()) && follows(value.arguments[0]);
  }
  if (ts.isArrayLiteralExpression(value) && value.elements.length === 1 && ts.isSpreadElement(value.elements[0])) {
    return follows(value.elements[0].expression);
  }
  if (
    ts.isNewExpression(value) &&
    value.arguments?.length === 1 &&
    ts.isIdentifier(value.expression) &&
    value.expression.text === 'Set'
  ) {
    const origin = checker.getSymbolAtLocation(value.expression)?.valueDeclaration;
    return !!origin && isDefaultLibrary(checker, origin.getSourceFile()) && follows(value.arguments[0]);
  }
  return false;
}

function prismaMapArm(value: CallExpression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  const callback = value.arguments[0];
  if (
    !callback ||
    !ts.isArrowFunction(callback) ||
    !callback.parameters.length ||
    !ts.isIdentifier(callback.parameters[0].name)
  )
    return false;
  const filter = ts.skipOuterExpressions(callback.body);
  // `OR: page.map((row) => filterFor(row.id, row.since))` builds one arm per row through a
  // helper.
  if (ts.isCallExpression(filter) && projectsItem(callback, checker)) return true;
  return (
    ts.isObjectLiteralExpression(filter) &&
    filter.properties.some(
      (field) =>
        ts.isPropertyAssignment(field) &&
        !ts.isComputedPropertyName(field.name) &&
        readProperty(filter, field.name.text) === field.initializer &&
        ts.isPropertyAccessExpression(field.initializer) &&
        sameBinding(field.initializer.expression, callback.parameters[0].name, checker),
    )
  );
}

function isPrismaBatchProperty(
  name: string,
  value: Expression,
  owner: RepeatOwner,
  checker: CheckerAdapter,
  compoundDepth: number,
): boolean {
  if (name !== 'NOT' && name !== 'AND' && name !== 'OR' && isBatchCollection(readProperty(value, 'in'), owner, checker))
    return true;
  if (compoundDepth >= maximumCompoundSelectorDepth) return false;
  // A single AND arm restricts the whole query. Every OR arm must be restricted.
  if (name === 'AND') {
    const arms = ts.isArrayLiteralExpression(value) ? value.elements : [value];
    return arms.some(
      (arm) =>
        ts.isObjectLiteralExpression(ts.skipOuterExpressions(arm)) &&
        batchPredicate(arm, owner, checker, 'Prisma', compoundDepth + 1),
    );
  }
  if (name !== 'OR') return false;
  if (ts.isArrayLiteralExpression(value)) return batchPredicate(value, owner, checker, 'Prisma', compoundDepth + 1);
  return (
    ts.isCallExpression(value) &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'map' &&
    isBatchCollection(value, owner, checker) &&
    prismaMapArm(value, owner, checker)
  );
}

function isTypeormInProperty(value: Expression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (
    !ts.isCallExpression(value) ||
    value.arguments.length !== 1 ||
    !isBatchCollection(value.arguments[0], owner, checker)
  )
    return false;
  const declaration = checker.getResolvedSignature(value)?.declaration;
  const declaredName = declaration && ts.isFunctionLike(declaration) ? declaration.name : undefined;
  return (
    !!declaration &&
    !!declaredName &&
    !ts.isComputedPropertyName(declaredName) &&
    declaredName.text === 'In' &&
    /\/node_modules\/typeorm\//.test(normalizeSlashes(declaration.getSourceFile().fileName))
  );
}

function isMedusaBatchProperty(
  name: string,
  value: Expression,
  owner: RepeatOwner,
  checker: CheckerAdapter,
  compoundDepth: number,
): boolean {
  if (
    compoundDepth < maximumCompoundSelectorDepth &&
    (name === '$and' || name === '$or') &&
    ts.isArrayLiteralExpression(value) &&
    value.elements.length > 0
  ) {
    const armBatches = (arm: Expression) =>
      ts.isObjectLiteralExpression(arm) && batchPredicate(arm, owner, checker, 'Medusa', compoundDepth + 1);
    return name === '$and' ? value.elements.some(armBatches) : value.elements.every(armBatches);
  }
  return (
    !name.startsWith('$') &&
    (isBatchCollection(value, owner, checker) || isBatchCollection(readProperty(value, '$in'), owner, checker))
  );
}

function batchPredicate(
  predicate: Expression | undefined,
  owner: RepeatOwner,
  checker: CheckerAdapter,
  family: string | undefined,
  compoundDepth = 0,
): boolean {
  if (!predicate) return false;
  predicate = ts.skipOuterExpressions(predicate);
  if (family === 'Medusa' && ts.isIdentifier(predicate)) {
    const selector = singleUseConstValue(predicate, checker);
    return (
      !!selector &&
      ts.isObjectLiteralExpression(selector) &&
      batchPredicate(selector, owner, checker, family, compoundDepth)
    );
  }
  // TypeORM WHERE arrays are disjunctions. One unrestricted arm broadens the entire match.
  if (ts.isArrayLiteralExpression(predicate))
    return (
      predicate.elements.length > 0 &&
      predicate.elements.every((item) => batchPredicate(item, owner, checker, family, compoundDepth))
    );
  if (!ts.isObjectLiteralExpression(predicate)) return false;
  const seen = new Set<string>();
  for (let index = predicate.properties.length - 1; index >= 0; index--) {
    const property = predicate.properties[index];
    if (!property.name || ts.isComputedPropertyName(property.name)) return false;
    const name = property.name.text;
    if (seen.has(name)) continue;
    seen.add(name);
    if (family === 'Medusa' && ts.isShorthandPropertyAssignment(property) && !property.objectAssignmentInitializer) {
      if (!name.startsWith('$') && isBatchCollection(property.name, owner, checker)) return true;
      continue;
    }
    if (!ts.isPropertyAssignment(property)) continue;
    const value = ts.skipOuterExpressions(property.initializer);
    if (family === 'Prisma' && isPrismaBatchProperty(name, value, owner, checker, compoundDepth)) return true;
    if (family === 'TypeORM' && isTypeormInProperty(value, owner, checker)) return true;
    if (family === 'Medusa' && isMedusaBatchProperty(name, value, owner, checker, compoundDepth)) return true;
  }
  return false;
}

export { batchPredicate, isBatchCollection };

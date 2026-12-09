// mysql-last-insert-id-on-pool: `SELECT LAST_INSERT_ID()` right after an INSERT on a mysql2 pool, a
// Knex instance or a Kysely instance. LAST_INSERT_ID() is per connection and each pool query may check
// out a different one, so the lookup can return another request's ID. Transactions, checked-out
// connections and handles received as parameters can hold one connection, so they are left alone.
import { ts } from '../engine/compiler.js';
import { orderBeforeRequest } from '../request/http-options-writes.js';
import { identifiersByName, valueSymbol } from '../request/phase5-ast.js';
import { declaredInPackage, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import {
  constInitializer,
  effectiveProperty,
  immediateInvocation,
  isUnshadowedGlobal,
  outermostExpression,
  staticMemberName,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import type {
  ArrayLiteralExpression,
  BindingElement,
  BindingName,
  CallExpression,
  Expression,
  Identifier,
  NewExpression,
  Node,
  ObjectLiteralExpression,
  PropertyName,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

type TrackedLiteral = ObjectLiteralExpression | ArrayLiteralExpression;

const RULE = 'mysql-last-insert-id-on-pool';
const idQuery = /^\s*select\s+last_insert_id\s*\(\s*\)(?:\s+(?:as\s+)?[`'"]?\w+[`'"]?)?\s*;?\s*$/i;
const insertText = /^\s*insert\s/i;
const mysql2Queries = new Set(['query', 'execute']);
const kyselyExecutes = new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']);

interface PoolLibrary {
  readonly packages: readonly string[];
  readonly typeNames: readonly string[];
  readonly insertsOn: (expression: Expression, receiverText: string, checker: CheckerAdapter) => boolean;
  readonly hint: string;
}

function queryText(node: Node | undefined): string | undefined {
  const value = node && ts.skipOuterExpressions(node);
  if (value && ts.isTemplateExpression(value)) return value.head.text;
  return stringValue(value);
}

function mysql2InsertText(argument: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const value = constSqlExpression(argument, checker);
  if (!value || !ts.isObjectLiteralExpression(value)) return queryText(value);
  const property = effectiveProperty(value, 'sql', { guardSpreadGetters: true });
  if (property && property !== 'unknown' && ts.isPropertyAssignment(property)) {
    return queryText(constSqlExpression(property.initializer, checker));
  }
}

// The method names along `receiver(...).a(...).b(...)` down to the receiver, or undefined when the
// chain does not start at it.
function chainMethods(expression: Expression, receiverText: string): string[] | undefined {
  const methods: string[] = [];
  let current: Expression = ts.skipOuterExpressions(expression);
  for (;;) {
    if (current.getText() === receiverText) return methods;
    if (ts.isCallExpression(current)) current = current.expression;
    else if (ts.isPropertyAccessExpression(current)) {
      methods.push(current.name.text);
      current = current.expression;
    } else return;
  }
}

const READONLY_OBJECT_METHODS = new Set([
  'freeze',
  'seal',
  'preventExtensions',
  'keys',
  'getOwnPropertyNames',
  'getOwnPropertySymbols',
  'getPrototypeOf',
  'isFrozen',
  'isSealed',
  'isExtensible',
  'hasOwn',
  'getOwnPropertyDescriptor',
  'getOwnPropertyDescriptors',
  'is',
]);

// These read own property values, so an accessor declared in the literal runs and can rewrite the
// selected property through `this`. They preserve only an accessor-free literal.
const VALUE_READING_OBJECT_METHODS = new Set(['values', 'entries']);

const READONLY_REFLECT_METHODS = new Set([
  'has',
  'ownKeys',
  'getPrototypeOf',
  'isExtensible',
  'getOwnPropertyDescriptor',
]);

// An unknown or dynamic accessor name may be the watched key, so it never proves the write unrelated.
function matchesAccessorKey(name: PropertyName, key: string | undefined): boolean {
  const staticName = staticPropertyName(name);
  return key === undefined || staticName === undefined || staticName === key;
}

// A getter declared in the literal runs when its key is read, and its body can rewrite the selected
// property through `this`. A setter declared there runs the same way when its key is written.
function declaresGetter(literal: TrackedLiteral, key?: string): boolean {
  return (
    ts.isObjectLiteralExpression(literal) &&
    literal.properties.some(
      (property) => ts.isGetAccessorDeclaration(property) && matchesAccessorKey(property.name, key),
    )
  );
}

function declaresSetter(literal: TrackedLiteral, key?: string): boolean {
  return (
    ts.isObjectLiteralExpression(literal) &&
    literal.properties.some(
      (property) => ts.isSetAccessorDeclaration(property) && matchesAccessorKey(property.name, key),
    )
  );
}

// `Array.from` reads own values, so a getter the read invokes can rewrite the selection, and it calls
// its mapping callback with `thisArg`, which may be the tracked object and rewrite it through `this`.
function preservesFrom(call: CallExpression, argument: Expression, method: string, literal: TrackedLiteral): boolean {
  return method === 'from' && call.arguments[2] !== argument && !declaresGetter(literal);
}

function preservesProperty(
  call: CallExpression | NewExpression,
  argument: Expression,
  selectedKey: string,
  checker: CheckerAdapter,
  literal: TrackedLiteral,
): boolean {
  if (ts.isNewExpression(call)) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const owner = ts.skipOuterExpressions(callee.expression);
  const method = staticMemberName(callee);
  if (!method) return false;
  const isFirstArg = call.arguments[0] === argument;
  const key = call.arguments[1] && ts.skipOuterExpressions(call.arguments[1]);
  const keyName = key && ts.isStringLiteralLike(key) ? key.text : undefined;
  const preservesSelectedKey =
    !isFirstArg || (keyName !== undefined && keyName !== selectedKey && keyName !== '__proto__');

  if (isUnshadowedGlobal(owner, 'Object', checker)) {
    if (VALUE_READING_OBJECT_METHODS.has(method)) return !declaresGetter(literal);
    if (READONLY_OBJECT_METHODS.has(method)) return true;
    if (method === 'assign') return !isFirstArg && !declaresGetter(literal);
    return method === 'defineProperty' && preservesSelectedKey;
  }
  if (isUnshadowedGlobal(owner, 'Reflect', checker)) {
    if (READONLY_REFLECT_METHODS.has(method)) return true;
    if (method === 'get') return !declaresGetter(literal);
    // `Reflect.set` invokes the setter declared for the written key, which can rewrite the selection.
    if (method === 'set') return !isFirstArg || (preservesSelectedKey && !declaresSetter(literal, keyName));
    return method === 'deleteProperty' && preservesSelectedKey;
  }
  if (isUnshadowedGlobal(owner, 'Array', checker)) {
    return method === 'isArray' || method === 'of' || preservesFrom(call, argument, method, literal);
  }
  return false;
}

interface PropertyWatch {
  readonly literal: TrackedLiteral;
  readonly selectedPath: readonly string[];
  readonly readSite: Node;
}

function isAggregateEscape(parent: Node, value: Expression): boolean {
  if (ts.isShorthandPropertyAssignment(parent)) return parent.name === value;
  if (ts.isPropertyAssignment(parent)) return parent.initializer === value;
  if (ts.isArrayLiteralExpression(parent)) return true;
  if (ts.isBinaryExpression(parent)) {
    return parent.operatorToken.kind === ts.SyntaxKind.EqualsToken && parent.right === value;
  }
  return false;
}

function mayWriteBindingNameBefore(
  name: BindingName,
  watch: PropertyWatch,
  checker: CheckerAdapter,
  visited: Set<Node>,
): boolean {
  if (ts.isIdentifier(name)) {
    return mayWritePropertyBefore(name, watch, checker, visited);
  }
  const { literal, selectedPath, readSite } = watch;
  const runsBefore = orderBeforeRequest(literal, readSite);
  const selected = ts.isObjectBindingPattern(name)
    ? name.elements.findIndex((step) => ts.isBindingElement(step) && bindingElementKey(step) === selectedPath[0])
    : -1;
  for (const element of name.elements) {
    if (!ts.isBindingElement(element)) continue;
    if (element.dotDotDotToken) {
      if (
        selectedPath.length > 1 &&
        ts.isIdentifier(element.name) &&
        mayWritePropertyBefore(element.name, watch, checker, visited)
      ) {
        return true;
      }
      continue;
    }
    const key = bindingElementKey(element);
    if (key === undefined) {
      if (selectedPath.length > 1 && runsBefore(element)) return true;
      continue;
    }
    if (key !== selectedPath[0] || selectedPath.length <= 1) {
      // Destructuring reads left to right: a getter for an earlier key runs first and can rewrite it.
      if (declaresGetter(literal, key) && selected > name.elements.indexOf(element)) return true;
      continue;
    }
    if (
      mayWriteBindingNameBefore(
        element.name,
        { literal, selectedPath: selectedPath.slice(1), readSite },
        checker,
        visited,
      )
    ) {
      return true;
    }
  }
  return false;
}

function mayWritePropertyBefore(
  binding: Identifier,
  watch: PropertyWatch,
  checker: CheckerAdapter,
  visited = new Set<Node>(),
): boolean {
  const { literal, selectedPath, readSite } = watch;
  const symbol = valueSymbol(binding, checker);
  const declaration = symbol?.declarations?.[0];
  if (!declaration || visited.has(declaration)) return false;
  visited.add(declaration);
  const sourceFile = declaration.getSourceFile();
  if (sourceFile !== readSite.getSourceFile()) return true;
  const declarationName =
    ts.isVariableDeclaration(declaration) || ts.isBindingElement(declaration) ? declaration.name : undefined;
  const runsBefore = orderBeforeRequest(literal, readSite);
  const readValue = outermostExpression(readSite);
  const uses = (identifiersByName(sourceFile).get(binding.text) ?? []).filter(
    (use) => use !== declarationName && valueSymbol(use, checker) === symbol,
  );
  return uses.some((use) => {
    const value = outermostExpression(use);
    if (value === readValue) return false;
    const parent = value.parent;
    if (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
      parent.expression === value
    ) {
      let access = parent;
      let depth = 0;
      for (;;) {
        const target = outermostExpression(access);
        const nextParent = target.parent;
        if (ts.isCallExpression(nextParent) && nextParent.expression === target) {
          return runsBefore(nextParent);
        }
        const key = staticMemberName(access);
        const expectedKey = selectedPath[depth];
        const matchesKey =
          key === undefined ||
          key === expectedKey ||
          key === '__proto__' ||
          (key === 'length' && (depth > 0 || ts.isArrayLiteralExpression(literal)));
        // Reading a declared getter or writing a declared setter for another key runs that body, which
        // can rewrite the selected property.
        if (!matchesKey) {
          const setterWrite = declaresSetter(literal, key) && ts.isAssignmentTarget(target);
          return (declaresGetter(literal, key) || setterWrite) && runsBefore(access);
        }
        if (ts.isAssignmentTarget(target) || ts.isDeleteExpression(nextParent)) {
          return runsBefore(access);
        }
        if (depth + 1 >= selectedPath.length) return false;
        if (
          (ts.isPropertyAccessExpression(nextParent) || ts.isElementAccessExpression(nextParent)) &&
          nextParent.expression === target
        ) {
          access = nextParent;
          depth++;
          continue;
        }
        if ((ts.isCallExpression(nextParent) || ts.isNewExpression(nextParent)) && nextParent.expression !== target) {
          return (
            !preservesProperty(nextParent, target, selectedPath[depth + 1], checker, literal) && runsBefore(nextParent)
          );
        }
        if (
          ts.isVariableDeclaration(nextParent) &&
          nextParent.initializer === target &&
          ts.isBindingName(nextParent.name)
        ) {
          return mayWriteBindingNameBefore(
            nextParent.name,
            { literal, selectedPath: selectedPath.slice(depth + 1), readSite },
            checker,
            visited,
          );
        }
        if (isAggregateEscape(nextParent, target)) {
          return runsBefore(nextParent);
        }
        return false;
      }
    }
    if ((ts.isCallExpression(parent) || ts.isNewExpression(parent)) && parent.expression !== value) {
      return !preservesProperty(parent, value, selectedPath[0], checker, literal) && runsBefore(parent);
    }
    if (isAggregateEscape(parent, value)) {
      return runsBefore(parent);
    }
    return (
      ts.isVariableDeclaration(parent) &&
      parent.initializer === value &&
      ts.isBindingName(parent.name) &&
      mayWriteBindingNameBefore(parent.name, watch, checker, visited)
    );
  });
}

function bindingElementKey(step: BindingElement): string | undefined {
  if (ts.isObjectBindingPattern(step.parent)) {
    return step.propertyName
      ? staticPropertyName(step.propertyName)
      : ts.isIdentifier(step.name)
        ? step.name.text
        : undefined;
  }
  if (!ts.isArrayBindingPattern(step.parent)) return;
  const elements = step.parent.elements;
  const position = elements.indexOf(step);
  if (
    position < 0 ||
    elements.slice(0, position).some((element) => ts.isBindingElement(element) && element.dotDotDotToken)
  ) {
    return;
  }
  return String(position);
}

function stepIntoBindingElement(step: BindingElement, value: Expression, key: string): Expression | undefined {
  if (ts.isObjectBindingPattern(step.parent)) {
    if (!ts.isObjectLiteralExpression(value)) return;
    const property = effectiveProperty(value, key, { guardSpreadGetters: true });
    if (!property || property === 'unknown') return;
    if (ts.isPropertyAssignment(property)) return property.initializer;
    if (ts.isShorthandPropertyAssignment(property)) return property.name;
    return;
  }
  if (!ts.isArrayBindingPattern(step.parent) || !ts.isArrayLiteralExpression(value)) return;
  const position = Number(key);
  const items = value.elements;
  if (position >= items.length || items.slice(0, position + 1).some(ts.isSpreadElement)) return;
  const item = items[position];
  return ts.isOmittedExpression(item) ? undefined : item;
}

function bindingElementInitializer(
  declaration: BindingElement,
  checker: CheckerAdapter,
  selectedPath: readonly string[],
  readSite: Node,
  visited: Set<Node>,
): Expression | undefined {
  const steps: BindingElement[] = [];
  let root: Node = declaration;
  while (ts.isBindingElement(root)) {
    if (root.dotDotDotToken) return;
    steps.push(root);
    root = root.parent.parent;
  }
  if (!ts.isVariableDeclaration(root) || !(root.parent.flags & ts.NodeFlags.Const) || !root.initializer) return;
  const keys: string[] = [];
  for (let index = steps.length - 1; index >= 0; index--) {
    const key = bindingElementKey(steps[index]);
    if (!key) return;
    keys.push(key);
  }
  let current: Expression | undefined = root.initializer;
  for (let index = steps.length - 1, keyIndex = 0; index >= 0 && current; index--, keyIndex++) {
    const resolved = constSqlExpression(
      current,
      checker,
      [...keys.slice(keyIndex), ...selectedPath],
      readSite,
      visited,
    );
    if (!resolved) return;
    current = stepIntoBindingElement(steps[index], resolved, keys[keyIndex]);
  }
  return current;
}

function constSqlExpression(
  expression: Expression | undefined,
  checker: CheckerAdapter,
  selectedPath: readonly string[] = ['sql'],
  readSite: Node | undefined = expression,
  visited = new Set<Node>(),
): Expression | undefined {
  const trackedBindings: Identifier[] = [];
  let value = expression && ts.skipOuterExpressions(expression);
  while (value && ts.isIdentifier(value) && !visited.has(value)) {
    visited.add(value);
    trackedBindings.push(value);
    const direct = constInitializer(value, checker);
    if (direct) {
      value = direct;
      continue;
    }
    const declaration = valueSymbol(value, checker)?.declarations?.[0];
    if (!declaration || !ts.isBindingElement(declaration)) break;
    value = bindingElementInitializer(declaration, checker, selectedPath, readSite ?? declaration.name, visited);
  }
  if (
    value &&
    (ts.isObjectLiteralExpression(value) || ts.isArrayLiteralExpression(value)) &&
    readSite &&
    trackedBindings.some((binding) =>
      mayWritePropertyBefore(binding, { literal: value, selectedPath, readSite }, checker),
    )
  ) {
    return;
  }
  return value;
}

function mysql2Insert(expression: Expression, receiverText: string, checker: CheckerAdapter): boolean {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const { name, expression: receiver } = call.expression;
  return (
    mysql2Queries.has(name.text) &&
    receiver.getText() === receiverText &&
    insertText.test(mysql2InsertText(call.arguments[0], checker) ?? '')
  );
}

const libraries: Readonly<Record<'mysql2' | 'knex' | 'kysely', PoolLibrary>> = {
  mysql2: {
    packages: ['mysql2'],
    typeNames: ['Pool', 'PoolNamespace'],
    insertsOn: mysql2Insert,
    hint: 'read `insertId` from the INSERT result (`const [result] = await pool.query(...)`)',
  },
  knex: {
    packages: ['knex'],
    typeNames: ['Knex'],
    insertsOn: (expression, receiverText) => {
      const methods = chainMethods(expression, receiverText);
      if (!methods) return false;
      if (methods.includes('insert')) return true;
      const call = ts.skipOuterExpressions(expression);
      return (
        methods.length === 1 &&
        methods[0] === 'raw' &&
        ts.isCallExpression(call) &&
        insertText.test(queryText(call.arguments[0]) ?? '')
      );
    },
    hint: 'on MySQL, Knex `insert()` already resolves to the new ID (`const [id] = await knex(table).insert(row)`)',
  },
  kysely: {
    packages: ['kysely'],
    typeNames: ['Kysely'],
    insertsOn: (expression, receiverText) => {
      const methods = chainMethods(expression, receiverText);
      return Boolean(methods?.includes('insertInto') && kyselyExecutes.has(methods[0]));
    },
    hint: 'read `insertId` from `executeTakeFirst()` on the insert',
  },
};

// The ID lookup's receiver and library: `pool.query(text)`, `knex.raw(text)` or
// sql`text`.execute(db).
function idLookup(call: CallExpression, context: PerformanceRuleContext) {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || call.arguments.length < 1) return;
  const target = ts.skipOuterExpressions(callee.expression);
  if (ts.isTaggedTemplateExpression(target)) {
    if (callee.name.text !== 'execute' || !idQuery.test(stringValue(target.template) ?? '')) return;
    const tag = target.tag;
    const fromKysely =
      resolvedSymbol(tag, context.checker)?.name === 'sql' && declaredInPackage(tag, context.checker, ['kysely']);
    return fromKysely ? { receiver: call.arguments[0], library: libraries.kysely } : undefined;
  }
  if (!idQuery.test(queryText(call.arguments[0]) ?? '')) return;
  if (callee.name.text === 'raw') return { receiver: target, library: libraries.knex };
  if (mysql2Queries.has(callee.name.text)) return { receiver: target, library: libraries.mysql2 };
}

function awaitedOf(statement: Statement | undefined): Expression | undefined {
  let expression: Expression | undefined;
  if (statement && ts.isExpressionStatement(statement)) expression = statement.expression;
  else if (statement && ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1) {
    expression = statement.declarationList.declarations[0].initializer;
  }
  const awaited = expression && ts.skipOuterExpressions(expression);
  return awaited && ts.isAwaitExpression(awaited) ? awaited.expression : undefined;
}

// The statement whose whole value is `await call`.
function statementAwaiting(call: CallExpression): Statement | undefined {
  const awaited = call.parent;
  if (!ts.isAwaitExpression(awaited)) return;
  const holder = ts.isVariableDeclaration(awaited.parent) ? awaited.parent.parent.parent : awaited.parent;
  if (!ts.isExpressionStatement(holder) && !ts.isVariableStatement(holder)) return;
  return awaitedOf(holder) === call ? holder : undefined;
}

// A parameter can hold one connection even when typed as the pool: a callback handle
// (`db.connection().execute(async (db) => ...)`) or a transaction passed to a helper typed `Knex` or
// `Kysely`, which their transactions extend.
function isParameter(receiver: Expression, checker: CheckerAdapter): boolean {
  let current: Expression | undefined = receiver;
  const seen = new Set<Node>();
  while (current && ts.isIdentifier(current) && !seen.has(current)) {
    seen.add(current);
    const declaration = resolvedSymbol(current, checker)?.valueDeclaration;
    if (declaration && ts.isParameter(enclosingBinding(declaration))) return true;
    current = constInitializer(current, checker);
  }
  return false;
}

function isCallbackType(type: TypeAdapter): boolean {
  if (type.isUnion()) return type.types?.some(isCallbackType) ?? false;
  return type.getCallSignatures().length > 0;
}

function enclosingBinding(binding: Node): Node {
  while (ts.isBindingElement(binding)) binding = binding.parent.parent;
  return binding;
}

function mysqlCallbackArgument(callback: Node, checker: CheckerAdapter): Node | undefined {
  const value = outermostExpression(callback);
  if (ts.isCallExpression(value.parent)) return value;
  const declaration = ts.isFunctionDeclaration(callback) ? callback : value.parent;
  if (ts.isVariableDeclaration(declaration)) {
    if (declaration.initializer !== value || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  } else if (!ts.isFunctionDeclaration(declaration)) return;
  const name = declaration.name;
  if (!name || !ts.isIdentifier(name) || ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) return;
  const symbol = valueSymbol(name, checker);
  if (!symbol) return;
  const references = identifiersByName(name.getSourceFile())
    .get(name.text)
    ?.filter((reference) => reference !== name && valueSymbol(reference, checker) === symbol);
  if (references?.length === 1 && !ts.findAncestor(references[0], (ancestor) => ancestor === callback))
    return outermostExpression(references[0]);
}

function mysqlCallbackQuery(callback: Node, binding: Node, checker: CheckerAdapter): CallExpression | undefined {
  const argument = mysqlCallbackArgument(callback, checker);
  if (!argument) return;
  const query = argument.parent;
  if (!ts.isCallExpression(query) || query.arguments.at(-1) !== argument) return;
  const callee = query.expression;
  if (!ts.isPropertyAccessExpression(callee) || !mysql2Queries.has(callee.name.text)) return;
  if (resolvedSymbol(callee.expression, checker)?.valueDeclaration !== binding) return;
  const overload = checker.getResolvedSignature(query)?.declaration;
  if (
    !overload ||
    (!ts.isMethodSignature(overload) && !ts.isMethodDeclaration(overload) && !ts.isCallSignatureDeclaration(overload))
  )
    return;
  const callbackType = overload.parameters[query.arguments.length - 1]?.type;
  if (callbackType && isCallbackType(checker.getTypeAtLocation(callbackType))) return query;
}

function enclosingExecutedFunction(location: Node): Node | undefined {
  for (let child = location, parent = child.parent; parent; child = parent, parent = child.parent) {
    if (ts.isFunctionLike(parent)) return parent;
    if (
      ts.isPropertyDeclaration(parent) &&
      parent.initializer === child &&
      !(ts.getCombinedModifierFlags(parent) & ts.ModifierFlags.Static) &&
      !immediateInvocation(parent.parent)
    )
      return;
  }
}

// Cross only immediately invoked functions or proven callbacks on the same pool. An ordinary
// nested function or a callback passed to opaque code might never run.
function insideMysqlInsertCallback(call: CallExpression, receiver: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(receiver)) return false;
  const binding = resolvedSymbol(receiver, checker)?.valueDeclaration;
  if (!binding) return false;
  const declaration = enclosingBinding(binding);
  if (!ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const)) return false;

  let current: Node = call;
  const visited = new Set<Node>();
  for (;;) {
    const callback = enclosingExecutedFunction(current);
    if (
      !callback ||
      (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback) && !ts.isFunctionDeclaration(callback)) ||
      callback.asteriskToken ||
      visited.has(callback)
    )
      return false;
    visited.add(callback);
    const invoked = immediateInvocation(callback);
    if (invoked) {
      current = invoked;
      continue;
    }
    const query = mysqlCallbackQuery(callback, binding, checker);
    if (!query) return false;
    if (mysql2Insert(query, receiver.text, checker)) return true;
    current = query;
  }
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const lookup = idLookup(call, context);
  if (!lookup || !ts.isPropertyAccessExpression(call.expression)) return;
  const { receiver, library } = lookup;
  const handle = ts.skipOuterExpressions(receiver);
  if (!context.isPackageType(receiver, library.packages, library.typeNames) || isParameter(handle, context.checker))
    return;
  const callback = library === libraries.mysql2 && insideMysqlInsertCallback(call, handle, context.checker);
  if (!callback) {
    const statement = statementAwaiting(call);
    if (!statement || !ts.isBlock(statement.parent)) return;
    const siblings = statement.parent.statements;
    const previous = awaitedOf(siblings[siblings.indexOf(statement) - 1]);
    if (!previous || !library.insertsOn(previous, handle.getText(), context.checker)) return;
  }
  const hint = callback ? 'read `insertId` from the INSERT callback result' : library.hint;
  context.report(
    call.expression.name,
    RULE,
    `SELECT LAST_INSERT_ID() is per connection, and this pool can run it on a different connection than the INSERT before it, returning another insert's ID. Instead, ${hint}.`,
  );
}

export { check };

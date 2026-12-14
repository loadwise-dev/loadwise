// prototype-pollution: request-controlled keys written into an object without filtering.
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { ts } from '../../shared/analysis/compiler.js';
import { isGuardedByCondition, isReassigned } from '../taint/guards.js';
import { unwrap } from './literals.js';
import { reportTraced } from './report.js';
import { safeReleaseReason } from './prototype-safe-releases.js';
import type {
  BinaryExpression,
  CallExpression,
  Expression,
  ForInStatement,
  ForOfStatement,
  Node,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, LibraryCall, SecurityRuleContext, Trace } from '../../shared/types.js';

const ruleId = 'prototype-pollution';
const message =
  'Keys from `<source>` are written into an object without filtering, so `__proto__` or `constructor` can change the prototype of every object. Reject those keys, or copy only known fields.';
const singleKeyReason = 'Sets one own key; pollution needs a nested write.';
const deepMergeFunctions = new Set(['merge', 'mergeWith', 'defaultsDeep']);
const pathWriteFunctions = new Set(['set', 'setWith', 'update', 'updateWith', 'setProperty']);
const libraryMethods = new Set([...deepMergeFunctions, ...pathWriteFunctions]);
const pathLibraries = /^(?:lodash(?:-es)?(?:\/.*)?|object-path|dot-prop)$/;
const parameterPathReason =
  'Contextual: the key path is a function parameter; confirm callers never pass request-controlled keys.';
const prototypeKeys = ['__proto__', 'constructor', 'prototype'];
const pollutingKeys = ['__proto__', 'constructor'];

function reportMessage(traced: Pick<Trace, 'label'>) {
  return message.replace('<source>', traced.label);
}

function isNullPrototypeRoot(expression: Expression, checker: CheckerAdapter) {
  const name = unwrap(expression);
  const declaration = name && ts.isIdentifier(name) ? checker.getSymbolAtLocation(name)?.valueDeclaration : undefined;
  const initializer = declaration && ts.isVariableDeclaration(declaration) && unwrap(declaration.initializer);
  if (!initializer) return false;
  if (ts.isNewExpression(initializer)) return /^(?:Map|WeakMap)$/.test(initializer.expression.getText());
  return (
    ts.isCallExpression(initializer) &&
    initializer.expression.getText() === 'Object.create' &&
    initializer.arguments.length >= 1 &&
    unwrap(initializer.arguments[0]).kind === ts.SyntaxKind.NullKeyword
  );
}

// The string literals of `['a', 'b'].includes(key)`, or of `BLOCKED.has(key)` where `BLOCKED` is a
// const `new Set([...literals])` that is never added to.
function literalKeyList(receiver: Expression, method: string, checker: CheckerAdapter): string[] | undefined {
  let list: Expression | undefined = unwrap(receiver);
  if (method === 'has') {
    const declaration = ts.isIdentifier(list) ? checker.getSymbolAtLocation(list)?.valueDeclaration : undefined;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
      return;
    const created = unwrap(declaration.initializer);
    if (!created || !ts.isNewExpression(created) || created.expression.getText() !== 'Set') return;
    if (isSetMutated(declaration, checker)) return;
    list = created.arguments?.[0] && unwrap(created.arguments[0]);
  }
  if (!list || !ts.isArrayLiteralExpression(list) || !list.elements.every(ts.isStringLiteralLike)) return;
  return list.elements.flatMap((element) => (ts.isStringLiteralLike(element) ? [element.text] : []));
}

const setMutationCache = new WeakMap<VariableDeclaration, boolean>();

function isExported(declaration: VariableDeclaration) {
  const statement = declaration.parent.parent;
  return (
    ts.isVariableStatement(statement) &&
    !!statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  );
}

// `BLOCKED.has(key)` and `BLOCKED.size` read the set; any other reference (an alias, a computed
// method, an argument, an export) could reach `add` or `delete`.
function isSetRead(reference: Node) {
  const access = reference.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== reference) return false;
  if (access.name.text === 'size') return !ts.isAssignmentTarget(access);
  return access.name.text === 'has' && ts.isCallExpression(access.parent) && access.parent.expression === access;
}

function isSetMutated(declaration: VariableDeclaration, checker: CheckerAdapter) {
  const cached = setMutationCache.get(declaration);
  if (cached !== undefined) return cached;
  const symbol = checker.getSymbolAtLocation(declaration.name);
  const mutated =
    isExported(declaration) ||
    !!(function visit(node: Node): boolean | undefined {
      if (
        ts.isIdentifier(node) &&
        node !== declaration.name &&
        checker.getSymbolAtLocation(node) === symbol &&
        !isSetRead(node)
      )
        return true;
      return ts.forEachChild(node, visit);
    })(declaration.getSourceFile());
  setMutationCache.set(declaration, mutated);
  return mutated;
}

// Global pollution needs `__proto__`, or `constructor` followed by `prototype`. A `prototype` key
// on a plain object reaches no shared object; on a function it reaches the prototype of its
// instances, so it must be excluded only when the indexed object can be called.
function requiredExclusions(indexed: Expression | undefined, checker: CheckerAdapter) {
  if (!indexed) return pollutingKeys;
  const type = checker.getTypeAtLocation(indexed);
  const callable = (type.isUnion() ? (type.types ?? [type]) : [type]).some(
    (member) =>
      hasBitFlag(member.flags, ts.TypeFlags.Any) ||
      hasBitFlag(member.flags, ts.TypeFlags.Unknown) ||
      member.getCallSignatures().length > 0,
  );
  return callable ? prototypeKeys : pollutingKeys;
}

// Every sensitive name must be excluded on the control-flow path that reaches this use.
function hasPrototypeKeyGuard(key: Expression, use: Node, checker: CheckerAdapter, indexed?: Expression) {
  const binding = unwrap(key);
  if (!ts.isIdentifier(binding)) return false;
  const symbol = checker.getSymbolAtLocation(binding);
  const declaration = symbol?.valueDeclaration;
  if (!declaration) return false;
  const variable = ts.isBindingElement(declaration) ? declaration.parent.parent : declaration;
  if (!ts.isVariableDeclaration(variable)) return false;
  const scope = ts.findAncestor(use, ts.isFunctionLike) ?? use.getSourceFile();
  if (!(variable.parent.flags & ts.NodeFlags.Const) && isReassigned(scope, symbol, checker)) return false;
  return requiredExclusions(indexed, checker).every((excluded) =>
    isGuardedByCondition(use, (condition, truth) => {
      if (ts.isCallExpression(condition) && ts.isPropertyAccessExpression(condition.expression)) {
        const method = condition.expression;
        if (
          (method.name.text !== 'includes' && method.name.text !== 'has') ||
          condition.arguments.length !== 1 ||
          checker.getSymbolAtLocation(unwrap(condition.arguments[0])) !== symbol
        )
          return false;
        const options = literalKeyList(method.expression, method.name.text, checker);
        if (!options) return false;
        const contains = options.includes(excluded);
        return truth ? !contains : contains;
      }
      if (!ts.isBinaryExpression(condition)) return false;
      const operator = condition.operatorToken.kind;
      if (operator !== ts.SyntaxKind.EqualsEqualsEqualsToken && operator !== ts.SyntaxKind.ExclamationEqualsEqualsToken)
        return false;
      const equal = truth === (operator === ts.SyntaxKind.EqualsEqualsEqualsToken);
      for (const [subject, literal] of [
        [condition.left, condition.right],
        [condition.right, condition.left],
      ]) {
        const value = unwrap(literal);
        if (!ts.isStringLiteralLike(value) || checker.getSymbolAtLocation(unwrap(subject)) !== symbol) continue;
        return equal ? value.text !== excluded : value.text === excluded;
      }
      return false;
    }),
  );
}

const primitiveTypes =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.BigIntLike |
  ts.TypeFlags.Undefined |
  ts.TypeFlags.Null;

// The `__proto__` setter ignores a primitive, and an own `constructor` key set to one reaches no
// other object.
function isPrimitiveValue(expression: Expression, checker: CheckerAdapter) {
  const type = checker.getTypeAtLocation(expression);
  const members = type.isUnion() && type.types ? type.types : [type];
  return members.every((member) => member.flags & primitiveTypes);
}

function rootExpression(node: Expression) {
  let current = unwrap(node);
  while (current && (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)))
    current = unwrap(current.expression);
  return current;
}

function hasDynamicElementAccess(target: Expression): boolean {
  for (let access: Expression | undefined = target; access; access = unwrap(access.expression)) {
    if (!ts.isElementAccessExpression(access) && !ts.isPropertyAccessExpression(access)) return false;
    if (ts.isElementAccessExpression(access) && !ts.isStringLiteralLike(access.argumentExpression)) return true;
  }
  return false;
}

function isSyntacticPrimitive(expression: Expression): boolean {
  const node = unwrap(expression);
  if (
    ts.isStringLiteralLike(node) ||
    ts.isNumericLiteral(node) ||
    ts.isNoSubstitutionTemplateLiteral(node) ||
    node.kind === ts.SyntaxKind.TrueKeyword ||
    node.kind === ts.SyntaxKind.FalseKeyword ||
    node.kind === ts.SyntaxKind.NullKeyword
  ) {
    return true;
  }
  return (
    ts.isPrefixUnaryExpression(node) &&
    (node.operator === ts.SyntaxKind.PlusToken || node.operator === ts.SyntaxKind.MinusToken) &&
    ts.isNumericLiteral(unwrap(node.operand))
  );
}

// `target[key] = target[key] ?? {}`: for `__proto__` this stores the existing prototype back, for
// `constructor` an own copy of the inherited function, so the write reaches no other object. A
// nested write through the result is checked on its own.
function isDefaultingWrite(target: Expression, value: Expression) {
  const fallback = unwrap(value);
  if (!ts.isBinaryExpression(fallback)) return false;
  const operator = fallback.operatorToken.kind;
  if (operator !== ts.SyntaxKind.QuestionQuestionToken && operator !== ts.SyntaxKind.BarBarToken) return false;
  const empty = unwrap(fallback.right);
  const isEmptyLiteral =
    (ts.isObjectLiteralExpression(empty) && !empty.properties.length) ||
    (ts.isArrayLiteralExpression(empty) && !empty.elements.length);
  return isEmptyLiteral && unwrap(fallback.left).getText() === target.getText();
}

// `target[a][b] = value`, `target[a].x = value`: the first dynamic key may name `__proto__`.
function checkAssignment(node: BinaryExpression, context: SecurityRuleContext) {
  if (node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = unwrap(node.left);
  if (!ts.isElementAccessExpression(target) && !ts.isPropertyAccessExpression(target)) return;
  if (!hasDynamicElementAccess(target)) return;
  if (isNullPrototypeRoot(rootExpression(target), context.checker)) return;
  for (let access = unwrap(target.expression); access; access = unwrap(access.expression)) {
    if (!ts.isElementAccessExpression(access) && !ts.isPropertyAccessExpression(access)) break;
    if (!ts.isElementAccessExpression(access) || ts.isStringLiteralLike(access.argumentExpression)) continue;
    const traced = context.taint.trace(access.argumentExpression, 'proto-key');
    if (traced && hasPrototypeKeyGuard(access.argumentExpression, node, context.checker, access.expression)) continue;
    if (traced) return reportTraced(context, node, ruleId, reportMessage(traced), traced);
  }
  if (!ts.isElementAccessExpression(target) || ts.isStringLiteralLike(target.argumentExpression)) return;
  if (isSyntacticPrimitive(node.right) || isPrimitiveValue(node.right, context.checker)) return;
  if (isDefaultingWrite(target, node.right)) return;
  const traced = context.taint.trace(target.argumentExpression, 'proto-key');
  if (!traced) return checkParameterPathWrite(node, context);
  if (!hasPrototypeKeyGuard(target.argumentExpression, node, context.checker, target.expression))
    context.report(node, ruleId, reportMessage(traced), singleKeyReason, { taint: traced });
}

function isParameterIdentifier(node: Node, checker: CheckerAdapter) {
  if (!ts.isIdentifier(node)) return false;
  const declarations = checker.getSymbolAtLocation(node)?.declarations ?? [];
  return declarations.some((declaration) => ts.isParameter(declaration));
}

function derivesFromParameter(expression: Expression, checker: CheckerAdapter) {
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (isParameterIdentifier(node, checker)) found = true;
    else ts.forEachChild(node, visit);
  })(expression);
  return found;
}

// `current = current[key]` inside the function that later writes `current[...]`: a nested path
// being walked.
function isWalkedPathVariable(expression: Expression, scope: Node) {
  const name = unwrap(expression);
  if (!name || !ts.isIdentifier(name)) return false;
  let walked = false;
  (function visit(node: Node): void {
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isIdentifier(node.left) &&
      node.left.text === name.text
    ) {
      const walkedFrom = unwrap(node.right);
      walked ||= ts.isElementAccessExpression(walkedFrom) && unwrap(walkedFrom.expression)?.getText() === name.text;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return walked;
}

// A guarded path array must be the one used at every step of the walk. Decline aliases,
// mutations and uses outside element reads, length checks and the membership tests themselves.
function protectedPathArray(index: Expression, scope: Node, checker: CheckerAdapter) {
  const entry = unwrap(index);
  if (!ts.isElementAccessExpression(entry) || !ts.isIdentifier(entry.expression)) return false;
  const symbol = checker.getSymbolAtLocation(entry.expression);
  const parameter = symbol?.valueDeclaration;
  if (
    !parameter ||
    !ts.isParameter(parameter) ||
    !parameter.type ||
    !ts.isArrayTypeNode(parameter.type) ||
    isReassigned(scope, symbol, checker, true)
  )
    return false;
  const declaredName = parameter.name;
  function unchecked(node: Node): boolean | undefined {
    if (ts.isIdentifier(node) && node !== declaredName && checker.getSymbolAtLocation(node) === symbol) {
      const access = node.parent;
      if (
        ts.isPropertyAccessExpression(access) &&
        access.expression === node &&
        (access.name.text === 'length' ||
          (access.name.text === 'includes' &&
            ts.isCallExpression(access.parent) &&
            access.parent.expression === access))
      )
        return false;
      if (
        ts.isPropertyAccessExpression(access) &&
        access.expression === node &&
        access.name.text === 'push' &&
        ts.isCallExpression(access.parent) &&
        access.parent.expression === access &&
        access.parent.arguments.every(
          (argument) => ts.isStringLiteralLike(argument) && !prototypeKeys.includes(argument.text),
        )
      )
        return false;
      if (!ts.isElementAccessExpression(access) || access.expression !== node) return true;
      return !prototypeKeys.every((key) =>
        isGuardedByCondition(access, (test, truth) => {
          if (
            truth ||
            !ts.isCallExpression(test) ||
            test.arguments.length !== 1 ||
            !ts.isPropertyAccessExpression(test.expression)
          )
            return false;
          const arg = test.arguments[0];
          return (
            test.expression.name.text === 'includes' &&
            checker.getSymbolAtLocation(test.expression.expression) === symbol &&
            ts.isStringLiteralLike(arg) &&
            arg.text === key
          );
        }),
      );
    }
    return ts.forEachChild(node, (child) => unchecked(child) || undefined);
  }
  return !unchecked(scope);
}

// minimist's setKey: a key path handed in by the caller is walked and written with no `__proto__`
// check. Whether the path is attacker-controlled depends on the callers, so this stays contextual.
function checkParameterPathWrite(node: BinaryExpression, context: SecurityRuleContext) {
  const target = unwrap(node.left);
  if (!ts.isElementAccessExpression(target) || ts.isStringLiteralLike(target.argumentExpression)) return;
  const scope = ts.findAncestor(node, ts.isFunctionLike);
  if (!scope) return;
  if (!derivesFromParameter(target.argumentExpression, context.checker)) return;
  if (
    !isWalkedPathVariable(target.expression, scope) ||
    protectedPathArray(target.argumentExpression, scope, context.checker)
  )
    return;
  context.report(node, ruleId, reportMessage({ label: 'the key path argument' }), parameterPathReason);
}

function functionName(info: LibraryCall): string | undefined {
  if (info.method) return info.method;
  if (info.exported !== 'default') return info.exported;
  return info.module?.split('/').at(-1);
}

function sourceArguments(call: CallExpression, name: string) {
  if (name === 'mergeWith') return call.arguments.slice(1, -1);
  return call.arguments.slice(1);
}

function wholeRequest(expression: Expression, context: SecurityRuleContext) {
  const traced = context.taint.trace(expression, 'proto-key');
  return traced?.whole ? traced : undefined;
}

function checkLibraryCall(call: CallExpression, context: SecurityRuleContext) {
  if (call.arguments.length < 2) return;
  const callee = unwrap(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !libraryMethods.has(callee.name.text)) return;
  const info = context.libraryCall(call);
  if (!info?.module || !pathLibraries.test(info.module) || info.tier === 'name') return;
  const name = functionName(info);
  if (name === undefined) return;
  const libraryModule = info.module;
  if (deepMergeFunctions.has(name)) {
    for (const argument of sourceArguments(call, name)) {
      const traced = wholeRequest(argument, context);
      if (traced)
        return reportTraced(
          context,
          argument,
          ruleId,
          reportMessage(traced),
          traced,
          safeReleaseReason(libraryModule, context),
        );
    }
  } else if (pathWriteFunctions.has(name) && call.arguments.length >= 3) {
    if (isNullPrototypeRoot(call.arguments[0], context.checker)) return;
    const traced = context.taint.trace(call.arguments[1], 'proto-key');
    if (traced)
      reportTraced(
        context,
        call.arguments[1],
        ruleId,
        reportMessage(traced),
        traced,
        safeReleaseReason(libraryModule, context),
      );
  }
}

interface LocalFunction {
  declaration: Node;
  body: Node;
}

function localFunctionOf(call: CallExpression, checker: CheckerAdapter): LocalFunction | undefined {
  const callee = unwrap(call.expression);
  if (!ts.isIdentifier(callee)) return;
  let symbol = checker.getSymbolAtLocation(callee);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || declaration.getSourceFile().isDeclarationFile) return;
  if (ts.isFunctionDeclaration(declaration)) return { declaration, body: declaration };
  const initializer = ts.isVariableDeclaration(declaration) && unwrap(declaration.initializer);
  if (initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer)))
    return { declaration, body: initializer };
}

function hasUnguardedMergeStep(loop: Node, key: Expression, local: LocalFunction, checker: CheckerAdapter) {
  const symbol = checker.getSymbolAtLocation(key);
  if (!symbol) return false;
  let writesKey = false;
  let callsMerge = false;
  let unguarded = false;
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node)) return;
    const writes =
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isElementAccessExpression(node.left) &&
      checker.getSymbolAtLocation(node.left.argumentExpression) === symbol;
    const called =
      ts.isCallExpression(node) &&
      ts.isIdentifier(node.expression) &&
      checker.getSymbolAtLocation(node.expression)?.valueDeclaration;
    const recurses = called === local.declaration || called === local.body;
    writesKey ||= writes;
    callsMerge ||= recurses;
    if (writes || recurses) unguarded ||= !hasPrototypeKeyGuard(key, node, checker);
    ts.forEachChild(node, visit);
  })(loop);
  return writesKey && callsMerge && unguarded;
}

function loopKey(loop: ForInStatement | ForOfStatement, checker: CheckerAdapter) {
  const declaration = loop.initializer;
  if (!ts.isVariableDeclarationList(declaration) || declaration.declarations.length !== 1) return;
  const [variable] = declaration.declarations;
  if (ts.isIdentifier(variable.name)) return variable.name;
  if (!ts.isForOfStatement(loop) || !ts.isArrayBindingPattern(variable.name)) return;
  const source = unwrap(loop.expression);
  if (!ts.isCallExpression(source)) return;
  const callee = unwrap(source.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.name.text !== 'entries' ||
    !isUnshadowedGlobal(unwrap(callee.expression), 'Object', checker)
  )
    return;
  const [key] = variable.name.elements;
  return key && ts.isBindingElement(key) && !key.dotDotDotToken && ts.isIdentifier(key.name) ? key.name : undefined;
}

// A project-local recursive merge: a key loop that assigns `target[key]` and calls the function
// again.
function isUnguardedRecursiveMerge(local: LocalFunction, checker: CheckerAdapter) {
  let merges = false;
  (function visit(node: Node): void {
    if ((ts.isForInStatement(node) || ts.isForOfStatement(node)) && !merges) {
      const key = loopKey(node, checker);
      merges = key !== undefined && hasUnguardedMergeStep(node, key, local, checker);
    }
    ts.forEachChild(node, visit);
  })(local.body);
  return merges;
}

const localMergeCache = new WeakMap<Node, boolean>();

function isCachedUnguardedRecursiveMerge(local: LocalFunction, checker: CheckerAdapter): boolean {
  const cached = localMergeCache.get(local.body);
  if (cached !== undefined) return cached;
  const result = isUnguardedRecursiveMerge(local, checker);
  localMergeCache.set(local.body, result);
  return result;
}

function checkLocalMerge(call: CallExpression, context: SecurityRuleContext) {
  if (call.arguments.length < 2) return;
  const local = localFunctionOf(call, context.checker);
  if (!local || !isCachedUnguardedRecursiveMerge(local, context.checker)) return;
  for (const argument of call.arguments.slice(1)) {
    const traced = wholeRequest(argument, context);
    if (traced) return reportTraced(context, argument, ruleId, reportMessage(traced), traced);
  }
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  checkLibraryCall(call, context);
  checkLocalMerge(call, context);
}

export { checkAssignment, checkCall };

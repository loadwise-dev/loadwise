// Phase 5 performance rules:
// - unbounded-promise-all
// - mongoose-missing-lean
// - mikroorm-missing-identity-map-bypass
// - sequelize-missing-raw
// - graphql-n-plus-one-resolver
// - react-context-value-recreated
// - node-event-listener-leak
// - json-stringify-in-loop
import { ts } from '../engine/compiler.js';
import { standardInterface } from '../collections/repeated.js';
import { isProjectFunction, signatureDeclaration } from '../query-loops/service-call-resolution.js';
import { checkMongooseMissingLean } from './mongoose-lean.js';
import { checkMikroOrmIdentityMap } from './mikroorm-identity-map.js';
import { checkSequelizeMissingRaw } from './sequelize-raw.js';
import { checkNodeEventListenerLeak } from './node-event-listener-leak.js';
import { dependsOnSymbols, forwardsKeyToQuery, listParent } from './graphql-list-lookups.js';
import { isTestSource } from '../analysis/review-context.js';
import { propertyName } from '../schema/ts-helpers.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { staticMemberName, staticPropertyName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import {
  MAX_SOURCE_DEPTH,
  conditionalAssignments,
  freshSelectedProperty,
  constSource,
  containsMatchingNode,
  enclosingLoop,
  isGlobalMethodCall,
  valueSymbol,
} from './phase5-ast.js';
import { consoleDiagnosticCall, enclosingText, isPerItemOutput } from './json-stringify-output.js';
import { checkUnboundedPromiseAll } from './unbounded-promise-all.js';
import type {
  ArrowFunction,
  BindingName,
  CallExpression,
  Expression,
  FunctionExpression,
  Identifier,
  JsxOpeningElement,
  JsxSelfClosingElement,
  MethodDeclaration,
  Node,
  ObjectLiteralExpression,
  ParameterDeclaration,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';

const GQL_ROOT_TYPES = new Set(['Query', 'Mutation', 'Subscription']);
const GQL_DECORATORS = new Set(['ResolveField', 'ResolveProperty']);
const GQL_PARENT_DECORATORS = new Set(['Parent', 'Root']);
const DB_HTTP_METHODS = new Set([
  'findMany',
  'findUnique',
  'findUniqueOrThrow',
  'findFirst',
  'findFirstOrThrow',
  'findOne',
  'findById',
  'findByPk',
  'find',
  'query',
  'execute',
  'select',
  'get',
  'post',
  'put',
  'patch',
  'delete',
]);
const IN_MEMORY_COLLECTIONS = new Set(['Map', 'ReadonlyMap', 'Set', 'ReadonlySet', 'WeakMap', 'WeakSet']);
const HTTP_RECEIVERS = new Set(['axios', 'got', 'ky', 'undici', 'http', 'https']);
const GET_CLIENT_PACKAGES = ['@nestjs/axios', 'better-sqlite3', '@types/better-sqlite3', 'sqlite3'];

// --- Rule 3: graphql-n-plus-one-resolver ---------------------------------------------------------

function hasGraphqlDecorator(node: MethodDeclaration | ParameterDeclaration, names: ReadonlySet<string>): boolean {
  if (!node.modifiers) return false;
  for (const mod of node.modifiers) {
    if (!ts.isDecorator(mod)) continue;
    const expr = ts.skipOuterExpressions(mod.expression);
    if (ts.isIdentifier(expr) && names.has(expr.text)) return true;
    if (ts.isCallExpression(expr) && ts.isIdentifier(expr.expression) && names.has(expr.expression.text)) {
      return true;
    }
  }
  return false;
}

function isResolverMapField(fn: MethodDeclaration | FunctionExpression | ArrowFunction): boolean {
  const prop = fn.parent;
  if (!prop) return false;
  let fieldObject: ObjectLiteralExpression | undefined;
  if (ts.isMethodDeclaration(fn) && ts.isObjectLiteralExpression(prop)) {
    fieldObject = prop;
  } else if (ts.isPropertyAssignment(prop) && prop.initializer === fn && ts.isObjectLiteralExpression(prop.parent)) {
    fieldObject = prop.parent;
  }
  if (!fieldObject) return false;
  const typeProp = fieldObject.parent;
  if (!typeProp || !ts.isPropertyAssignment(typeProp) || typeProp.initializer !== fieldObject) return false;
  const typeName = propertyName(typeProp);
  if (!typeName || GQL_ROOT_TYPES.has(typeName)) return false;
  const resolverMap = typeProp.parent;
  if (!ts.isObjectLiteralExpression(resolverMap)) return false;
  const owner = resolverMap.parent;
  if (ts.isVariableDeclaration(owner) && ts.isIdentifier(owner.name) && /resolver/i.test(owner.name.text)) {
    return true;
  }
  return (
    fn.parameters.length >= 1 &&
    ts.isIdentifier(fn.parameters[0].name) &&
    /^(?:parent|root)$/.test(fn.parameters[0].name.text)
  );
}

function isGraphqlFieldResolver(node: Node): node is MethodDeclaration | FunctionExpression | ArrowFunction {
  if (ts.isMethodDeclaration(node) && hasGraphqlDecorator(node, GQL_DECORATORS)) return true;
  if (ts.isMethodDeclaration(node) || ts.isFunctionExpression(node) || ts.isArrowFunction(node)) {
    return isResolverMapField(node);
  }
  return false;
}

function usesDataLoader(fn: Node): boolean {
  return containsMatchingNode(
    fn,
    (node) =>
      (ts.isIdentifier(node) && /dataloader/i.test(node.text)) ||
      (ts.isCallExpression(node) &&
        ts.isPropertyAccessExpression(node.expression) &&
        (node.expression.name.text === 'load' || node.expression.name.text === 'loadMany')),
    false,
  );
}

function isDbOrHttpCall(node: Node, context: PerformanceRuleContext): node is CallExpression {
  if (!ts.isCallExpression(node)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (ts.isIdentifier(callee)) return callee.text === 'fetch' || callee.text === 'knex';
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const method = callee.name.text;
  if (!DB_HTTP_METHODS.has(method)) return false;
  if (method === 'find' || method === 'select') {
    const firstArg = node.arguments[0];
    if (firstArg && (ts.isArrowFunction(firstArg) || ts.isFunctionExpression(firstArg))) return false;
    const receiverSource = ts.isIdentifier(callee.expression)
      ? constSource(callee.expression, context.checker)
      : undefined;
    const receiverType = context.checker.getNonNullableType(context.checker.getTypeAtLocation(callee.expression));
    if (
      ts.isArrayLiteralExpression(receiverSource ?? callee.expression) ||
      (receiverType.getProperty('length') !== undefined && receiverType.getProperty('findIndex') !== undefined)
    ) {
      return false;
    }
  }
  const owner =
    standardInterface(node, context.checker) ?? context.checker.getTypeAtLocation(callee.expression).getSymbol()?.name;
  if (owner !== undefined && IN_MEMORY_COLLECTIONS.has(owner)) return false;
  if (method !== 'get' && method !== 'delete') return true;
  if (method === 'delete') return true;

  // A generic get can be an in-memory read. Require independent client or return-type evidence.
  const receiver = unwrapExpression(callee.expression);
  const name = ts.isPropertyAccessExpression(receiver) ? receiver.name : receiver;
  return (
    (ts.isIdentifier(name) && HTTP_RECEIVERS.has(name.text)) ||
    context.isPackageType(receiver, GET_CLIENT_PACKAGES) ||
    context.checker.getTypeAtLocation(node).getProperty('then') !== undefined
  );
}

function callsProjectQuery(call: CallExpression, context: PerformanceRuleContext): boolean {
  if (!ts.isPropertyAccessExpression(unwrapExpression(call.expression))) return false;
  if (!context.checker.getTypeAtLocation(call).getProperty('then')) return false;
  const method = signatureDeclaration(call, context.checker);
  if (!isProjectFunction(method) || !ts.isMethodDeclaration(method) || usesDataLoader(method.body)) return false;

  // Follow one call edge and stop at functions that the service method may never invoke.
  return containsMatchingNode(method.body, (node) => isDbOrHttpCall(node, context));
}

function delegatedResolverQuery(
  resolver: MethodDeclaration | FunctionExpression | ArrowFunction,
  context: PerformanceRuleContext,
): CallExpression | undefined {
  if (!resolver.body) return;
  const { checker } = context;
  const parents =
    ts.isMethodDeclaration(resolver) && hasGraphqlDecorator(resolver, GQL_DECORATORS)
      ? resolver.parameters.filter((parameter) => hasGraphqlDecorator(parameter, GQL_PARENT_DECORATORS))
      : resolver.parameters.slice(0, 1);
  const symbols = new Set<SymbolAdapter>();
  for (const parameter of parents) {
    for (const name of bindingIdentifiers(parameter.name, [])) {
      const symbol = valueSymbol(name, checker);
      if (symbol) symbols.add(symbol);
    }
  }
  if (symbols.size === 0) return;
  let readsList: boolean | undefined;
  let query: CallExpression | undefined;
  containsMatchingNode(resolver.body, (node) => {
    if (!ts.isCallExpression(node) || !node.arguments.some((argument) => dependsOnSymbols(argument, symbols, checker)))
      return false;
    if (!callsProjectQuery(node, context)) {
      readsList ??= listParent(resolver, context);
      if (!readsList || !forwardsKeyToQuery(node, symbols, { context, usesDataLoader })) return false;
    }
    query = node;
    return true;
  });
  return query;
}

function checkGraphqlNPlusOneResolver(
  node: MethodDeclaration | FunctionExpression | ArrowFunction,
  context: PerformanceRuleContext,
): void {
  if (!node.body || !isGraphqlFieldResolver(node)) return;
  let queryCall: CallExpression | undefined;
  function findQuery(current: Node): void {
    if (queryCall) return;
    // A named batch callback is only deferred work (e.g. DataLoader's batch function), not a direct resolver query.
    if (ts.isFunctionDeclaration(current)) return;
    if (
      ts.isVariableDeclaration(current) &&
      current.initializer &&
      (ts.isArrowFunction(current.initializer) || ts.isFunctionExpression(current.initializer))
    ) {
      return;
    }
    if (
      ts.isNewExpression(current) &&
      (ts.isIdentifier(current.expression)
        ? /dataloader/i.test(current.expression.text)
        : ts.isPropertyAccessExpression(current.expression) && /dataloader/i.test(current.expression.name.text))
    ) {
      return;
    }
    if (isDbOrHttpCall(current, context)) {
      queryCall = current;
      return;
    }
    ts.forEachChild(current, findQuery);
  }
  findQuery(node.body);
  queryCall ??= delegatedResolverQuery(node, context);
  if (queryCall) {
    context.report(
      queryCall,
      'graphql-n-plus-one-resolver',
      'GraphQL field resolver executes a database or HTTP query per parent item without DataLoader batching.',
    );
  }
}

// --- Rule 4: react-context-value-recreated -------------------------------------------------------

function isReactContextExpression(expr: Expression, context: PerformanceRuleContext): boolean {
  const type = context.checker.getTypeAtLocation(expr);
  const typeSymbol = type.getSymbol();
  const rawSymbol = context.checker.getSymbolAtLocation(expr);
  const symbol =
    rawSymbol && rawSymbol.flags & ts.SymbolFlags.Alias ? context.checker.getAliasedSymbol(rawSymbol) : rawSymbol;
  const decl = symbol?.valueDeclaration;
  const init =
    decl && ts.isVariableDeclaration(decl) && decl.initializer ? ts.skipOuterExpressions(decl.initializer) : undefined;
  if (init && ts.isObjectLiteralExpression(init)) return false;
  // An application type merely named `Context` is not React's; React's lives in a declaration file.
  const isReactNamedContext =
    typeSymbol?.name === 'Context' &&
    (typeSymbol.declarations ?? []).some((declaration) => declaration.getSourceFile().isDeclarationFile);
  if (isReactNamedContext || (type.getProperty('Provider') && type.getProperty('Consumer'))) {
    return true;
  }
  if (init && ts.isCallExpression(init)) {
    const callee = ts.skipOuterExpressions(init.expression);
    const name = ts.isIdentifier(callee)
      ? callee.text
      : ts.isPropertyAccessExpression(callee)
        ? callee.name.text
        : undefined;
    if (name !== 'createContext') return false;
    // A local function with a body is the application's own factory, not React's createContext.
    const calleeSymbol = ts.isIdentifier(callee) ? context.checker.getSymbolAtLocation(callee) : undefined;
    return !calleeSymbol?.declarations?.some(
      (declaration) => ts.isFunctionDeclaration(declaration) && declaration.body,
    );
  }
  return false;
}

function checkReactContextValueRecreated(
  node: JsxOpeningElement | JsxSelfClosingElement,
  context: PerformanceRuleContext,
): void {
  const targetExpr =
    ts.isPropertyAccessExpression(node.tagName) && node.tagName.name.text === 'Provider'
      ? node.tagName.expression
      : node.tagName;
  if (!ts.isExpression(targetExpr)) return;
  let valueAttr;
  for (const attr of node.attributes.properties) {
    if (!ts.isJsxAttribute(attr) || !ts.isIdentifier(attr.name) || attr.name.text !== 'value') continue;
    valueAttr = attr;
    break;
  }
  if (!valueAttr?.initializer || !ts.isJsxExpression(valueAttr.initializer) || !valueAttr.initializer.expression)
    return;
  const expr = ts.skipOuterExpressions(valueAttr.initializer.expression);
  if (!ts.isObjectLiteralExpression(expr) && !ts.isArrayLiteralExpression(expr)) return;
  // Module-level elements are evaluated once, so their literal is not recreated per render.
  if (!ts.findAncestor(node, ts.isFunctionLike)) return;
  if (!isReactContextExpression(targetExpr, context)) return;
  context.report(
    valueAttr,
    'react-context-value-recreated',
    'Inline object or array literal in Context.Provider value creates a new reference on every render; wrap it in useMemo.',
  );
}

// --- Rule 6: json-stringify-in-loop --------------------------------------------------------------

function bindingIdentifiers(name: BindingName, into: Identifier[]): Identifier[] {
  if (ts.isIdentifier(name)) into.push(name);
  else
    for (const element of name.elements) if (!ts.isOmittedExpression(element)) bindingIdentifiers(element.name, into);
  return into;
}

// The names that take a new value on each pass: the item and index parameters of an array callback
// (not a reduce accumulator or the array itself) and the variables a `for` statement declares.
function iterationBindings(loop: Node): Identifier[] {
  if (ts.isCallExpression(loop)) {
    const callback = loop.arguments[0];
    if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return [];
    const first = ts.isPropertyAccessExpression(loop.expression) && loop.expression.name.text === 'reduce' ? 1 : 0;
    return callback.parameters.slice(first, first + 2).flatMap((parameter) => bindingIdentifiers(parameter.name, []));
  }
  const initializer =
    ts.isForStatement(loop) || ts.isForOfStatement(loop) || ts.isForInStatement(loop) ? loop.initializer : undefined;
  if (!initializer) return [];
  if (ts.isIdentifier(initializer) && (ts.isForOfStatement(loop) || ts.isForInStatement(loop))) return [initializer];
  if (!ts.isVariableDeclarationList(initializer)) return [];
  if (ts.isForStatement(loop) && (initializer.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const) return [];
  return initializer.declarations.flatMap((declaration) => bindingIdentifiers(declaration.name, []));
}

// The broader output cases also admit a fresh record made from direct item fields and literals.
function isDirectIterationValue(value: Expression, loop: Node, checker: CheckerAdapter): boolean {
  const expression = unwrapExpression(value);
  if (ts.isConditionalExpression(expression))
    return (
      isDirectIterationValue(expression.whenTrue, loop, checker) &&
      isDirectIterationValue(expression.whenFalse, loop, checker)
    );
  if (ts.isObjectLiteralExpression(expression)) {
    const names = expression.properties.map((property) => staticPropertyName(property.name));
    if (
      names.includes(undefined) ||
      names.includes('toJSON') ||
      names.includes('__proto__') ||
      new Set(names).size !== names.length
    )
      return false;
    let hasItemField = false;
    const plainFields = expression.properties.every((property) => {
      const field = ts.isPropertyAssignment(property)
        ? unwrapExpression(property.initializer)
        : ts.isShorthandPropertyAssignment(property)
          ? property.name
          : undefined;
      if (!field) return false;
      if (
        ts.isStringLiteralLike(field) ||
        ts.isNumericLiteral(field) ||
        field.kind === ts.SyntaxKind.TrueKeyword ||
        field.kind === ts.SyntaxKind.FalseKeyword ||
        field.kind === ts.SyntaxKind.NullKeyword
      )
        return true;
      if (!isDirectIterationValue(field, loop, checker)) return false;
      hasItemField = true;
      return true;
    });
    return plainFields && hasItemField;
  }
  let binding = expression;
  while (ts.isPropertyAccessExpression(binding) || ts.isElementAccessExpression(binding)) {
    if (staticMemberName(binding) === undefined) return false;
    binding = unwrapExpression(binding.expression);
  }
  if (!ts.isIdentifier(binding)) return false;
  const symbol = valueSymbol(binding, checker);
  return !!symbol && iterationBindings(loop).some((item) => valueSymbol(item, checker) === symbol);
}

function dependsOnIteration(
  value: Expression,
  serialize: CallExpression,
  loop: Node,
  checker: CheckerAdapter,
): boolean {
  const symbols = new Set(iterationBindings(loop).map((name) => checker.getSymbolAtLocation(name)));
  symbols.delete(undefined);
  if (symbols.size === 0) return false;
  function resolvesToIteration(
    expression: Expression,
    depth = 0,
    allowObjectLiteral = false,
    allowCall = true,
  ): boolean {
    const origin = unwrapExpression(expression);
    if (ts.isConditionalExpression(origin))
      return (
        resolvesToIteration(origin.whenTrue, depth, allowObjectLiteral, false) &&
        resolvesToIteration(origin.whenFalse, depth, allowObjectLiteral, false)
      );
    if (ts.isAwaitExpression(origin))
      return resolvesToIteration(origin.expression, depth, allowObjectLiteral, allowCall);
    if (ts.isPropertyAccessExpression(origin)) return resolvesToIteration(origin.expression, depth, false, allowCall);
    if (ts.isElementAccessExpression(origin))
      return (
        resolvesToIteration(origin.expression, depth, false, allowCall) ||
        resolvesToIteration(origin.argumentExpression, depth, false, allowCall)
      );
    if (ts.isCallExpression(origin))
      return (
        allowCall &&
        (resolvesToIteration(origin.expression, depth) ||
          origin.arguments.some((argument) => resolvesToIteration(argument, depth)))
      );
    if (allowObjectLiteral && ts.isObjectLiteralExpression(origin)) {
      const names = origin.properties.map((property) => staticPropertyName(property.name));
      if (names.includes(undefined) || new Set(names).size !== names.length) return false;
      return origin.properties.some((property) => {
        if (ts.isPropertyAssignment(property)) return resolvesToIteration(property.initializer, depth, true, allowCall);
        return ts.isShorthandPropertyAssignment(property) && resolvesToIteration(property.name, depth, true, allowCall);
      });
    }
    if (!ts.isIdentifier(origin)) return false;
    const symbol = valueSymbol(origin, checker);
    if (symbols.has(symbol)) return true;
    const isDestructured = !!symbol?.valueDeclaration && ts.isBindingElement(symbol.valueDeclaration);
    const source = depth < MAX_SOURCE_DEPTH ? constSource(origin, checker) : undefined;
    if (!source || (isDestructured && ts.isConditionalExpression(source))) return false;
    return resolvesToIteration(source, depth + 1, allowObjectLiteral && !isDestructured, allowCall);
  }

  // Whole-object output can depend on any field. A selected member cannot inherit proof from siblings.
  const selected = freshSelectedProperty(value, serialize, checker);
  if (selected && resolvesToIteration(selected, 0, true)) return true;
  if (resolvesToIteration(value, 0, true)) return true;
  const binding = unwrapExpression(value);
  if (ts.isIdentifier(binding)) {
    const alternatives = conditionalAssignments(binding, loop, checker);
    return alternatives.length > 0 && alternatives.every((branch) => resolvesToIteration(branch, 0, true, false));
  }
  return false;
}

// A `for` initializer and a `for...of` iterable are evaluated once, before the first pass.
function runsOncePerLoop(node: Node, loop: Node): boolean {
  const setup = ts.isForStatement(loop) ? loop.initializer : ts.isForOfStatement(loop) ? loop.expression : undefined;
  return setup !== undefined && node.pos >= setup.pos && node.end <= setup.end;
}

function isEscapingThrow(node: Node, loop: Node): boolean {
  // A throw ends a synchronous array callback's whole iteration; an async callback only rejects that item.
  if (ts.isCallExpression(loop) && isAsyncFunction(loop.arguments[0])) return false;
  const statement = ts.findAncestor(node, (ancestor) => ts.isThrowStatement(ancestor) || ts.isFunctionLike(ancestor));
  if (!statement || !ts.isThrowStatement(statement)) return false;
  for (let child: Node = statement; child.parent && !ts.isFunctionLike(child); child = child.parent) {
    const parent = child.parent;
    if (!ts.isTryStatement(parent)) continue;
    if ((parent.tryBlock === child && parent.catchClause) || (parent.finallyBlock && parent.finallyBlock !== child))
      return false;
  }
  return true;
}

function diagnosticPrecedesEscapingThrow(call: CallExpression, loop: Node, checker: CheckerAdapter): boolean {
  const statement = consoleDiagnosticCall(call, checker)?.parent;
  if (!statement || !ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const siblings = statement.parent.statements;
  const next = siblings[siblings.indexOf(statement) + 1];
  return next !== undefined && ts.isThrowStatement(next) && isEscapingThrow(next, loop);
}

function isJsonEquality(call: CallExpression): boolean {
  const parent = enclosingText(call).parent;
  return (
    ts.isBinaryExpression(parent) &&
    [
      ts.SyntaxKind.EqualsEqualsEqualsToken,
      ts.SyntaxKind.ExclamationEqualsEqualsToken,
      ts.SyntaxKind.EqualsEqualsToken,
      ts.SyntaxKind.ExclamationEqualsToken,
    ].includes(parent.operatorToken.kind)
  );
}

function checkJsonStringifyInLoop(call: CallExpression, context: PerformanceRuleContext, cliReason?: string): void {
  if (!isGlobalMethodCall(call, 'JSON', 'stringify', context.checker)) return;
  let loop = enclosingLoop(call);
  while (loop && runsOncePerLoop(call, loop)) loop = enclosingLoop(loop);
  if (!loop || isEscapingThrow(call, loop) || diagnosticPrecedesEscapingThrow(call, loop, context.checker)) return;
  const [value] = call.arguments;
  if (
    value &&
    (isPerItemOutput(call, loop, context.checker, () => isDirectIterationValue(value, loop, context.checker)) ||
      isJsonEquality(call)) &&
    dependsOnIteration(value, call, loop, context.checker)
  )
    return;
  context.report(
    call,
    'json-stringify-in-loop',
    'JSON.stringify runs inside a loop; serialize once outside the loop or stream the output.',
    cliReason,
  );
}

// --- Entrypoint ----------------------------------------------------------------------------------

function phase5CliReason(sourceFile: SourceFile, context: PerformanceRuleContext): string | undefined {
  const execCtx = classifyExecutionContext(sourceFile, context.program);
  return execCtx.runtime === 'cli-tooling' ? 'CLI or build-tooling context.' : undefined;
}

function checkPhase5PerfNode(
  node: Node,
  sourceFile: SourceFile,
  context: PerformanceRuleContext,
  cliReason?: string,
): void {
  if (ts.isCallExpression(node)) {
    checkUnboundedPromiseAll(node, context, cliReason);
    checkMongooseMissingLean(node, sourceFile, context);
    checkMikroOrmIdentityMap(node, context);
    checkSequelizeMissingRaw(node, sourceFile, context);
    checkNodeEventListenerLeak(node, context);
    checkJsonStringifyInLoop(node, context, cliReason);
  } else if (ts.isMethodDeclaration(node) || ts.isFunctionExpression(node) || ts.isArrowFunction(node)) {
    checkGraphqlNPlusOneResolver(node, context);
  } else if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
    checkReactContextValueRecreated(node, context);
  }
}

function collectPhase5PerfFindings(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  if (isTestSource(sourceFile.fileName)) return;
  const cliReason = phase5CliReason(sourceFile, context);
  function visit(node: Node): void {
    checkPhase5PerfNode(node, sourceFile, context, cliReason);
    ts.forEachChild(node, visit);
  }
  visit(sourceFile);
}

export { checkPhase5PerfNode, collectPhase5PerfFindings, phase5CliReason };

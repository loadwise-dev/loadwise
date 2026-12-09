// webhook-missing-idempotency-check: a webhook handler that inserts a row has to claim the event
// identity atomically and give up when the delivery is a duplicate.
import { ts } from '../engine/compiler.js';
import { effectiveProperty, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { enclosingWebhookHandler, fileRouteWebhooks, reportWebhookInsert } from './webhook-frameworks.js';
import { checkWebhookIdempotency } from './webhook-route-prefixes.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { importedFrom } from '../../security/bindings.js';
import { propertyAccessCallee } from './read-modify-write-libraries.js';
import { calleeName } from '../analysis/call-syntax.js';
import { returnsWhenClaimEmpty } from './webhook-claims.js';
import { SQL_QUERY_METHODS, SQL_QUERY_PACKAGES, staticSqlText } from './sql-call-shapes.js';
import { topLevelInsertValues } from './sql-select-star.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

const DATABASE_PACKAGES = [
  ...SQL_QUERY_PACKAGES,
  'mongoose',
  'sequelize',
  'typeorm',
  'drizzle-orm',
  'mongodb',
  '@adonisjs/lucid',
];
// Lucid's `firstOrCreate` and `updateOrCreate` look the row up before inserting it, so concurrent
// deliveries can both pass the lookup.
const INSERT_METHODS = new Set([
  'create',
  'createMany',
  'insert',
  'insertOne',
  'insertMany',
  'bulkCreate',
  'firstOrCreate',
  'updateOrCreate',
]);
const INSERT_SQL_RE = /^\s*insert\b/i;
const IDEMPOTENT_INSERT_SQL_RE = /\bon\s+conflict\s*\(\s*"?(event_?id)"?\s*\)\s+do\s+nothing\b/i;
const eventIdFields = new Set(['eventId', 'event_id']);
const generatedSqlId = /^(?:pg_catalog\.)?(?:gen_random_uuid|uuid_generate_v4|uuidv4)\s*\(\s*\)$/i;
const drizzlePackages = ['drizzle-orm'];

function isDatabaseCall(callee: PropertyAccessExpression, context: PerformanceRuleContext): boolean {
  return declaredInPackage(callee, context.checker, DATABASE_PACKAGES);
}

function unwrapConflictTarget(expr: Expression): Expression {
  const inner = ts.skipOuterExpressions(expr);
  return ts.isArrayLiteralExpression(inner) && inner.elements.length === 1
    ? ts.skipOuterExpressions(inner.elements[0])
    : inner;
}

function insertRows(arg: Expression | undefined): readonly ObjectLiteralExpression[] | undefined {
  if (!arg) return undefined;
  const expr = ts.skipOuterExpressions(arg);
  if (ts.isObjectLiteralExpression(expr)) return [expr];
  if (!ts.isArrayLiteralExpression(expr) || expr.elements.length === 0) return undefined;
  const rows: ObjectLiteralExpression[] = [];
  for (const el of expr.elements) {
    const inner = ts.skipOuterExpressions(el);
    if (!ts.isObjectLiteralExpression(inner)) return undefined;
    rows.push(inner);
  }
  return rows;
}

// Recognize the narrow Drizzle chain that inserts an event ID and ignores conflicts on that column.
function hasEventConflictTarget(
  insert: CallExpression,
  context: PerformanceRuleContext,
  requestSymbol?: SymbolAdapter,
): boolean {
  const table = insert.arguments[0];
  const values = chainedCall(insert, 'values');
  const conflict = values && chainedCall(values, 'onConflictDoNothing');
  const options = conflict?.arguments[0] && ts.skipOuterExpressions(conflict.arguments[0]);
  const rows = insertRows(values?.arguments[0]);
  if (!table || !ts.isIdentifier(table) || !rows || !options || !ts.isObjectLiteralExpression(options)) return false;
  const target = effectiveProperty(options, 'target');
  if (!target || target === 'unknown' || !ts.isPropertyAssignment(target)) return false;
  const column = unwrapConflictTarget(target.initializer);
  if (
    !ts.isPropertyAccessExpression(column) ||
    !ts.isIdentifier(column.expression) ||
    !eventIdFields.has(column.name.text)
  )
    return false;
  const binding = context.checker.getSymbolAtLocation(table);
  if (!binding || binding !== context.checker.getSymbolAtLocation(column.expression)) return false;
  return rows.every((row) => {
    const value = effectiveProperty(row, column.name.text);
    if (!value || value === 'unknown' || (!ts.isPropertyAssignment(value) && !ts.isShorthandPropertyAssignment(value)))
      return false;
    const written = ts.isPropertyAssignment(value) ? value.initializer : value.name;
    if (!requestSymbol) return stableClaimKeyShape(written, context.checker);
    return isStableRequestEventId(written, requestSymbol, context.checker);
  });
}

function chainedCall(call: CallExpression, method: string): CallExpression | undefined {
  const member = call.parent;
  if (!ts.isPropertyAccessExpression(member) || member.expression !== call || member.name.text !== method) return;
  return ts.isCallExpression(member.parent) && member.parent.expression === member ? member.parent : undefined;
}

function isInsertWithoutConflictHandling(
  call: CallExpression,
  callee: PropertyAccessExpression,
  context: PerformanceRuleContext,
  requestSymbol?: SymbolAdapter,
): boolean {
  if (!isDatabaseCall(callee, context)) return false;
  if (INSERT_METHODS.has(callee.name.text))
    return !(
      callee.name.text === 'insert' &&
      declaredInPackage(callee, context.checker, drizzlePackages) &&
      hasEventConflictTarget(call, context, requestSymbol)
    );
  if (!SQL_QUERY_METHODS.has(callee.name.text)) return false;
  const sql = staticSqlText(call.arguments[0]);
  if (!sql || !INSERT_SQL_RE.test(sql)) return false;
  const conflictMatch = IDEMPOTENT_INSERT_SQL_RE.exec(sql);
  if (!conflictMatch) return true;
  if (callee.name.text !== 'rawQuery') return false;
  const conflictTarget = conflictMatch[1].toLowerCase();
  const insert = topLevelInsertValues(sql);
  const eventId = insert?.columns.indexOf(conflictTarget) ?? -1;
  return eventId >= 0 && generatedSqlId.test(insert?.values[eventId] ?? '');
}

function constVariableInitializer(symbol: SymbolAdapter): Expression | undefined {
  let declaration: Node | undefined = symbol.valueDeclaration ?? symbol.declarations?.[0];
  while (
    declaration &&
    (ts.isBindingElement(declaration) ||
      ts.isObjectBindingPattern(declaration) ||
      ts.isArrayBindingPattern(declaration))
  ) {
    declaration = declaration.parent;
  }
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !declaration.initializer ||
    !(declaration.parent.flags & ts.NodeFlags.Const)
  )
    return;
  return ts.skipOuterExpressions(declaration.initializer);
}

function identifierReferencesSymbol(
  identifier: Identifier,
  target: SymbolAdapter,
  checker: CheckerAdapter,
  visited: Set<SymbolAdapter>,
): boolean {
  const symbol =
    ts.isShorthandPropertyAssignment(identifier.parent) && identifier.parent.name === identifier
      ? checker.getShorthandAssignmentValueSymbol(identifier.parent)
      : checker.getSymbolAtLocation(identifier);
  if (symbol === target) return true;
  if (!symbol || visited.has(symbol)) return false;
  const initializer = constVariableInitializer(symbol);
  if (!initializer) return false;
  visited.add(symbol);
  return valueReferencesSymbol(initializer, target, checker, visited);
}

function valueReferencesSymbol(
  node: Node,
  target: SymbolAdapter,
  checker: CheckerAdapter,
  visited = new Set<SymbolAdapter>(),
): boolean {
  let found = false;
  const visit = (current: Node): void => {
    if (found || ts.isFunctionLike(current)) return;
    if (ts.isIdentifier(current) && identifierReferencesSymbol(current, target, checker, visited)) {
      found = true;
      return;
    }
    ts.forEachChild(current, visit);
  };
  visit(node);
  return found;
}

const STABLE_EVENT_ID_NAME_RE =
  /^(?:id|(?:event|webhook|delivery|message|svix)[_-]?id|x-(?:github-delivery|webhook-id|event-id))$/i;

// Request methods that hand back inbound data unchanged. A call to any other method can generate a
// new value per delivery, so a field of its result cannot dedupe a redelivery.
const REQUEST_DATA_ACCESSORS = new Set([
  'json',
  'text',
  'body',
  'query',
  'params',
  'headers',
  'arrayBuffer',
  'formData',
]);

// A parameter binding, including a destructured leaf such as `{ body }` in `({ body })`.
function parameterBinding(declaration: Node): boolean {
  if (ts.isParameter(declaration)) return true;
  if (ts.isBindingElement(declaration)) return parameterBinding(declaration.parent);
  if (ts.isObjectBindingPattern(declaration) || ts.isArrayBindingPattern(declaration))
    return parameterBinding(declaration.parent);
  return false;
}

// Without a request symbol there is no exact request read to verify against, so a claim key only has
// to derive from the inbound handler parameters. An object allocated in the handler is generated per
// delivery, so a field of it cannot dedupe a redelivery: `{ id: randomUUID() }` and `makeEvent()` stay
// unguarded, while `body.eventId` and `await request.json()` are still accepted.
function claimKeyDerivesFromRequest(
  node: Node,
  field: string | undefined,
  checker: CheckerAdapter,
  visited = new Set<SymbolAdapter>(),
): boolean {
  const expr = ts.skipOuterExpressions(node);
  if (ts.isAwaitExpression(expr)) return claimKeyDerivesFromRequest(expr.expression, field, checker, visited);
  if (ts.isIdentifier(expr)) {
    const symbol = checker.getSymbolAtLocation(expr);
    if (!symbol || visited.has(symbol)) return false;
    const declaration = symbol.valueDeclaration ?? symbol.declarations?.[0];
    if (!declaration) return false;
    if (parameterBinding(declaration)) return true;
    if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) return false;
    visited.add(symbol);
    return claimKeyDerivesFromRequest(declaration.initializer, field, checker, visited);
  }
  if (ts.isObjectLiteralExpression(expr)) {
    if (field === undefined) return false;
    for (const property of expr.properties) {
      if (ts.isSpreadAssignment(property)) {
        if (claimKeyDerivesFromRequest(property.expression, undefined, checker, visited)) return true;
        continue;
      }
      if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) continue;
      if (staticPropertyName(property.name) !== field) continue;
      return ts.isShorthandPropertyAssignment(property)
        ? claimKeyDerivesFromRequest(property.name, undefined, checker, visited)
        : claimKeyDerivesFromRequest(property.initializer, undefined, checker, visited);
    }
    return false;
  }
  if (ts.isPropertyAccessExpression(expr) || ts.isElementAccessExpression(expr))
    return claimKeyDerivesFromRequest(expr.expression, undefined, checker, visited);
  if (ts.isCallExpression(expr)) {
    const callee = propertyAccessCallee(expr);
    return (
      !!callee &&
      REQUEST_DATA_ACCESSORS.has(callee.name.text) &&
      claimKeyDerivesFromRequest(callee.expression, undefined, checker, visited)
    );
  }
  if (
    ts.isBinaryExpression(expr) &&
    (expr.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      expr.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  ) {
    // Each fallback operand is its own claim key.
    return (
      claimKeyDerivesFromRequest(expr.left, field, checker, new Set(visited)) &&
      claimKeyDerivesFromRequest(expr.right, field, checker, new Set(visited))
    );
  }
  return false;
}

function stableClaimKeyShape(node: Node, checker: CheckerAdapter): boolean {
  const expr = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(expr))
    return STABLE_EVENT_ID_NAME_RE.test(expr.text) && claimKeyDerivesFromRequest(expr, undefined, checker);
  if (ts.isPropertyAccessExpression(expr))
    return (
      STABLE_EVENT_ID_NAME_RE.test(expr.name.text) &&
      claimKeyDerivesFromRequest(expr.expression, expr.name.text, checker)
    );
  if (ts.isElementAccessExpression(expr)) {
    const key = expr.argumentExpression && ts.skipOuterExpressions(expr.argumentExpression);
    return (
      !!key &&
      ts.isStringLiteralLike(key) &&
      STABLE_EVENT_ID_NAME_RE.test(key.text) &&
      claimKeyDerivesFromRequest(expr.expression, key.text, checker)
    );
  }
  if (
    ts.isBinaryExpression(expr) &&
    (expr.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      expr.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  )
    return stableClaimKeyShape(expr.left, checker) && stableClaimKeyShape(expr.right, checker);
  return false;
}

function bindingPropertyName(declaration: Node): string | undefined {
  if (!ts.isBindingElement(declaration)) return undefined;
  if (declaration.propertyName) {
    if (ts.isIdentifier(declaration.propertyName) || ts.isStringLiteral(declaration.propertyName))
      return declaration.propertyName.text;
    return undefined;
  }
  return ts.isIdentifier(declaration.name) ? declaration.name.text : undefined;
}

// `req.get('X-GitHub-Delivery')` and `req.header('x-webhook-id')` read the header that
// `req.headers['x-github-delivery']` reads. Only a literal event-ID name on a request header getter
// qualifies, so arbitrary request-dependent calls stay unstable claim keys.
const REQUEST_HEADER_GETTERS = new Set(['get', 'header']);

function isRequestEventIdHeader(
  call: CallExpression,
  requestSymbol: SymbolAdapter,
  checker: CheckerAdapter,
  visited: Set<SymbolAdapter>,
): boolean {
  const callee = propertyAccessCallee(call);
  if (!callee || !REQUEST_HEADER_GETTERS.has(callee.name.text) || call.arguments.length !== 1) return false;
  const header = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isStringLiteralLike(header) || !STABLE_EVENT_ID_NAME_RE.test(header.text)) return false;
  return valueReferencesSymbol(callee.expression, requestSymbol, checker, visited);
}

// `@Headers('x-github-delivery') deliveryId` is the delivery identity itself: Nest injects the named
// header, so a bare reference to that parameter is a stable claim key without a request member read.
// Only the framework decorator injects it, so a project look-alike by that name does not. `@Header`
// is the method decorator that sets a response header, not an inbound parameter source.
const EVENT_ID_HEADER_DECORATORS = new Set(['Headers']);
const nestCommonPackages = ['@nestjs/common'];

function nestEventIdHeaderDecorator(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!declaredInPackage(callee, checker, nestCommonPackages)) return false;
  const binding = ts.isIdentifier(callee) ? importedFrom(callee, checker) : undefined;
  if (binding?.exported !== undefined && binding.exported !== '*')
    return EVENT_ID_HEADER_DECORATORS.has(binding.exported);
  return EVENT_ID_HEADER_DECORATORS.has(calleeName(call) ?? '');
}

function eventIdHeaderParameter(symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  const declaration = symbol.valueDeclaration ?? symbol.declarations?.[0];
  if (!declaration || !ts.isParameter(declaration)) return false;
  for (const modifier of declaration.modifiers ?? []) {
    if (!ts.isDecorator(modifier) || !ts.isCallExpression(modifier.expression)) continue;
    if (!nestEventIdHeaderDecorator(modifier.expression, checker)) continue;
    const header = modifier.expression.arguments[0];
    const name = header && ts.skipOuterExpressions(header);
    if (name && ts.isStringLiteralLike(name) && STABLE_EVENT_ID_NAME_RE.test(name.text)) return true;
  }
  return false;
}

// `JSON.parse(req.body)` on a request-derived value without a reviver produces the same event ID on
// a redelivery, so a field of the parsed object is still a stable claim key. A shadowing local
// `JSON` or an arbitrary `parse` helper stays rejected.
function isUnshadowedJsonParse(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = propertyAccessCallee(call);
  if (!callee || callee.name.text !== 'parse' || call.arguments.length !== 1) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (!ts.isIdentifier(receiver) || receiver.text !== 'JSON') return false;
  const symbol = checker.getSymbolAtLocation(receiver);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  return !declaration || declaration.getSourceFile().isDeclarationFile;
}

// A value read from the inbound request itself: `req`, `req.body`, `(await req.json())`, `req.body()`
// or a local constant holding one of those. Only a known request data accessor hands inbound data
// back; a helper result such as `makeEvent(req).eventId` or `req.makeEvent().eventId` is generated
// per call, so it is not a stable claim key.
function requestValuePath(
  node: Node,
  requestSymbol: SymbolAdapter,
  checker: CheckerAdapter,
  visited: Set<SymbolAdapter>,
): boolean {
  const expr = ts.skipOuterExpressions(node);
  if (ts.isAwaitExpression(expr)) return requestValuePath(expr.expression, requestSymbol, checker, visited);
  if (ts.isIdentifier(expr)) {
    const symbol =
      ts.isShorthandPropertyAssignment(expr.parent) && expr.parent.name === expr
        ? checker.getShorthandAssignmentValueSymbol(expr.parent)
        : checker.getSymbolAtLocation(expr);
    if (!symbol) return false;
    if (symbol === requestSymbol) return true;
    if (visited.has(symbol)) return false;
    visited.add(symbol);
    const initializer = constVariableInitializer(symbol);
    return initializer !== undefined && requestValuePath(initializer, requestSymbol, checker, visited);
  }
  if (ts.isPropertyAccessExpression(expr) || ts.isElementAccessExpression(expr))
    return requestValuePath(expr.expression, requestSymbol, checker, visited);
  if (ts.isCallExpression(expr)) {
    if (isUnshadowedJsonParse(expr, checker)) {
      const input = expr.arguments[0];
      return input !== undefined && requestValuePath(input, requestSymbol, checker, visited);
    }
    const callee = propertyAccessCallee(expr);
    return (
      !!callee &&
      REQUEST_DATA_ACCESSORS.has(callee.name.text) &&
      requestValuePath(callee.expression, requestSymbol, checker, visited)
    );
  }
  return false;
}

function isStableRequestEventId(
  node: Expression,
  requestSymbol: SymbolAdapter,
  checker: CheckerAdapter,
  visited = new Set<SymbolAdapter>(),
): boolean {
  const expr = ts.skipOuterExpressions(node);
  if (
    ts.isBinaryExpression(expr) &&
    (expr.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      expr.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  ) {
    // Each fallback operand is its own claim key, so alias tracking in one must not make the other
    // look like a cycle.
    return (
      isStableRequestEventId(expr.left, requestSymbol, checker, new Set(visited)) &&
      isStableRequestEventId(expr.right, requestSymbol, checker, new Set(visited))
    );
  }
  if (ts.isPropertyAccessExpression(expr)) {
    return (
      STABLE_EVENT_ID_NAME_RE.test(expr.name.text) && requestValuePath(expr.expression, requestSymbol, checker, visited)
    );
  }
  if (ts.isElementAccessExpression(expr)) {
    const arg = ts.skipOuterExpressions(expr.argumentExpression);
    return (
      ts.isStringLiteral(arg) &&
      STABLE_EVENT_ID_NAME_RE.test(arg.text) &&
      requestValuePath(expr.expression, requestSymbol, checker, visited)
    );
  }
  if (ts.isCallExpression(expr)) return isRequestEventIdHeader(expr, requestSymbol, checker, visited);
  if (!ts.isIdentifier(expr)) return false;
  const symbol =
    ts.isShorthandPropertyAssignment(expr.parent) && expr.parent.name === expr
      ? checker.getShorthandAssignmentValueSymbol(expr.parent)
      : checker.getSymbolAtLocation(expr);
  if (!symbol || visited.has(symbol)) return false;
  if (eventIdHeaderParameter(symbol, checker)) return true;
  if (symbol === requestSymbol) return false;
  visited.add(symbol);
  const declaration = symbol.valueDeclaration ?? symbol.declarations?.[0];
  const boundName = declaration ? bindingPropertyName(declaration) : undefined;
  if (boundName !== undefined) {
    const initializer = constVariableInitializer(symbol);
    return (
      STABLE_EVENT_ID_NAME_RE.test(boundName) &&
      initializer !== undefined &&
      requestValuePath(initializer, requestSymbol, checker, visited)
    );
  }
  const initializer = constVariableInitializer(symbol);
  return initializer !== undefined && isStableRequestEventId(initializer, requestSymbol, checker, visited);
}

function referencesSymbolAnywhere(node: Node, target: SymbolAdapter, checker: CheckerAdapter): boolean {
  let found = false;
  const visit = (current: Node): void => {
    if (found) return;
    if (ts.isIdentifier(current) && checker.getSymbolAtLocation(current) === target) {
      found = true;
      return;
    }
    ts.forEachChild(current, visit);
  };
  visit(node);
  return found;
}

// `const claimed = await db.insert(t).values(..).onConflictDoNothing({target: t.eventId}).returning(..)`
function claimedEventVariable(
  statement: Node,
  context: PerformanceRuleContext,
  requestSymbol?: SymbolAdapter,
): string | undefined {
  if (!ts.isVariableStatement(statement)) return;
  const [declaration] = statement.declarationList.declarations;
  if (statement.declarationList.declarations.length !== 1 || !ts.isIdentifier(declaration.name)) return;
  let chain = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (chain && ts.isAwaitExpression(chain)) chain = ts.skipOuterExpressions(chain.expression);
  const steps = ['returning', 'onConflictDoNothing', 'values', 'insert'];
  for (const step of steps) {
    const callee = chain && ts.isCallExpression(chain) ? propertyAccessCallee(chain) : undefined;
    if (!chain || !callee || !ts.isCallExpression(chain) || callee.name.text !== step) return;
    if (step === 'insert') {
      const claimsEvent =
        declaredInPackage(callee, context.checker, drizzlePackages) &&
        isDatabaseCall(callee, context) &&
        hasEventConflictTarget(chain, context, requestSymbol);
      return claimsEvent ? declaration.name.text : undefined;
    }
    chain = ts.skipOuterExpressions(callee.expression);
  }
}

// A prior lookup cannot enforce uniqueness across concurrent deliveries; an atomic claim that returns early when empty can.
function unguardedInsert(handler: FunctionWithBody, context: PerformanceRuleContext): CallExpression | undefined {
  const firstParam = handler.parameters[0];
  const requestSymbol =
    firstParam && ts.isIdentifier(firstParam.name) ? context.checker.getSymbolAtLocation(firstParam.name) : undefined;
  function visitStatements(statements: readonly Node[]): CallExpression | undefined {
    for (let index = 0; index < statements.length; index++) {
      const found = visit(statements[index]);
      if (found) return found;
      const claimed = claimedEventVariable(statements[index], context, requestSymbol);
      if (claimed && statements[index + 1] && returnsWhenClaimEmpty(statements[index + 1], claimed))
        // The empty-result branch itself still runs for duplicate deliveries, so inspect it before stopping.
        return visit(statements[index + 1]);
    }
  }
  function visit(node: Node): CallExpression | undefined {
    if (ts.isFunctionLike(node)) return;
    if (ts.isBlock(node)) return visitStatements(node.statements);
    if (ts.isCallExpression(node)) {
      const callee = propertyAccessCallee(node);
      if (callee && isInsertWithoutConflictHandling(node, callee, context, requestSymbol)) return node;
    }
    return ts.forEachChild(node, visit);
  }
  return visit(handler.body);
}

// A middleware can declare `const advance = next` or `const advance = () => next()`; the declaration
// does not advance the chain, but calling the declared name does.
interface MiddlewareNextNames {
  aliases: Set<SymbolAdapter>;
  wrappers: Set<SymbolAdapter>;
}

function middlewareNextNames(
  statements: readonly Node[],
  nextSymbol: SymbolAdapter,
  checker: CheckerAdapter,
): MiddlewareNextNames {
  const aliases = new Set<SymbolAdapter>();
  const wrappers = new Set<SymbolAdapter>();
  for (const statement of statements) {
    if (!ts.isVariableStatement(statement) || statement.declarationList.declarations.length !== 1) continue;
    const [declaration] = statement.declarationList.declarations;
    if (!ts.isIdentifier(declaration.name) || !declaration.initializer) continue;
    const symbol = checker.getSymbolAtLocation(declaration.name);
    if (!symbol) continue;
    const initializer = ts.skipOuterExpressions(declaration.initializer);
    if (ts.isIdentifier(initializer) && checker.getSymbolAtLocation(initializer) === nextSymbol) aliases.add(symbol);
    else if (
      (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer)) &&
      referencesSymbolAnywhere(initializer.body, nextSymbol, checker)
    )
      wrappers.add(symbol);
  }
  return { aliases, wrappers };
}

function declaresMiddlewareNext(statement: Node, next: MiddlewareNextNames, checker: CheckerAdapter): boolean {
  if (!ts.isVariableStatement(statement) || statement.declarationList.declarations.length !== 1) return false;
  const [declaration] = statement.declarationList.declarations;
  if (!ts.isIdentifier(declaration.name)) return false;
  const symbol = checker.getSymbolAtLocation(declaration.name);
  return !!symbol && (next.aliases.has(symbol) || next.wrappers.has(symbol));
}

// A statement advances the chain when it calls `next`, an alias of it, or a wrapper around it. Only a
// call advances the chain: a statement that merely passes `next` to a helper it does not invoke keeps
// the delivery in this callback, so a later atomic claim still guards it.
function advancesMiddleware(
  node: Node,
  nextSymbol: SymbolAdapter,
  next: MiddlewareNextNames,
  checker: CheckerAdapter,
): boolean {
  let advanced = false;
  const visit = (current: Node): void => {
    if (advanced) return;
    if (ts.isCallExpression(current)) {
      const callee = ts.skipOuterExpressions(current.expression);
      const symbol = ts.isIdentifier(callee) ? checker.getSymbolAtLocation(callee) : undefined;
      if (symbol && (symbol === nextSymbol || next.aliases.has(symbol) || next.wrappers.has(symbol))) {
        advanced = true;
        return;
      }
    }
    ts.forEachChild(current, visit);
  };
  visit(node);
  return advanced;
}

function hasIdempotencyClaim(handler: FunctionWithBody, context: PerformanceRuleContext): boolean {
  if (!ts.isBlock(handler.body)) return false;
  const firstParam = handler.parameters[0];
  const requestSymbol =
    firstParam && ts.isIdentifier(firstParam.name) ? context.checker.getSymbolAtLocation(firstParam.name) : undefined;
  if (!requestSymbol) return false;
  const thirdParam = handler.parameters[2];
  const nextSymbol =
    thirdParam && ts.isIdentifier(thirdParam.name) ? context.checker.getSymbolAtLocation(thirdParam.name) : undefined;
  const { statements } = handler.body;
  const next = nextSymbol ? middlewareNextNames(statements, nextSymbol, context.checker) : undefined;
  for (let index = 0; index < statements.length; index++) {
    const claimed = claimedEventVariable(statements[index], context, requestSymbol);
    const nextStatement = statements[index + 1];
    if (
      claimed &&
      nextStatement &&
      returnsWhenClaimEmpty(nextStatement, claimed) &&
      !(nextSymbol && next && advancesMiddleware(nextStatement, nextSymbol, next, context.checker))
    )
      return true;
    if (
      nextSymbol &&
      next &&
      !declaresMiddlewareNext(statements[index], next, context.checker) &&
      advancesMiddleware(statements[index], nextSymbol, next, context.checker)
    )
      return false;
  }
  return false;
}

// Nest controllers take their route from decorators, so the check starts at the insert.
function checkFrameworkWebhookInsert(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = propertyAccessCallee(call);
  if (!callee || !(INSERT_METHODS.has(callee.name.text) || SQL_QUERY_METHODS.has(callee.name.text))) return;
  const webhook = enclosingWebhookHandler(call, context.checker);
  if (webhook && unguardedInsert(webhook.handler, context) === call) reportWebhookInsert(call, webhook.route, context);
}

// File-routed handlers take their route from the file path. A handler exported from another module
// is reported at the export that routes it.
function checkFileRouteWebhooks(source: SourceFile, context: PerformanceRuleContext): void {
  const reported = new Set<Node>();
  for (const webhook of fileRouteWebhooks(source, context.checker)) {
    const insert = unguardedInsert(webhook.handler, context);
    const at = insert && (insert.getSourceFile() === source ? insert : webhook.at);
    if (!at || reported.has(at)) continue;
    reported.add(at);
    reportWebhookInsert(at, webhook.route, context);
  }
}

function checkWebhookRules(call: CallExpression, context: PerformanceRuleContext): void {
  checkWebhookIdempotency(
    call,
    context,
    (handler) => unguardedInsert(handler, context),
    (handler) => hasIdempotencyClaim(handler, context),
  );
  checkFrameworkWebhookInsert(call, context);
}

export { checkFileRouteWebhooks, checkWebhookRules };

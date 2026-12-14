// Redis read-modify-write evidence, including transaction execution, WATCH and stable key identity.
import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  staticMemberName,
} from '../../shared/analysis/ast-semantics.js';
import { initializerOf } from '../schema/ts-helpers.js';
import { computedValue, declaredInMatchingPackage, propertyAccessCallee } from './read-modify-write-libraries.js';
import type { CallExpression, Expression, Identifier, Node, PropertyAccessExpression, Statement } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

const REDIS_PACKAGES = ['ioredis', 'redis', '@redis/client'];
// Write command -> read command, with the number of leading key arguments both take.
const REDIS_WRITES = new Map([
  ['set', { read: 'get', keyCount: 1 }],
  ['hset', { read: 'hget', keyCount: 2 }],
]);
// Commands that queue the writes after them; without WATCH the queued write still uses the stale read.
const REDIS_QUEUES = new Set(['multi', 'pipeline']);
const NUMBER_PARSERS = new Set(['Number', 'parseInt', 'parseFloat']);
const STRING_CONVERTERS = new Set(['String']);

function calledName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
}

// `Number(v)`, `parseInt(v ?? '0', 10)` or `+v`: the variable a numeric conversion parses, or the read
// itself in `Number(await redis.get(key))`.
function parsedValue(expression: Expression): Identifier | CallExpression | undefined {
  const value = ts.skipOuterExpressions(expression);
  let parsed: Expression | undefined;
  if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.PlusToken) parsed = value.operand;
  else if (ts.isCallExpression(value) && NUMBER_PARSERS.has(calledName(value) ?? '')) parsed = value.arguments[0];
  if (!parsed) return;
  parsed = ts.skipOuterExpressions(parsed);
  if (
    ts.isBinaryExpression(parsed) &&
    (parsed.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      parsed.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  )
    parsed = ts.skipOuterExpressions(parsed.left);
  if (ts.isIdentifier(parsed)) return parsed;
  const read = ts.isAwaitExpression(parsed) ? ts.skipOuterExpressions(parsed.expression) : undefined;
  return read && ts.isCallExpression(read) ? read : undefined;
}

// `String(n)` and `n.toString()` only format the number written.
function unwrapStringConversion(expression: Expression): Expression {
  const value = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(value)) return value;
  if (STRING_CONVERTERS.has(calledName(value) ?? '') && value.arguments[0])
    return ts.skipOuterExpressions(value.arguments[0]);
  const callee = propertyAccessCallee(value);
  if (callee?.name.text === 'toString' && value.arguments.length === 0)
    return ts.skipOuterExpressions(callee.expression);
  return value;
}

// A key with a call in it (`nextKey()`) may differ between the read and the write.
function containsCall(node: Node): boolean {
  return ts.isCallExpression(node) || !!ts.forEachChild(node, (child) => containsCall(child) || undefined);
}

function isAssignmentTo(node: Node, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  let target: Node | undefined;
  if (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  )
    target = node.left;
  else if (
    (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
    (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
  )
    target = node.operand;
  return !!target && ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol;
}

function isAssignedIn(node: Node, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  return (
    isAssignmentTo(node, symbol, checker) ||
    !!ts.forEachChild(node, (child) => isAssignedIn(child, symbol, checker) || undefined)
  );
}

// A `const` or a parameter the function never reassigns names the same value at the read and the
// write; a `let` such as `key = 'snapshot'` in between may not.
function isStableBinding(identifier: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(identifier);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration) return false;
  if (ts.isVariableDeclaration(declaration))
    return ts.isVariableDeclarationList(declaration.parent) && (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
  if (!ts.isParameter(declaration)) return false;
  return !isAssignedIn(declaration.parent, symbol, checker);
}

// Every variable in the key (`points:${userId}`) is stable; property names (`config.prefix`) are not
// variables.
function hasStableBindings(key: Node, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(key)) return isStableBinding(key, checker);
  if (ts.isPropertyAccessExpression(key)) return hasStableBindings(key.expression, checker);
  return !ts.forEachChild(key, (child) => !hasStableBindings(child, checker) || undefined);
}

// The variables an expression reads, in order; property names (`config.prefix`) are not variables.
function referencedVariables(node: Node, found: Identifier[] = []): Identifier[] {
  if (ts.isIdentifier(node)) found.push(node);
  else if (ts.isPropertyAccessExpression(node)) referencedVariables(node.expression, found);
  else ts.forEachChild(node, (child) => void referencedVariables(child, found));
  return found;
}

// Same text and every variable resolving to the same declaration, so a shadowing `key` in an inner
// block or a second client named alike does not match.
function sameExpression(left: Expression, right: Expression, checker: CheckerAdapter): boolean {
  const leftValue = ts.skipOuterExpressions(left);
  const rightValue = ts.skipOuterExpressions(right);
  if (leftValue.getText() !== rightValue.getText()) return false;
  const leftVariables = referencedVariables(leftValue);
  const rightVariables = referencedVariables(rightValue);
  if (leftVariables.length !== rightVariables.length) return false;
  return leftVariables.every((variable, index) => {
    const symbol = checker.getSymbolAtLocation(variable);
    return !!symbol && symbol === checker.getSymbolAtLocation(rightVariables[index]);
  });
}

function sameKeys(
  left: readonly Expression[],
  right: readonly Expression[],
  count: number,
  checker: CheckerAdapter,
): boolean {
  if (left.length < count || right.length < count) return false;
  for (let index = 0; index < count; index++) {
    const leftKey = ts.skipOuterExpressions(left[index]);
    if (containsCall(leftKey) || !sameExpression(leftKey, right[index], checker)) return false;
    if (!hasStableBindings(leftKey, checker)) return false;
  }
  return true;
}

// A stable object binding does not keep its property values unchanged through WATCH and GET.
function hasImmutableWatchProperties(key: Node, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(key) && !ts.isElementAccessExpression(key))
    return !ts.forEachChild(key, (child) => !hasImmutableWatchProperties(child, checker) || undefined);
  const name = staticMemberName(key);
  const receiver = ts.skipOuterExpressions(key.expression);
  const initializer = ts.isIdentifier(receiver) && constInitializer(receiver, checker);
  if (name === undefined || !initializer || !ts.isCallExpression(initializer)) return false;
  const freeze = propertyAccessCallee(initializer);
  if (freeze?.name.text !== 'freeze' || !isUnshadowedGlobal(freeze.expression, 'Object', checker)) return false;
  const object = initializer.arguments[0] && ts.skipOuterExpressions(initializer.arguments[0]);
  if (!object || !ts.isObjectLiteralExpression(object)) return false;
  const property = effectiveProperty(object, name, { guardSpreadGetters: true });
  return Boolean(
    property &&
    property !== 'unknown' &&
    ts.isPropertyAssignment(property) &&
    ts.isStringLiteralLike(ts.skipOuterExpressions(property.initializer)),
  );
}

function isRedisCommand(callee: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return declaredInMatchingPackage(callee, checker, (name) => REDIS_PACKAGES.includes(name));
}

function localFunction(call: CallExpression, checker: CheckerAdapter) {
  const name = ts.skipOuterExpressions(call.expression);
  if (call.questionDotToken || !ts.isIdentifier(name)) return;
  const initializer = constInitializer(name, checker);
  const symbol = !initializer && checker.getSymbolAtLocation(name);
  const target = initializer ?? (symbol ? symbol.valueDeclaration : undefined);
  if (!target || target.getSourceFile() !== call.getSourceFile()) return;
  if (ts.isArrowFunction(target)) return target;
  if (ts.isFunctionExpression(target) && !target.asteriskToken) return target;
  if (
    symbol &&
    ts.isFunctionDeclaration(target) &&
    target.body &&
    !target.asteriskToken &&
    !isAssignedIn(target.parent, symbol, checker)
  )
    return target;
}

function replacesValue(expression: Expression, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(expression);
  return (
    ts.isBinaryExpression(value) &&
    value.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    isAssignmentTo(value, symbol, checker) &&
    !referencedVariables(value.right).some((reference) => checker.getSymbolAtLocation(reference) === symbol)
  );
}

function definitelyReplaces(statement: Node, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  if (ts.isIfStatement(statement))
    return (
      !!statement.elseStatement &&
      definitelyReplaces(statement.thenStatement, symbol, checker) &&
      definitelyReplaces(statement.elseStatement, symbol, checker)
    );
  if (ts.isBlock(statement) && statement.statements.length === 1)
    return definitelyReplaces(statement.statements[0], symbol, checker);
  if (!ts.isExpressionStatement(statement)) return false;
  const expression = ts.skipOuterExpressions(statement.expression);
  if (replacesValue(expression, symbol, checker)) return true;
  const awaited = ts.isAwaitExpression(expression);
  const call = awaited ? ts.skipOuterExpressions(expression.expression) : expression;
  const helper = ts.isCallExpression(call) ? localFunction(call, checker) : undefined;
  if (!helper?.body) return false;
  if (!awaited && ts.getModifiers(helper)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
    return false;
  if (!ts.isBlock(helper.body)) return replacesValue(helper.body, symbol, checker);
  const [only] = helper.body.statements;
  return (
    helper.body.statements.length === 1 &&
    ts.isExpressionStatement(only) &&
    replacesValue(only.expression, symbol, checker)
  );
}

// `const value = await redis.get(key)`, the read the write parsed.
function redisReadOf(variable: Identifier, checker: CheckerAdapter): CallExpression | undefined {
  // Only a replacement on the path to this use can exclude the original GET value.
  const symbol = checker.getSymbolAtLocation(variable);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration)) return;
  if (!isStableBinding(variable, checker)) {
    const block = ts.findAncestor(declaration, ts.isBlock);
    if (!block || declaration.end >= variable.pos || variable.end > block.end) return;
    for (let current: Node = variable; current !== block && !ts.isFunctionLike(current); current = current.parent) {
      if (!ts.isStatement(current) || !ts.isBlock(current.parent)) continue;
      if (
        current.parent.statements.some(
          (statement) =>
            statement.pos >= declaration.end &&
            statement.end <= current.pos &&
            definitelyReplaces(statement, symbol, checker),
        )
      )
        return;
    }
  }
  if (!declaration.initializer) return;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isAwaitExpression(initializer)) return;
  const read = ts.skipOuterExpressions(initializer.expression);
  return ts.isCallExpression(read) ? read : undefined;
}

// Find the Redis client and whether the write is queued by MULTI or a non-transactional pipeline.
function redisQueue(receiver: Expression, checker: CheckerAdapter): PropertyAccessExpression | undefined {
  const value = ts.skipOuterExpressions(receiver);
  let current: Node | undefined = ts.isIdentifier(value) ? initializerOf(value, checker) : value;
  if (!current) return;
  while (ts.isCallExpression(current)) {
    const callee = propertyAccessCallee(current);
    if (!callee) return;
    if (REDIS_QUEUES.has(callee.name.text.toLowerCase()) && isRedisCommand(callee, checker)) return callee;
    current = ts.skipOuterExpressions(callee.expression);
  }
}

function queuedExecution(write: CallExpression, checker: CheckerAdapter): CallExpression | undefined {
  let current = write;
  while (ts.isPropertyAccessExpression(current.parent)) {
    const callee = current.parent;
    const next = callee.parent;
    if (
      callee.expression !== current ||
      !ts.isCallExpression(next) ||
      next.expression !== callee ||
      callee.questionDotToken
    )
      break;
    if (callee.name.text.toLowerCase() === 'exec' && isRedisCommand(callee, checker)) return next;
    current = next;
  }
}

function storedExecutions(write: CallExpression, receiver: Identifier, checker: CheckerAdapter): CallExpression[] {
  const executions: CallExpression[] = [];
  const writeStatement = ts.findAncestor(write, ts.isStatement);
  if (!writeStatement || !ts.isBlock(writeStatement.parent) || !isStableBinding(receiver, checker)) return executions;

  // The queued write can be consumed once on each path. Branches that return or throw do not
  // reach later siblings, and declarations do not execute their callbacks.
  function collect(statement: Node): boolean {
    if (ts.isBlock(statement)) return statement.statements.some(collect);
    if (ts.isIfStatement(statement)) {
      const condition = ts.skipOuterExpressions(statement.expression);
      if (condition.kind === ts.SyntaxKind.TrueKeyword) return collect(statement.thenStatement);
      if (condition.kind === ts.SyntaxKind.FalseKeyword)
        return !!statement.elseStatement && collect(statement.elseStatement);
      const thenStops = collect(statement.thenStatement);
      const elseStops = !!statement.elseStatement && collect(statement.elseStatement);
      return thenStops && elseStops;
    }
    if (ts.isThrowStatement(statement)) return true;
    const returns = ts.isReturnStatement(statement);
    if (!returns && !ts.isExpressionStatement(statement)) return false;
    if (!statement.expression) return returns;
    let expression = ts.skipOuterExpressions(statement.expression);
    if (ts.isAwaitExpression(expression)) expression = ts.skipOuterExpressions(expression.expression);
    if (!ts.isCallExpression(expression)) return returns;
    const callee = propertyAccessCallee(expression);
    if (
      !callee ||
      callee.name.text.toLowerCase() !== 'exec' ||
      !isRedisCommand(callee, checker) ||
      !sameExpression(callee.expression, receiver, checker)
    )
      return returns;
    executions.push(expression);
    return true;
  }

  writeStatement.parent.statements.some((statement) => statement.pos >= writeStatement.end && collect(statement));
  return executions;
}

function clearsClientWatch(callee: PropertyAccessExpression, client: Expression, checker: CheckerAdapter): boolean {
  const name = callee.name.text.toLowerCase();
  if (name !== 'unwatch' && name !== 'discard' && name !== 'exec') return false;
  const queue = redisQueue(callee.expression, checker);
  if (queue?.name.text.toLowerCase() === 'pipeline') return false;
  const receiver = queue?.expression ?? callee.expression;
  return sameExpression(receiver, client, checker);
}

const MAX_WATCH_HELPER_SCANS = 256;

interface WatchScan {
  client: Expression;
  checker: CheckerAdapter;
  execution: CallExpression;
  followed: Set<Node>;
  helperClears: Map<Node, boolean>;
  hitCycle: boolean;
  remainingHelperScans: number;
  budgetExceeded: boolean;
  alternatives: readonly CallExpression[];
}

function helperClearsWatch(node: CallExpression, scan: WatchScan): boolean {
  const { checker, followed, helperClears } = scan;
  const helper = localFunction(node, checker);
  if (!helper?.body) return false;
  const cached = helperClears.get(helper);
  if (cached !== undefined) return cached;
  if (followed.has(helper)) {
    scan.hitCycle = true;
    return false;
  }
  if (scan.remainingHelperScans <= 0) {
    scan.budgetExceeded = true;
    return false;
  }
  scan.remainingHelperScans--;
  const prevHitCycle = scan.hitCycle;
  scan.hitCycle = false;
  followed.add(helper);
  const clears = clearsWatch(helper.body, scan);
  followed.delete(helper);
  if (clears) helperClears.set(helper, true);
  else if (!scan.hitCycle) helperClears.set(helper, false);
  scan.hitCycle = prevHitCycle || (scan.hitCycle && !clears);
  return clears;
}

function clearsWatch(node: Node, scan: WatchScan): boolean {
  const { client, checker, execution, followed, alternatives } = scan;
  if (ts.isFunctionLike(node) || (followed.size === 0 && node.pos >= execution.end)) return false;
  if (ts.isIfStatement(node) && node.pos <= execution.pos && execution.end <= node.end) {
    const branch = execution.end <= node.thenStatement.end ? node.thenStatement : node.elseStatement;
    return clearsWatch(node.expression, scan) || (!!branch && clearsWatch(branch, scan));
  }
  // The same write reaches an alternative EXEC only on a separate branch.
  if (ts.isCallExpression(node) && !alternatives.includes(node)) {
    const callee = propertyAccessCallee(node);
    if (callee && isRedisCommand(callee, checker) && clearsClientWatch(callee, client, checker)) return true;
    if (helperClearsWatch(node, scan)) return true;
  }
  return !!ts.forEachChild(node, (child) => clearsWatch(child, scan) || undefined);
}

// A directly awaited WATCH has to cover the read on the same client before MULTI/EXEC.
function watchesKeys(
  read: CallExpression,
  execution: CallExpression,
  client: Expression,
  checker: CheckerAdapter,
  alternatives: readonly CallExpression[],
): boolean | 'unknown' {
  const readStatement = ts.findAncestor(read, ts.isStatement);
  const block = readStatement?.parent;
  if (!readStatement || !block || !ts.isBlock(block)) return false;
  const executionStatement = ts.findAncestor(
    execution,
    (node): node is Statement => node.parent === block && ts.isStatement(node),
  );
  if (!executionStatement) return false;
  let protectedRead = false;
  const scan: WatchScan = {
    client,
    checker,
    execution,
    followed: new Set<Node>(),
    helperClears: new Map<Node, boolean>(),
    hitCycle: false,
    remainingHelperScans: MAX_WATCH_HELPER_SCANS,
    budgetExceeded: false,
    alternatives,
  };
  for (const statement of block.statements) {
    if (protectedRead && clearsWatch(statement, scan)) protectedRead = false;
    if (statement === executionStatement) return protectedRead && scan.budgetExceeded ? 'unknown' : protectedRead;
    if (statement.pos >= readStatement.pos || !ts.isExpressionStatement(statement)) continue;
    const awaited = ts.skipOuterExpressions(statement.expression);
    if (!ts.isAwaitExpression(awaited)) continue;
    const command = ts.skipOuterExpressions(awaited.expression);
    const callee = ts.isCallExpression(command) && propertyAccessCallee(command);
    if (
      callee &&
      ts.isCallExpression(command) &&
      callee.name.text.toLowerCase() === 'watch' &&
      isRedisCommand(callee, checker) &&
      sameExpression(callee.expression, client, checker) &&
      command.arguments.some(
        (key) => sameKeys([key], read.arguments, 1, checker) && hasImmutableWatchProperties(key, checker),
      )
    ) {
      protectedRead = true;
    }
  }
  return false;
}

/** `redis.set(key, Number(await redis.get(key)) + amount)`: the new value is computed from the read. */
function isRedisReadModifyWrite(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = propertyAccessCallee(call);
  const command = callee && REDIS_WRITES.get(callee.name.text.toLowerCase());
  if (!callee || !command || !isRedisCommand(callee, checker)) return false;
  const written = call.arguments[command.keyCount];
  const value = written && computedValue(unwrapStringConversion(computedValue(written, checker)), checker);
  if (!value || !ts.isBinaryExpression(value)) return false;
  const operator = value.operatorToken.kind;
  if (operator !== ts.SyntaxKind.PlusToken && operator !== ts.SyntaxKind.MinusToken) return false;
  const queue = redisQueue(callee.expression, checker);
  const receiver = ts.skipOuterExpressions(callee.expression);
  const client = queue?.expression ?? receiver;
  const execution = queue && !ts.isIdentifier(receiver) ? queuedExecution(call, checker) : undefined;
  const executions =
    queue && ts.isIdentifier(receiver) ? storedExecutions(call, receiver, checker) : execution ? [execution] : [];
  if (queue && executions.length === 0) return false;
  const transaction = queue?.name.text.toLowerCase() === 'multi';
  return [value.left, value.right].some((operand) => {
    // `const current = Number(await redis.get(key))` names the parsed read.
    const parsed = parsedValue(computedValue(operand, checker));
    const read = parsed && (ts.isIdentifier(parsed) ? redisReadOf(parsed, checker) : parsed);
    const readCallee = read && propertyAccessCallee(read);
    return (
      !!read &&
      !!readCallee &&
      readCallee.name.text.toLowerCase() === command.read &&
      isRedisCommand(readCallee, checker) &&
      sameExpression(readCallee.expression, client, checker) &&
      sameKeys(read.arguments, call.arguments, command.keyCount, checker) &&
      !(transaction && executions.every((commit) => watchesKeys(read, commit, client, checker, executions) === true))
    );
  });
}

export { isRedisReadModifyWrite };

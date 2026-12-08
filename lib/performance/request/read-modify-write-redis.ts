// Redis read-modify-write evidence, including transaction execution, WATCH and stable key identity.
import { ts } from '../engine/compiler.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { initializerOf } from '../schema/ts-helpers.js';
import { computedValue, declaredInMatchingPackage, propertyAccessCallee } from './read-modify-write-libraries.js';
import type { CallExpression, Expression, Identifier, Node, PropertyAccessExpression } from 'typescript';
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

// `Number(v)`, `parseInt(v ?? '0', 10)` or `+v`: the variable a numeric conversion parses.
function parsedVariable(expression: Expression): Identifier | undefined {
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
  return ts.isIdentifier(parsed) ? parsed : undefined;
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
  return leftVariables.every(
    (variable, index) => checker.getSymbolAtLocation(variable) === checker.getSymbolAtLocation(rightVariables[index]),
  );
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

function storedExecution(
  write: CallExpression,
  receiver: Expression,
  checker: CheckerAdapter,
): CallExpression | undefined {
  const writeStatement = ts.findAncestor(write, ts.isStatement);
  if (!writeStatement || !ts.isBlock(writeStatement.parent)) return;
  for (const statement of writeStatement.parent.statements) {
    if (statement.pos < writeStatement.end || !ts.isExpressionStatement(statement)) continue;
    let expression = ts.skipOuterExpressions(statement.expression);
    if (ts.isAwaitExpression(expression)) expression = ts.skipOuterExpressions(expression.expression);
    if (!ts.isCallExpression(expression)) continue;
    const callee = propertyAccessCallee(expression);
    if (
      callee &&
      callee.name.text.toLowerCase() === 'exec' &&
      isRedisCommand(callee, checker) &&
      sameExpression(callee.expression, receiver, checker)
    )
      return expression;
  }
}

function clearsClientWatch(callee: PropertyAccessExpression, client: Expression, checker: CheckerAdapter): boolean {
  const name = callee.name.text.toLowerCase();
  if (name !== 'unwatch' && name !== 'discard' && name !== 'exec') return false;
  const queue = redisQueue(callee.expression, checker);
  if (queue?.name.text.toLowerCase() === 'pipeline') return false;
  const receiver = queue?.expression ?? callee.expression;
  return sameExpression(receiver, client, checker);
}

function clearsWatch(
  node: Node,
  client: Expression,
  checker: CheckerAdapter,
  execution: CallExpression,
  followed: Set<Node>,
): boolean {
  if (ts.isFunctionLike(node) || (followed.size === 0 && node.pos >= execution.end)) return false;
  if (node !== execution && ts.isCallExpression(node)) {
    const callee = propertyAccessCallee(node);
    if (callee && isRedisCommand(callee, checker) && clearsClientWatch(callee, client, checker)) return true;
    const helper = localFunction(node, checker);
    if (helper?.body && !followed.has(helper)) {
      followed.add(helper);
      const clears = clearsWatch(helper.body, client, checker, execution, followed);
      followed.delete(helper);
      if (clears) return true;
    }
  }
  return !!ts.forEachChild(node, (child) => clearsWatch(child, client, checker, execution, followed) || undefined);
}

// A directly awaited WATCH has to cover the read on the same client before MULTI/EXEC.
function watchesKeys(
  read: CallExpression,
  execution: CallExpression,
  client: Expression,
  checker: CheckerAdapter,
): boolean {
  const readStatement = ts.findAncestor(read, ts.isStatement);
  const executionStatement = ts.findAncestor(execution, ts.isStatement);
  const block = readStatement?.parent;
  if (!readStatement || !executionStatement || !block || !ts.isBlock(block) || block !== executionStatement.parent)
    return false;
  let protectedRead = false;
  const followed = new Set<Node>();
  for (const statement of block.statements) {
    if (protectedRead && clearsWatch(statement, client, checker, execution, followed)) protectedRead = false;
    if (statement === executionStatement) return protectedRead;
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
      command.arguments.some((key) => sameKeys([key], read.arguments, 1, checker))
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
  const stored = queue && ts.isIdentifier(receiver);
  const execution = stored ? storedExecution(call, receiver, checker) : queuedExecution(call, checker);
  if (stored && !execution) return false;
  const transaction = queue?.name.text.toLowerCase() === 'multi' ? execution : undefined;
  return [value.left, value.right].some((operand) => {
    const variable = parsedVariable(operand);
    const read = variable && redisReadOf(variable, checker);
    const readCallee = read && propertyAccessCallee(read);
    return (
      !!read &&
      !!readCallee &&
      readCallee.name.text.toLowerCase() === command.read &&
      isRedisCommand(readCallee, checker) &&
      sameExpression(readCallee.expression, client, checker) &&
      sameKeys(read.arguments, call.arguments, command.keyCount, checker) &&
      !(transaction && watchesKeys(read, transaction, client, checker))
    );
  });
}

export { isRedisReadModifyWrite };

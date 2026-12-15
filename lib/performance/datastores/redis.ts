import { IOREDIS_PACKAGES, NODE_REDIS_PACKAGES, candidateSymbols, receiverLabel } from './redis-client.js';
import { ts } from '../../shared/analysis/compiler.js';
import { importedClient } from '../models/client-imports.js';
import { findRepeatOwner } from '../collections/repeated.js';
import { isSequentialByDesign } from '../query-loops/sequential-loops.js';
import { isBatchCollection, shouldReportLoopQuery } from '../query-loops/query-loops.js';
import type { CallExpression, Expression, Node, NodeArray, PropertyAccessExpression, Statement } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { declaringPackageFolder } from './package-declarations.js';

type RedisFlavour = 'ioredis' | 'node-redis';

// Batch form per command as [ioredis, node-redis]; null means only a pipeline helps.
const perKeyCommands = new Map<string, readonly string[] | null>([
  ['get', ['mget(keys)', 'mGet(keys)']],
  ['set', ['mset(entries)', 'mSet(entries)']],
  ['hget', ['hmget(key, fields)', 'hmGet(key, fields)']],
  ['hgetall', null],
  ['hset', ['hset(key, fieldValues)', 'hSet(key, fieldValues)']],
  ['del', ['del(...keys)', 'del(keys)']],
  ['exists', ['exists(...keys)', 'exists(keys)']],
  ['incr', null],
  ['expire', null],
  ['sadd', ['sadd(key, ...members)', 'sAdd(key, members)']],
  ['sismember', ['smismember(key, members)', 'smIsMember(key, members)']],
  ['zadd', ['zadd(key, ...scoreMembers)', 'zAdd(key, members)']],
  ['zscore', ['zmscore(key, members)', 'zmScore(key, members)']],
  ['lpush', ['lpush(key, ...values)', 'lPush(key, values)']],
  ['rpush', ['rpush(key, ...values)', 'rPush(key, values)']],
]);

// Their batch form takes many fields or members of one key, so it fits only when every item uses
// the same key.
const singleKeyBatchCommands = new Set(['hget', 'hset', 'sadd', 'sismember', 'zadd', 'zscore', 'lpush', 'rpush']);

function isDeclaredIn(symbol: SymbolAdapter, packages: readonly string[]) {
  return !!symbol?.declarations?.some((declaration) => declaringPackageFolder(declaration, packages) !== undefined);
}

// Returns 'ioredis' or 'node-redis' for a client receiver, undefined for pipelines and other types.
function redisFlavour(receiver: Expression, checker: CheckerAdapter): RedisFlavour | undefined {
  const symbols = candidateSymbols(checker.getTypeAtLocation(receiver));
  if (symbols.some((symbol) => isDeclaredIn(symbol, IOREDIS_PACKAGES))) return 'ioredis';
  if (symbols.some((symbol) => isDeclaredIn(symbol, NODE_REDIS_PACKAGES))) return 'node-redis';
  const imported = importedClient(receiver, checker)?.packageName;
  if (imported && IOREDIS_PACKAGES.includes(imported)) return 'ioredis';
  if (imported && NODE_REDIS_PACKAGES.includes(imported)) return 'node-redis';
}

function queueAdvice(label: string, flavour: RedisFlavour) {
  return flavour === 'ioredis'
    ? `queue the commands on \`${label}.pipeline()\` and \`exec()\` once`
    : `queue the commands on \`${label}.multi()\` and \`execAsPipeline()\` once`;
}

// True when an identifier in `expression` is declared inside the loop or callback, such as the
// item itself or a key built from it.
function readsLoopScope(expression: Node, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(expression)) {
    const declarations = checker.getSymbolAtLocation(expression)?.declarations ?? [];
    return declarations.some(
      (declaration) =>
        declaration.getSourceFile() === owner.getSourceFile() &&
        owner.pos <= declaration.pos &&
        declaration.end <= owner.end,
    );
  }
  return !!ts.forEachChild(expression, (child) => readsLoopScope(child, owner, checker) || undefined);
}

// A per-key command's key may change per item; then only a pipeline sends the calls together.
// MSET takes only key/value pairs, so a SET with options such as EX or NX fits only a pipeline.
function batchFits(call: CallExpression, method: string, owner: RepeatOwner | undefined, checker: CheckerAdapter) {
  if (method.toLowerCase() === 'set') return call.arguments.length === 2;
  if (!singleKeyBatchCommands.has(method.toLowerCase())) return true;
  const [key] = call.arguments;
  return !!key && !!owner && !readsLoopScope(key, owner, checker);
}

function redisMessage(label: string, method: string, flavour: RedisFlavour, batchFitsCall: boolean) {
  const batch = batchFitsCall ? perKeyCommands.get(method.toLowerCase())?.[flavour === 'ioredis' ? 0 : 1] : undefined;
  const queue = queueAdvice(label, flavour);
  const fix = batch
    ? `Batch them with \`${label}.${batch}\`, or ${queue}`
    : `${queue[0].toUpperCase()}${queue.slice(1)}`;
  return `\`${label}.${method}\` runs once per item, one network round trip each. ${fix}. Ignore if each command depends on the previous reply.`;
}

const multiKeyCommands = new Set(['del', 'unlink', 'exists']);
const scanCommands = new Set(['scan', 'sscan', 'hscan', 'zscan']);

// del(...keys) and exists([keys]) already send every key in one command.
function isAlreadyBatched(callee: PropertyAccessExpression, call: CallExpression) {
  if (!multiKeyCommands.has(callee.name.text.toLowerCase())) return false;
  return call.arguments.some(
    (argument: Expression) =>
      ts.isSpreadElement(argument) || ts.isArrayLiteralExpression(ts.skipOuterExpressions(argument)),
  );
}

function isBatchLengthCheck(condition: Expression, name: string) {
  const check = ts.skipOuterExpressions(condition);
  return (
    ts.isBinaryExpression(check) &&
    [
      ts.SyntaxKind.EqualsEqualsEqualsToken,
      ts.SyntaxKind.EqualsEqualsToken,
      ts.SyntaxKind.GreaterThanEqualsToken,
      ts.SyntaxKind.GreaterThanToken,
    ].includes(check.operatorToken.kind) &&
    ts.isPropertyAccessExpression(check.left) &&
    check.left.name.text === 'length' &&
    ts.isIdentifier(check.left.expression) &&
    check.left.expression.text === name
  );
}

function appendsTo(node: Node, name: string): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (
    ts.isCallExpression(node) &&
    ts.isPropertyAccessExpression(node.expression) &&
    node.expression.name.text === 'push' &&
    ts.isIdentifier(node.expression.expression) &&
    node.expression.expression.text === name
  )
    return true;
  return !!ts.forEachChild(node, (child) => appendsTo(child, name) || undefined);
}

// `if (keys.length === BATCH) await del(keys)` in a loop that fills `keys` sends one batch per
// round, the advised pattern for deleting many keys.
function isFlushedBatch(callee: PropertyAccessExpression, call: CallExpression, owner: RepeatOwner | undefined) {
  if (!multiKeyCommands.has(callee.name.text.toLowerCase()) || !owner || ts.isFunctionLike(owner)) return false;
  return call.arguments.some((argument: Expression) => {
    const batch = ts.skipOuterExpressions(argument);
    if (!ts.isIdentifier(batch) || !appendsTo(owner.statement, batch.text)) return false;
    for (let node = call.parent; node && node !== owner; node = node.parent)
      if (ts.isIfStatement(node) && isBatchLengthCheck(node.expression, batch.text)) return true;
    return false;
  });
}

function callsScan(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression))
    if (scanCommands.has(node.expression.name.text.toLowerCase())) return true;
  return !!ts.forEachChild(node, (child) => callsScan(child) || undefined);
}

// Each round of a SCAN cursor drain needs the cursor returned by the previous round.
const scanCursorLoops = new WeakMap<Node, boolean>();

function isScanCursorLoop(owner: RepeatOwner | undefined) {
  if (!owner || ts.isFunctionLike(owner)) return false;
  let result = scanCursorLoops.get(owner.statement);
  if (result === undefined) {
    result = callsScan(owner.statement);
    scanCursorLoops.set(owner.statement, result);
  }
  return result;
}

const counterCommands = new Set(['incr', 'incrby', 'hincrby']);
const expireCommands = new Set(['expire', 'pexpire', 'expireat', 'pexpireat']);

function sourceText(node: Node) {
  const sourceFile = node.getSourceFile();
  return sourceFile.text.slice(node.getStart(sourceFile), node.end);
}

function findExpireInSubtree(
  node: Node,
  minPos: number,
  receiverText: string,
  keyText: string,
): PropertyAccessExpression | undefined {
  if (ts.isFunctionLike(node)) return undefined;
  if (
    node.pos >= minPos &&
    ts.isCallExpression(node) &&
    ts.isPropertyAccessExpression(node.expression) &&
    expireCommands.has(node.expression.name.text.toLowerCase()) &&
    node.arguments[0] &&
    sourceText(ts.skipOuterExpressions(node.expression.expression)) === receiverText &&
    sourceText(ts.skipOuterExpressions(node.arguments[0])) === keyText
  ) {
    return node.expression;
  }
  if (ts.isBlock(node) || ts.isCaseClause(node) || ts.isDefaultClause(node)) {
    // Statements after an unconditional exit never run, so an expiry there is not a real match.
    for (const statement of node.statements) {
      const match = findExpireInSubtree(statement, minPos, receiverText, keyText);
      if (match) return match;
      if (unconditionalExit(statement)) return undefined;
    }
    return undefined;
  }
  let found: PropertyAccessExpression | undefined;
  ts.forEachChild(node, (child) => {
    if (!found) found = findExpireInSubtree(child, minPos, receiverText, keyText);
  });
  return found;
}

function unconditionalExit(statement: Node): boolean {
  if (
    ts.isReturnStatement(statement) ||
    ts.isThrowStatement(statement) ||
    ts.isBreakStatement(statement) ||
    ts.isContinueStatement(statement)
  ) {
    return true;
  }
  if (ts.isBlock(statement)) return statement.statements.some(unconditionalExit);
  if (ts.isIfStatement(statement)) {
    return (
      statement.elseStatement !== undefined &&
      unconditionalExit(statement.thenStatement) &&
      unconditionalExit(statement.elseStatement)
    );
  }
  if (ts.isLabeledStatement(statement)) return unconditionalExit(statement.statement);
  return false;
}

// What follows `statements[startIndex]` in one statement list: the first `expire`-family call, and
// whether a statement always leaves the path before the list ends.
function expireAfterStatement(
  statements: NodeArray<Statement>,
  startIndex: number,
  counterEnd: number,
  receiverText: string,
  keyText: string,
): { match?: PropertyAccessExpression; exited: boolean } {
  if (unconditionalExit(statements[startIndex])) return { exited: true };
  for (let index = startIndex + 1; index < statements.length; index++) {
    const match = findExpireInSubtree(statements[index], counterEnd, receiverText, keyText);
    if (match) return { match, exited: false };
    if (unconditionalExit(statements[index])) return { exited: true };
  }
  return { exited: false };
}

// The first `expire`-family call reachable after `counter` on the same execution path, on the same
// client and key.
function followingExpire(
  counter: CallExpression,
  receiverText: string,
  keyText: string,
): PropertyAccessExpression | undefined {
  for (let child: Node = counter, parent = child.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent)) break;
    if (ts.isBlock(parent) || ts.isSourceFile(parent) || ts.isCaseClause(parent) || ts.isDefaultClause(parent)) {
      const statements = parent.statements;
      const startIndex = statements.findIndex(
        (statement) => statement === child || (statement.pos <= child.pos && child.end <= statement.end),
      );
      if (startIndex < 0) continue;
      const following = expireAfterStatement(statements, startIndex, counter.end, receiverText, keyText);
      if (following.match) return following.match;
      if (following.exited) return undefined;
      continue;
    }
    if (
      ts.isIfStatement(parent) ||
      ts.isConditionalExpression(parent) ||
      ts.isSwitchStatement(parent) ||
      ts.isCaseBlock(parent)
    ) {
      continue;
    }
    let found: PropertyAccessExpression | undefined;
    ts.forEachChild(parent, (sibling) => {
      if (!found && sibling !== child && sibling.pos >= child.end) {
        found = findExpireInSubtree(sibling, counter.end, receiverText, keyText);
      }
    });
    if (found) return found;
  }
  return undefined;
}

function incrThenExpireMessage(label: string, counterMethod: string, expireMethod: string) {
  const counter = `${label}.${counterMethod}`;
  const expire = `${label}.${expireMethod}`;
  const atomic = `${label}.multi().${counterMethod}(key).${expireMethod}(key, ttl, 'NX').exec()`;
  return `\`${counter}\` and the later \`${expire}\` on the same key are two round trips and not atomic: if the process stops or the second command fails in between, the key keeps its count with no TTL and never resets. Send both in one \`${atomic}\` (\`NX\` needs Redis 7 and keeps the TTL of the first increment), or run both in one Lua script. Caveat: the counter value then comes from the \`exec()\` reply.`;
}

function checkIncrThenExpire(node: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (!counterCommands.has(callee.name.text.toLowerCase())) return;
  const [key] = node.arguments;
  if (!key) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  const expire = followingExpire(node, sourceText(receiver), sourceText(ts.skipOuterExpressions(key)));
  if (!expire || !redisFlavour(callee.expression, context.checker)) return;
  context.report(
    callee.name,
    'redis-incr-then-expire',
    incrThenExpireMessage(receiverLabel(callee.expression), callee.name.text, expire.name.text),
  );
}

function checkRedisCall(node: CallExpression, context: PerformanceRuleContext) {
  const callee = node.expression;
  if (!ts.isPropertyAccessExpression(callee)) return;
  checkIncrThenExpire(node, callee, context);
  if (!perKeyCommands.has(callee.name.text.toLowerCase())) return;
  if (!context.isRepeated(node)) return;
  const owner = findRepeatOwner(node, context.checker);
  if (
    isSequentialByDesign(node, owner) ||
    isScanCursorLoop(owner) ||
    isAlreadyBatched(callee, node) ||
    isFlushedBatch(callee, node, owner)
  )
    return;
  const flavour = redisFlavour(callee.expression, context.checker);
  if (!flavour || !owner || !shouldReportLoopQuery(node, context.checker, { owner })) return;
  if (
    flavour !== 'ioredis' &&
    multiKeyCommands.has(callee.name.text.toLowerCase()) &&
    node.arguments.length === 1 &&
    isBatchCollection(node.arguments[0], owner, context.checker)
  )
    return;
  context.report(
    callee.name,
    'redis-command-in-loop',
    redisMessage(
      receiverLabel(callee.expression),
      callee.name.text,
      flavour,
      batchFits(node, callee.name.text, owner, context.checker),
    ),
  );
}

export { checkRedisCall };

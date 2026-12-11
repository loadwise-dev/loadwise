import path from 'node:path';
import { ts } from '../engine/compiler.js';
import { elementBinding, findRepeatOwner, promiseCombinatorOf } from '../collections/repeated.js';
import {
  familyEntry,
  isProjectFunction,
  isSourcePayloadFindByID,
  operationFamily,
  serviceSignatureDeclaration,
  signatureDeclaration,
} from './service-call-resolution.js';
import {
  hasLiteralDomain,
  isConstantCollection,
  isConstantObject,
  iteratedCollection,
  passesCollection,
} from './service-loop-collections.js';
import { isMemoised, shouldReportLoopQuery } from './query-loops.js';
import { consumesLazyQuery, outsideWrappers } from './query-results.js';
import { transactionLoopTarget } from '../orm/typeorm-transaction-loops.js';
import { wrappedQueueAdd } from './queue-loops.js';
import { isThrowOnMissValidation } from './throw-on-miss-loops.js';
import { provenSourcePrismaRead, provenSourceSequelizeScopeRead } from './service-loop-source.js';
import { provenSourceMongoOperation } from './service-loop-mongo.js';
import { functionSummaries } from '../../shared/analysis/function-summaries.js';
import { effectiveProperty, isUnshadowedGlobal, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import {
  isSequentialByDesign,
  passesTransactionClient,
  sortedBeforeLoop,
  stopsOnLostLease,
} from './sequential-loops.js';
import { isGeneratedPrismaFile } from '../orm/prisma.js';
import { packageOf, resolvedSymbol } from '../schema/ts-helpers.js';
import { relativeToWorkingDirectory } from '../../shared/system/posix-path.js';
import { declaredMikroOrmOwner, declaredTypeormOwner } from '../orm/orm-owners.js';
import { stableModelBinding } from '../models/index.js';
import {
  executingTagPackages,
  mikroOrmOperations,
  prismaRawTags,
  transactionMethods,
  typeormOperations,
} from './service-loop-operations.js';
import type {
  CallExpression,
  Expression,
  Node,
  PropertyAccessExpression,
  SourceFile,
  TaggedTemplateExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';
import type { EffectSite, FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { RepeatOwner } from '../types/repeat-owner.js';

/**
 * A database, cache or queue call: the client family, the label shown to the reader, and where it
 * is.
 */
interface Operation extends EffectSite {
  family: string;
  label: string;
}

/**
 * An operation, with the project functions between the callee and it when it was reached through
 * them.
 */
type LoopOperation = Operation & { via?: readonly string[] };

/** What a function body does by itself: its operations, and the project functions it calls. */
interface BodySummary {
  operations: Operation[];
  scopedReads: Operation[];
  callees: FunctionWithBody[];
}

/**
 * The operations a loop's call reaches, and whether every project function that does work was
 * followed.
 */
interface ReachedOperations {
  operations: LoopOperation[];
  complete: boolean;
}

/** A tagged template that sends a statement when awaited. */
interface TaggedQuery {
  family: string;
  label: string;
  at: Node;
}

const RULE_ID = 'service-query-in-loop';
const DEEP_REASON =
  'The database work is reached through project functions deeper than the callee or the short wrapper it calls, which can be incidental bookkeeping or work that runs only on some paths. Review the listed operations before batching.';
// The message names a few operations; the rest are summarized by the count.
const MAX_LISTED_OPERATIONS = 4;
const MAX_LABEL_LENGTH = 60;
// Wrappers up to this many statements are followed into the project functions they call.
const MAX_WRAPPER_STATEMENTS = 5;

// Builders of these families run only when the finished chain is awaited.
const lazyBuilderFamilies = new Set(['knex', 'objection']);

// Callbacks handed to these wrappers run only on a cache miss.
const cacheWrapperName =
  /^(?:(?:get|fetch|load|read)Or(?:Set|Fetch|Load|Compute|Cache)|remember|memoi[sz]e|cached|withCache)/i;

// Per callee declaration: { operations, callees }, computed once per program.
const bodySummaries = new WeakMap<FunctionWithBody, BodySummary>();

function receiverLabel(receiver: Expression): string {
  let current = ts.skipOuterExpressions(receiver);
  // Walk a builder chain back to the object it started from.
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression))
    current = ts.skipOuterExpressions(current.expression.expression);
  if (ts.isIdentifier(current)) return current.text;
  if (ts.isPropertyAccessExpression(current)) return current.name.text;
  return 'db';
}

// Callbacks passed to a call run as part of it; functions only returned or stored run later, if
// ever. A loader handed to a cache wrapper runs only on a miss.
function runsWithBody(node: Node): boolean {
  if (!ts.isArrowFunction(node) && !ts.isFunctionExpression(node)) return false;
  let expression: Node = node;
  while (ts.isParenthesizedExpression(expression.parent)) expression = expression.parent;
  return (
    ts.isCallExpression(expression.parent) &&
    expression.parent.arguments.some((argument) => argument === expression) &&
    !isCacheWrapper(expression.parent)
  );
}

function isCacheWrapper(call: CallExpression): boolean {
  const callee = call.expression;
  if (ts.isIdentifier(callee)) return cacheWrapperName.test(callee.text);
  return (
    ts.isPropertyAccessExpression(callee) &&
    (cacheWrapperName.test(callee.name.text) ||
      // cache-manager style `cache.wrap(key, load)`.
      (callee.name.text === 'wrap' && /cache/i.test(receiverLabel(callee.expression))))
  );
}

function transactionFamily(target: Node): string | undefined {
  const owningPackage = packageOf(target);
  if (
    owningPackage === '@prisma/client' ||
    owningPackage === '.prisma' ||
    isGeneratedPrismaFile(target.getSourceFile())
  )
    return 'prisma';
  return owningPackage ? familyEntry(owningPackage)?.family : undefined;
}

// `tx.$executeRaw` and `sql` tagged templates of an executing client are queries written as
// templates.
function taggedQuery(node: TaggedTemplateExpression, checker: CheckerAdapter): TaggedQuery | undefined {
  const tag = node.tag;
  if (ts.isPropertyAccessExpression(tag) && prismaRawTags.has(tag.name.text)) {
    const declaration = checker.getSymbolAtLocation(tag.name)?.declarations?.[0];
    if (declaration && operationFamily(tag.name.text, declaration) === 'prisma')
      return { family: 'prisma', label: `${receiverLabel(tag.expression)}.${tag.name.text}`, at: tag.name };
    return;
  }
  if (!ts.isIdentifier(tag) && !ts.isPropertyAccessExpression(tag)) return;
  const declarations = checker.getTypeAtLocation(tag).getSymbol()?.declarations ?? [];
  if (declarations.some((declaration) => executingTagPackages.has(packageOf(declaration) ?? '')))
    return { family: 'pg', label: ts.isIdentifier(tag) ? tag.text : tag.name.text, at: tag };
}

function operationAt(file: SourceFile, node: Node, family: string, label: string): Operation {
  const { line, character } = file.getLineAndCharacterOfPosition(node.getStart(file));
  return { family, label, file: file.fileName, line: line + 1, column: character + 1 };
}

// The client family of a call that resolves to a declaration outside the project.
function resolvedTargetFamily(
  method: string,
  target: Node,
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): string | undefined {
  const family = operationFamily(method, target);
  if (family) return family;
  // A property typed by a function alias, such as Payload's `findOne: FindOne`, resolves to the
  // alias; the property itself names the owning type. Methods already resolve to themselves.
  if (!ts.isMethodSignature(target) && !ts.isMethodDeclaration(target)) {
    const member = checker.getSymbolAtLocation(access.name)?.declarations?.[0];
    const memberFamily = member && member !== target ? operationFamily(method, member) : undefined;
    if (memberFamily) return memberFamily;
  }
  // A source-only MikroORM stub can declare the method without naming a recognized package.
  if (mikroOrmOperations.has(method) && declaredMikroOrmOwner(access.expression, checker)) return 'mikro-orm';
}

interface MemberCallSite {
  readonly summary: BodySummary;
  readonly file: SourceFile;
  readonly node: CallExpression;
  readonly access: PropertyAccessExpression;
  readonly chained: Set<Node>;
  readonly checker: CheckerAdapter;
}

function summarizeMemberCall({ summary, file, node, access, chained, checker }: MemberCallSite): void {
  const method = access.name.text;
  const operationLabel = `${receiverLabel(access.expression)}.${method}`;
  const target = serviceSignatureDeclaration(node, checker);
  const family = target && transactionMethods.has(method) && !isProjectFunction(target) && transactionFamily(target);
  // BEGIN and COMMIT add a round trip around the work inside the callback, which is counted
  // too.
  if (family) summary.operations.push(operationAt(file, access.name, family, operationLabel));
  if (target && isProjectFunction(target)) {
    summary.callees.push(target);
    return;
  }
  if (target) {
    const targetFamily = chained.has(node) ? undefined : resolvedTargetFamily(method, target, access, checker);
    if (!targetFamily || (lazyBuilderFamilies.has(targetFamily) && !runsBuilder(node, checker))) return;
    markInnerQueryCalls(access, chained);
    summary.operations.push(operationAt(file, access.name, targetFamily, operationLabel));
    return;
  }
  if (chained.has(node)) return;
  const sourceFamily = provenSourcePrismaRead(node, access, checker)
    ? 'prisma'
    : typeormOperations.has(method) && declaredTypeormOwner(access.expression, checker)
      ? 'typeorm'
      : mikroOrmOperations.has(method) && declaredMikroOrmOwner(access.expression, checker)
        ? 'mikro-orm'
        : provenSourceMongoOperation(access, checker)
          ? 'mongodb'
          : undefined;
  if (!sourceFamily) {
    if (provenSourceSequelizeScopeRead(node, access, checker))
      summary.scopedReads.push(operationAt(file, access.name, 'sequelize', operationLabel));
    return;
  }
  markInnerQueryCalls(access, chained);
  summary.operations.push(operationAt(file, access.name, sourceFamily, operationLabel));
}

// A Knex or Objection step that another call continues, such as `where()` before `toSQL()`, only
// builds the statement; the step that ends the chain decides whether it runs.
function continuesChain(node: CallExpression): boolean {
  let expression: Node = node;
  while (ts.isParenthesizedExpression(expression.parent)) expression = expression.parent;
  return ts.isPropertyAccessExpression(expression.parent) && expression.parent.expression === expression;
}

// The step that ends a Knex or Objection chain sends the statement only when it is awaited or
// otherwise consumed, or returned for the caller to await.
function runsBuilder(node: CallExpression, checker: CheckerAdapter): boolean {
  if (continuesChain(node)) return false;
  const parent = outsideWrappers(node).parent;
  return (
    consumesLazyQuery(node, checker) ||
    ts.isReturnStatement(parent) ||
    (ts.isArrowFunction(parent) && parent.body === outsideWrappers(node))
  );
}

function summarize(declaration: FunctionWithBody, checker: CheckerAdapter): BodySummary {
  const cached = bodySummaries.get(declaration);
  if (cached) return cached;
  const summary: BodySummary = { operations: [], scopedReads: [], callees: [] };
  bodySummaries.set(declaration, summary);
  const file = declaration.getSourceFile();
  // Inner steps of a chain that already ends in a counted operation, such as update() before
  // execute().
  const chained = new Set<Node>();
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node) && node !== declaration && !runsWithBody(node)) return;
    // Work in a catch block runs on failures only, not once per item.
    if (ts.isClassLike(node) || ts.isCatchClause(node)) return;
    if (ts.isTaggedTemplateExpression(node)) {
      const query = taggedQuery(node, checker);
      if (query) summary.operations.push(operationAt(file, query.at, query.family, query.label));
    }
    if (ts.isCallExpression(node)) {
      // A memoised load runs once per distinct key, not once per call.
      if (isMemoised(node, checker)) return;
      const access = ts.isPropertyAccessExpression(node.expression) ? node.expression : undefined;
      if (access) {
        summarizeMemberCall({ summary, file, node, access, chained, checker });
      } else if (ts.isIdentifier(node.expression)) {
        const local = serviceSignatureDeclaration(node, checker);
        if (isProjectFunction(local)) summary.callees.push(local);
      }
    }
    ts.forEachChild(node, visit);
  })(declaration.body);
  return summary;
}

function markInnerQueryCalls(access: PropertyAccessExpression, chained: Set<Node>): void {
  for (let step = access.expression; ts.isCallExpression(step);) {
    chained.add(step);
    if (!ts.isPropertyAccessExpression(step.expression)) break;
    step = step.expression.expression;
  }
}

function doesWork(declaration: FunctionWithBody, checker: CheckerAdapter): boolean {
  const summary = summarize(declaration, checker);
  return summary.operations.length > 0 || summary.scopedReads.length > 0 || summary.callees.length > 0;
}

// The callee's own operations, plus those of the project functions a short wrapper calls (two
// levels). In a longer function a nested call is usually incidental bookkeeping, such as an audit
// row.
// `complete` is false when a project function that was not followed may add more operations.
function isDirectCallOnDeclaringClass(
  call: CallExpression,
  callee: FunctionWithBody,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isMethodDeclaration(callee) || !ts.isClassDeclaration(callee.parent)) return false;
  if (!ts.isPropertyAccessExpression(call.expression)) return false;
  const receiver = ts.skipOuterExpressions(call.expression.expression);
  return (
    ts.isIdentifier(receiver) &&
    resolvedSymbol(receiver, checker)?.valueDeclaration === callee.parent &&
    stableModelBinding(receiver, checker)
  );
}

function calleeOperations(call: CallExpression, callee: FunctionWithBody, checker: CheckerAdapter): ReachedOperations {
  const summary = summarize(callee, checker);
  const operations: LoopOperation[] = [...summary.operations];
  let complete = true;
  if (summary.scopedReads.length) {
    if (isDirectCallOnDeclaringClass(call, callee, checker)) operations.push(...summary.scopedReads);
    else complete = false;
  }
  const statements = ts.isBlock(callee.body) ? callee.body.statements.length : 1;
  const followed = statements <= MAX_WRAPPER_STATEMENTS;
  for (const nested of new Set(summary.callees)) {
    if (nested === callee) continue;
    if (!followed) {
      if (doesWork(nested, checker)) complete = false;
      continue;
    }
    const inner = summarize(nested, checker);
    operations.push(...inner.operations);
    // Nested summaries do not retain the receiver needed to prove a source-only scoped read.
    if (inner.scopedReads.length || inner.callees.some((deeper) => deeper !== nested && doesWork(deeper, checker)))
      complete = false;
  }
  // One entry per distinct operation keeps branches that run the same query from inflating the
  // count.
  const seen = new Set<string>();
  return {
    operations: operations.filter((operation) => !seen.has(operation.label) && seen.add(operation.label)),
    complete,
  };
}

// Database, Redis and queue calls the shared summaries reach from `callee` through project
// functions, to the depth the summaries follow; HTTP calls belong to http-call-without-timeout.
function summarizedOperations(
  call: CallExpression,
  checker: CheckerAdapter,
  program: ProgramAdapter,
): ReachedOperations {
  const summary = functionSummaries(program).summaryOfCall(call);
  if (!summary) return { operations: [], complete: true };
  const operations = summary.queries.filter((query) => query.kind !== 'http');
  // One entry per distinct operation keeps branches that run the same query from inflating the
  // count.
  const seen = new Set<string>();
  return {
    operations: operations.filter((operation) => !seen.has(operation.label) && seen.add(operation.label)),
    complete: summary.complete,
  };
}

function contains(outer: Node, inner: Node): boolean {
  return outer.getSourceFile() === inner.getSourceFile() && outer.pos <= inner.pos && inner.end <= outer.end;
}

// The project functions between the callee and the first listed operation, outermost first.
function operationPath(operations: readonly LoopOperation[]): string | undefined {
  const [first] = operations;
  return first.via?.length ? first.via.map((name) => `\`${name}\``).join(' -> ') : undefined;
}

function calleeLabel(call: CallExpression): string {
  const text = call.expression.getText().replaceAll(/\s+/g, '');
  const name = ts.isPropertyAccessExpression(call.expression) ? call.expression.name.text : text;
  return text.length <= MAX_LABEL_LENGTH ? text : name;
}

const batchReads: Readonly<Record<string, string>> = {
  prisma: 'one `{ in: ids }` read',
  typeorm: 'one `In(ids)` read',
  sequelize: 'one `[Op.in]: ids` read',
  mongoose: 'one `$in` read',
  drizzle: 'one `inArray()` read',
  'mikro-orm': 'one `{ id: ids }` read',
  payload: 'one `find` with `where: { id: { in: ids } }`',
  pg: 'one `= ANY($1)` read',
  knex: 'one `whereIn(column, ids)` read',
  kysely: "one `where('id', 'in', ids)` read",
  objection: 'one `findByIds(ids)` read',
  mysql2: 'one `WHERE id IN (?)` read',
  mongodb: 'one `$in` read',
};
// The site fixes read the client family from these markers, so a write-only loop names its key
// shape too.
const batchWrites: Readonly<Record<string, string>> = {
  prisma: 'one bulk write over `{ in: ids }`',
  typeorm: 'one bulk write over `In(ids)`',
};
const cacheFamilies = new Set(['redis', 'queue']);

// The verb a client method starts with tells reads from writes. Generic entry points such as
// `query`, `execute` and `$transaction` can do either, so they stay unclassified.
const readMethod = /^(?:find|get|fetch|load|read|select|list|search|lookup|retrieve|count|exists|aggregate)/i;
const writeMethod =
  /^(?:create|insert|update|upsert|delete|destroy|remove|save|set|add|put|patch|increment|decrement)/i;
const NEUTRAL_ADVICE = 'one batched query';

function accessOf(operation: LoopOperation): 'read' | 'write' | undefined {
  const method = operation.label.split('.').pop() ?? '';
  if (readMethod.test(method)) return 'read';
  if (writeMethod.test(method)) return 'write';
}

// Suggests the batch that matches what the loop does: a batch read when it only reads, a bulk
// write when it only writes, both when it does both, and a neutral query when the methods do not
// say.
function databaseAdvice(operations: readonly LoopOperation[]): string[] {
  if (!operations.length) return [];
  const accesses = new Set(operations.map(accessOf));
  const families = [...new Set(operations.map((operation) => operation.family))];
  const readAdvice = families.map((family) => batchReads[family]).find(Boolean) ?? 'one set-based read';
  const writeAdvice = families.map((family) => batchWrites[family]).find(Boolean) ?? 'one bulk write';
  if (accesses.has(undefined)) return [NEUTRAL_ADVICE];
  if (accesses.has('read') && accesses.has('write')) return [readAdvice, writeAdvice];
  return accesses.has('read') ? [readAdvice] : [writeAdvice];
}

function batchAdvice(operations: readonly LoopOperation[]): string {
  const families = new Set(operations.map((operation) => operation.family));
  const parts = databaseAdvice(operations.filter((operation) => !cacheFamilies.has(operation.family)));
  if (families.has('redis')) parts.push('one Redis pipeline or multi-key command');
  if (families.has('queue')) parts.push('one `addBulk()`');
  return parts.join(', ');
}

function operationNoun(families: ReadonlySet<string>, count: number): string {
  const plural = count === 1 ? '' : 's';
  if ([...families].every((family) => cacheFamilies.has(family))) return `Redis command${plural}`;
  if ([...families].some((family) => cacheFamilies.has(family))) return `database and Redis call${plural}`;
  return `database call${plural}`;
}

function describe(operations: readonly LoopOperation[]): string {
  const groups = new Map<string, LoopOperation[]>();
  for (const operation of operations.slice(0, MAX_LISTED_OPERATIONS)) {
    const group = groups.get(operation.file) ?? [];
    group.push(operation);
    groups.set(operation.file, group);
  }
  const parts = [...groups].map(([file, group]) => {
    group.sort((left, right) => left.line - right.line);
    return `${group.map((operation) => operation.label).join(', ')} in ${path.basename(file)}:${group[0].line}`;
  });
  const unlisted = operations.length - MAX_LISTED_OPERATIONS;
  return parts.join('; ') + (unlisted > 0 ? ` and ${unlisted} more` : '');
}

function insideCatch(node: Node, owner: Node): boolean {
  for (let current = node.parent; current && current !== owner; current = current.parent)
    if (ts.isCatchClause(current)) return true;
  return false;
}

// A callee that commits or locks in its own transaction step, called one item at a time on purpose:
// - ids sorted before the loop and the caller's transaction client passed in, so every caller takes
// the
//   row locks in the same order and concurrent writers cannot deadlock;
// - a leased job that stops between items, so each finished item stays committed for the next run.
// Test, seed and tooling sources get their context from review-context, like the other per-item
// query rules.
function perItemTransactionReason(
  node: CallExpression,
  owner: RepeatOwner,
  operations: readonly LoopOperation[],
  checker: CheckerAdapter,
): string | undefined {
  if (!operations.some((operation) => transactionMethods.has(operation.label.split('.').pop() ?? ''))) return;
  if (sortedBeforeLoop(owner, checker) && passesTransactionClient(node, checker))
    return 'The loop walks ids sorted just before it and hands each call the transaction client, and the callee runs its own transaction step that locks rows, so the fixed order keeps concurrent writers from deadlocking. A batch version must lock every row in the same order in one statement (for example `SELECT ... ORDER BY id FOR UPDATE`). Review if the list can grow large.';
  if (stopsOnLostLease(owner, checker))
    return 'The job stops between items once its lease is lost, and each call commits in its own transaction, so finished items stay done and the next run resumes the rest. A batch version must keep those commit points. Review if the list can grow large.';
}

// `a ?? []` and `a || []` walk `a`; the fallback only keeps the loop valid.
function withoutFallback(expression: Expression): Expression {
  const value = ts.skipOuterExpressions(expression);
  const isFallback =
    ts.isBinaryExpression(value) &&
    (value.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      value.operatorToken.kind === ts.SyntaxKind.BarBarToken);
  return isFallback ? withoutFallback(value.left) : value;
}

function chainRoot(expression: Expression): Expression {
  let current = ts.skipOuterExpressions(expression);
  while (
    ts.isPropertyAccessExpression(current) ||
    ts.isElementAccessExpression(current) ||
    ts.isNonNullExpression(current)
  )
    current = ts.skipOuterExpressions(current.expression);
  return current;
}

// `this.dependency.stores`: the first property read from `this` is a constructor-injected
// dependency.
function isInjectedDependencyMember(collection: Expression, checker: CheckerAdapter): boolean {
  let current = withoutFallback(collection);
  let field: PropertyAccessExpression | undefined;
  while (ts.isPropertyAccessExpression(current)) {
    field = current;
    current = ts.skipOuterExpressions(current.expression);
  }
  if (!field || current.kind !== ts.SyntaxKind.ThisKeyword) return false;
  const declaration = resolvedSymbol(field.name, checker)?.valueDeclaration;
  return !!declaration && ts.isParameter(declaration) && ts.isConstructorDeclaration(declaration.parent);
}

// Walking the handful of clients or stores a service was constructed with and calling each one is
// not a per-record loop: the number of iterations is fixed by how the application is wired, not by
// the data.
function callsInjectedInstance(node: CallExpression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  const collection = iteratedCollection(owner);
  const element = elementBinding(owner);
  const callee = node.expression;
  if (!collection || !element || !ts.isIdentifier(element) || !ts.isPropertyAccessExpression(callee)) return false;
  const receiver = chainRoot(callee.expression);
  return ts.isIdentifier(receiver) && receiver.text === element.text && isInjectedDependencyMember(collection, checker);
}

function shouldSkipLoop(node: CallExpression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  const collection = iteratedCollection(owner);
  return (
    callsInjectedInstance(node, owner, checker) ||
    isConstantCollection(collection, checker) ||
    (ts.isForInStatement(owner) && collection !== undefined && isConstantObject(collection, checker)) ||
    hasLiteralDomain(owner, checker) ||
    isSequentialByDesign(node, owner) ||
    !shouldReportLoopQuery(node, checker, { owner })
  );
}

interface LoopCall {
  readonly owner: RepeatOwner;
  readonly declaration: FunctionWithBody;
}

function loopCallOf(node: CallExpression, checker: CheckerAdapter): LoopCall | undefined {
  const callee = node.expression;
  if (!ts.isPropertyAccessExpression(callee) && !ts.isIdentifier(callee)) return;
  const owner = findRepeatOwner(node, checker);
  // Syntax first: on the native engine every checker request is a synchronous round trip.
  if (!owner || !iteratedCollection(owner) || insideCatch(node, owner)) return;
  const declaration = serviceSignatureDeclaration(node, checker);
  if (!isProjectFunction(declaration) || contains(declaration, node)) return;
  return { owner, declaration };
}

interface ReachedViaCall extends ReachedOperations {
  readonly deep: ReachedOperations | undefined;
}

function reachedOperations(
  node: CallExpression,
  declaration: FunctionWithBody,
  context: PerformanceRuleContext,
): ReachedViaCall {
  // The callee summary is cached per declaration, and most project callees do no database work, so
  // it rules out a call before the per-call loop and argument checks.
  const shallow = calleeOperations(node, declaration, context.checker);
  // Without operations of its own or in a short wrapper, the callee may still reach one several
  // hops down.
  const deep = shallow.operations.length ? undefined : summarizedOperations(node, context.checker, context.program);
  const { operations, complete } = deep ?? shallow;
  return { operations, complete, deep };
}

function isReportedElsewhere(
  node: CallExpression,
  loopCall: LoopCall,
  operations: readonly LoopOperation[],
  context: PerformanceRuleContext,
): boolean {
  const { checker } = context;
  const { owner, declaration } = loopCall;
  if (shouldSkipLoop(node, owner, checker) || passesCollection(node, declaration, owner, checker)) return true;
  if (isThrowOnMissValidation(node, owner, declaration, checker)) return true;
  // typeorm-transaction-in-loop already reports a per-item call to a transaction wrapper.
  if (transactionLoopTarget(node, checker)) return true;
  // queue-add-in-loop already reports a per-item call to a wrapper that only enqueues.
  return operations.every((operation) => operation.family === 'queue') && wrappedQueueAdd(node, context) !== undefined;
}

// Operations on separate branches are listed together, so a complete count is an upper bound.
// Deeper project calls are not followed, so an incomplete count is a lower bound.
function roundTrips(count: number, complete: boolean): { amount: string; trips: string } {
  const amount = complete ? (count === 1 ? 'a' : `up to ${count}`) : `at least ${count === 1 ? 'one' : count}`;
  return { amount, trips: `${amount} round ${count === 1 ? 'trip' : 'trips'}` };
}

// Calls started together overlap in time, but each still costs its own round trips and a pooled
// connection.
function perItemCost(owner: RepeatOwner, trips: string): string {
  const combinator = promiseCombinatorOf(owner);
  return combinator
    ? `and \`Promise.${combinator}\` starts every item at once, so the waits overlap but each item still costs ${trips} and a pooled connection, and the load grows with the list`
    : `so the loop pays ${trips} for every item it handles`;
}

function payloadSuppliesNoRow(node: CallExpression, checker: CheckerAdapter): boolean {
  const options = unwrapExpression(node.arguments[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  if (
    options.properties.some(
      (property) =>
        ts.isSpreadAssignment(property) ||
        (ts.isPropertyAssignment(property) &&
          (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
          property.name.text === '__proto__'),
    )
  )
    return false;
  const data = effectiveProperty(options, 'data', { guardSpreadGetters: true });
  if (data === undefined) return true;
  if (data === 'unknown' || !ts.isPropertyAssignment(data)) return false;
  const value = unwrapExpression(data.initializer);
  return !!value && isUnshadowedGlobal(value, 'undefined', checker);
}

// Only follow direct returns and a fallback on the untouched, omitted `data` binding. A
// transitive summary alone cannot exclude a guard that returns before the database call.
function reachesPayloadLookup(declaration: FunctionWithBody, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > 3) return false;
  const body = declaration.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  let result = unwrapExpression(
    ts.isBlock(body) ? (statement && ts.isReturnStatement(statement) ? statement.expression : undefined) : body,
  );
  if (
    depth === 0 &&
    result &&
    ts.isBinaryExpression(result) &&
    result.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken
  ) {
    const data = checker.getSymbolAtLocation(result.left)?.valueDeclaration;
    if (
      !data ||
      !ts.isBindingElement(data) ||
      data.initializer ||
      data.dotDotDotToken ||
      !ts.isIdentifier(data.propertyName ?? data.name) ||
      (data.propertyName ?? data.name).getText() !== 'data' ||
      !ts.isObjectBindingPattern(data.parent) ||
      data.parent.parent !== declaration.parameters[0]
    )
      return false;
    result = unwrapExpression(result.right);
  }
  if (result && ts.isAwaitExpression(result)) result = unwrapExpression(result.expression);
  if (!result || !ts.isCallExpression(result) || result.questionDotToken) return false;
  if (ts.isPropertyAccessExpression(result.expression) && result.expression.questionDotToken) return false;
  const target = serviceSignatureDeclaration(result, checker);
  if (!target) return false;
  if (isProjectFunction(target)) return reachesPayloadLookup(target, checker, depth + 1);
  return (
    ts.isPropertyAccessExpression(result.expression) &&
    result.expression.name.text === 'findOne' &&
    operationFamily('findOne', target) !== undefined
  );
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  const { checker } = context;
  const callee = node.expression;
  const loopCall = loopCallOf(node, checker);
  if (!loopCall) return;
  const { operations, complete, deep } = reachedOperations(node, loopCall.declaration, context);
  if (!operations.length) return;
  if (isReportedElsewhere(node, loopCall, operations, context)) return;
  const label = calleeLabel(node);
  const count = operations.length;
  const families = new Set(operations.map((operation) => operation.family));
  const { amount, trips } = roundTrips(count, complete);
  const reachedVia = deep && operationPath(operations);
  const cost = perItemCost(loopCall.owner, trips);
  const payloadLookup = deep && isSourcePayloadFindByID(loopCall.declaration);
  const conditionalPayloadLookup =
    payloadLookup &&
    !(count === 1 && payloadSuppliesNoRow(node, checker) && reachesPayloadLookup(loopCall.declaration, checker));
  const witnesses = `${describe(operations)}${reachedVia ? `, reached through ${reachedVia}` : ''}`;
  const report = conditionalPayloadLookup
    ? `\`${label}()\` can run database calls while processing an item (${witnesses}). Review which inputs reach the database before batching, and keep per-item validation, error handling, ordering and transaction needs.`
    : `\`${label}()\` makes ${amount} ${operationNoun(families, count)} per item (${witnesses}), ${cost}. Add a batch variant that takes all ids (${batchAdvice(operations)}) and call it once outside the loop. Keep per-item validation, error isolation, ordering and transaction needs.`;
  context.report(
    ts.isPropertyAccessExpression(callee) ? callee.name : callee,
    RULE_ID,
    report,
    perItemTransactionReason(node, loopCall.owner, operations, checker) ??
      (deep && (!payloadLookup || conditionalPayloadLookup) ? DEEP_REASON : undefined),
    {
      related: operations.slice(0, MAX_LISTED_OPERATIONS).map((operation) => ({
        file: relativeToWorkingDirectory(operation.file),
        line: operation.line,
        column: operation.column,
        message: conditionalPayloadLookup
          ? `\`${operation.label}\` can run here when the loop calls \`${label}()\`.`
          : `\`${operation.label}\` runs here once per item of the loop that calls \`${label}()\`.`,
      })),
    },
  );
}

export { check, operationFamily, runsWithBody, signatureDeclaration, summarize };

import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../../security/bindings.js';
import { hasPromiseType } from '../async/awaits.js';
import { mayWriteLimit } from './http-options-writes.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import { effectiveProperty, isUnshadowedGlobal, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { smallLiteralLimit } from '../collections/collection-bindings.js';
import { isRequestPayload } from '../analysis/request-sources.js';
import { constSource, containsMatchingNode, identifiersByName, isGlobalMethodCall, valueSymbol } from './phase5-ast.js';
import type { CallExpression, CatchClause, Expression, Identifier, Node, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function mappingCallback(input: Expression) {
  if (
    !ts.isCallExpression(input) ||
    !ts.isPropertyAccessExpression(input.expression) ||
    input.expression.name.text !== 'map'
  )
    return;
  const mapper = unwrapExpression(input.arguments[0]);
  if (mapper && (ts.isArrowFunction(mapper) || ts.isFunctionExpression(mapper))) return mapper;
}

function mappedTask(input: Expression, checker: CheckerAdapter): CallExpression | undefined {
  const mapper = mappingCallback(input);
  if (!mapper) return;
  let result: Expression | undefined;
  if (ts.isBlock(mapper.body)) {
    const setup = mapper.body.statements.slice(0, -1);
    if (
      !setup.every(
        (statement) =>
          ts.isVariableStatement(statement) &&
          !containsMatchingNode(
            statement,
            (node) => ts.isCallExpression(node) && hasPromiseType(checker.getTypeAtLocation(node), checker),
          ),
      )
    )
      return;
    const last = mapper.body.statements.at(-1);
    if (last && ts.isReturnStatement(last)) result = last.expression;
  } else result = mapper.body;
  let task = unwrapExpression(result);
  if (task && ts.isAwaitExpression(task)) task = unwrapExpression(task.expression);
  return task && ts.isCallExpression(task) ? task : undefined;
}

// A queue with default options has no concurrency cap. Keep recognizing configurable limits
// when their values are supplied by the project, but exclude statically unlimited settings.
function hasConcurrencySetting(argument: Expression | undefined, key: string, checker: CheckerAdapter): boolean {
  let setting = unwrapExpression(argument);
  if (!setting) return false;
  const seen = new Set<Expression>();
  function resolveAlias(value: Expression): Expression {
    while (ts.isIdentifier(value) && !seen.has(value)) {
      seen.add(value);
      const source = constSource(value, checker);
      if (!source) break;
      if (ts.isObjectLiteralExpression(source) && mayWriteLimit(source, value, [key], [key], checker)) break;
      value = source;
    }
    return value;
  }
  setting = resolveAlias(setting);
  if (ts.isObjectLiteralExpression(setting)) {
    const property = effectiveProperty(setting, key);
    if (!property) return false;
    if (property === 'unknown') return true;
    if (ts.isShorthandPropertyAssignment(property)) setting = resolveAlias(property.name);
    else if (ts.isPropertyAssignment(property)) setting = resolveAlias(unwrapExpression(property.initializer));
    else if (ts.isGetAccessorDeclaration(property) && property.body?.statements.length === 1) {
      const [statement] = property.body.statements;
      if (!ts.isReturnStatement(statement) || !statement.expression) return false;
      setting = resolveAlias(unwrapExpression(statement.expression));
    } else return false;
  }
  return (
    !isUnshadowedGlobal(setting, 'Infinity', checker) &&
    !isUnshadowedGlobal(setting, 'undefined', checker) &&
    setting.kind !== ts.SyntaxKind.NullKeyword &&
    !ts.isVoidExpression(setting)
  );
}

function schedulesLimitedWork(task: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(task.expression);
  const member = ts.isPropertyAccessExpression(callee) ? callee : undefined;
  const receiver = member ? unwrapExpression(member.expression) : callee;
  if (!ts.isIdentifier(receiver)) return false;
  // A new limiter for every map callback cannot bound work across items.
  const mapper = mappingCallback(input);
  const declaration = valueSymbol(receiver, checker)?.valueDeclaration;
  if (
    !mapper ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    ts.findAncestor(declaration, (node) => node === mapper)
  )
    return false;
  const origin = constSource(receiver, checker);
  if (!origin || (!ts.isCallExpression(origin) && !ts.isNewExpression(origin))) return false;
  const binding = importedFrom(origin.expression, checker);
  const [work] = task.arguments;
  if (!binding || !work || (!ts.isArrowFunction(work) && !ts.isFunctionExpression(work) && !ts.isIdentifier(work)))
    return false;
  if (binding.exported !== 'default' && binding.exported !== '*') return false;
  const optionKey =
    binding.module === 'bottleneck' && member?.name.text === 'schedule'
      ? 'maxConcurrent'
      : (binding.module === 'p-limit' && !member) || (binding.module === 'p-queue' && member?.name.text === 'add')
        ? 'concurrency'
        : undefined;
  if (!optionKey || !hasConcurrencySetting(origin.arguments?.[0], optionKey, checker)) return false;
  return !task.arguments
    .slice(1)
    .some((argument) =>
      containsMatchingNode(
        argument,
        (node) =>
          (ts.isCallExpression(node) || ts.isNewExpression(node)) &&
          hasPromiseType(checker.getTypeAtLocation(node), checker),
      ),
    );
}

function semaphoreReceiver(expression: Node, method: 'acquire' | 'release'): Identifier | undefined {
  if (!ts.isCallExpression(expression) || expression.arguments.length !== 0) return;
  const member = expression.expression;
  if (ts.isPropertyAccessExpression(member) && member.name.text === method && ts.isIdentifier(member.expression))
    return member.expression;
}

// A synchronous diagnostic followed by a rethrow does not add another asynchronous task.
function isSynchronousRethrow(clause: CatchClause, checker: CheckerAdapter): boolean {
  const binding = clause.variableDeclaration?.name;
  const statements = clause.block.statements;
  const last = statements.at(-1);
  if (!binding || !ts.isIdentifier(binding) || !last || !ts.isThrowStatement(last) || !last.expression) return false;
  const rethrown = unwrapExpression(last.expression);
  if (!ts.isIdentifier(rethrown)) return false;
  const caught = valueSymbol(binding, checker);
  if (!caught || valueSymbol(rethrown, checker) !== caught) return false;
  return statements
    .slice(0, -1)
    .every(
      (statement) => ts.isExpressionStatement(statement) && isConsoleDiagnostic(statement.expression, binding, checker),
    );
}

function isConsoleDiagnostic(expression: Expression, caught: Identifier, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(expression) || expression.questionDotToken) return false;
  const member = expression.expression;
  return (
    ts.isPropertyAccessExpression(member) &&
    !member.questionDotToken &&
    (member.name.text === 'error' || member.name.text === 'warn') &&
    isUnshadowedGlobal(member.expression, 'console', checker) &&
    expression.arguments.every((argument) => {
      const value = unwrapExpression(argument);
      return (
        !!value &&
        (ts.isStringLiteralLike(value) ||
          (ts.isIdentifier(value) && valueSymbol(value, checker) === valueSymbol(caught, checker)))
      );
    })
  );
}

function sharedSemaphoreCoverage(input: Expression, checker: CheckerAdapter): false | 'try' | 'mapper' {
  if (!ts.isCallExpression(input) || !ts.isPropertyAccessExpression(input.expression)) return false;
  const mapper = mappingCallback(input);
  if (
    !mapper ||
    !isAsyncFunction(mapper) ||
    mapper.parameters.some((parameter) => parameter.initializer || !ts.isIdentifier(parameter.name))
  )
    return false;
  if (!ts.isBlock(mapper.body) || mapper.body.statements.length !== 1) return false;
  const [guard] = mapper.body.statements;
  if (!ts.isTryStatement(guard) || guard.finallyBlock?.statements.length !== 1) return false;
  const [acquire] = guard.tryBlock.statements;
  const [release] = guard.finallyBlock.statements;
  if (!acquire || !ts.isExpressionStatement(acquire) || !ts.isAwaitExpression(acquire.expression)) return false;
  if (!ts.isExpressionStatement(release)) return false;
  const semaphore = semaphoreReceiver(acquire.expression.expression, 'acquire');
  const released = semaphoreReceiver(release.expression, 'release');
  if (!semaphore || !released) return false;
  if (!checker.isArrayType(checker.getTypeAtLocation(input.expression.expression))) return false;
  const binding = valueSymbol(semaphore, checker);
  const declaration = binding?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    ts.findAncestor(declaration, (node) => node === mapper) ||
    valueSymbol(released, checker) !== binding
  )
    return false;
  const origin = constSource(semaphore, checker);
  if (!origin || !ts.isNewExpression(origin)) return false;
  const imported = importedFrom(origin.expression, checker);
  if (imported?.module !== 'async-sema' || imported.exported !== 'Sema') return false;
  const capacity = unwrapExpression(origin.arguments?.[0]);
  const limit = capacity && ts.isIdentifier(capacity) ? constSource(capacity, checker) : capacity;
  if (!limit || !ts.isNumericLiteral(limit) || !/^[1-9][0-9_]*$/.test(limit.getText())) return false;
  // Returning or launching an unawaited promise releases the permit before its work settles.
  if (
    containsMatchingNode(
      guard.tryBlock,
      (node) =>
        (ts.isCallExpression(node) || ts.isNewExpression(node)) &&
        !ts.isAwaitExpression(node.parent) &&
        hasPromiseType(checker.getTypeAtLocation(node), checker),
    )
  )
    return false;
  // Extra uses can release another permit, replace a method, or leak the receiver outside the proof.
  const hasExtraUses = (identifiersByName(semaphore.getSourceFile()).get(semaphore.text) ?? []).some(
    (reference) =>
      reference !== semaphore &&
      reference !== released &&
      reference !== declaration.name &&
      valueSymbol(reference, checker) === binding,
  );
  if (hasExtraUses) return false;
  return guard.catchClause && !isSynchronousRethrow(guard.catchClause, checker) ? 'try' : 'mapper';
}

const NON_MUTATING_LIST_MEMBERS = new Set([
  'length',
  'map',
  'filter',
  'forEach',
  'some',
  'every',
  'find',
  'includes',
  'indexOf',
  'join',
]);

function isExported(declaration: Node): boolean {
  const statement = declaration.parent.parent;
  return (
    ts.isVariableStatement(statement) && !!statement.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword)
  );
}

// A private const list of a few literal entries that is only read, so a loop over it has a fixed trip count.
function isSmallReadOnlyLiteralList(list: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(list);
  if (!ts.isIdentifier(value)) return false;
  const source = constSource(value, checker);
  const binding = valueSymbol(value, checker);
  const declaration = binding?.valueDeclaration;
  if (
    !source ||
    !ts.isArrayLiteralExpression(source) ||
    source.elements.length > smallLiteralLimit ||
    source.elements.some(ts.isSpreadElement) ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    isExported(declaration)
  )
    return false;
  return (identifiersByName(value.getSourceFile()).get(value.text) ?? []).every((reference) => {
    if (reference === declaration.name || valueSymbol(reference, checker) !== binding) return true;
    const parent = reference.parent;
    if (ts.isForOfStatement(parent)) return parent.expression === reference;
    return (
      ts.isPropertyAccessExpression(parent) &&
      parent.expression === reference &&
      NON_MUTATING_LIST_MEMBERS.has(parent.name.text) &&
      !ts.isAssignmentTarget(parent)
    );
  });
}

function isCountUp(incrementor: Expression | undefined, counter: Identifier): boolean {
  const step = unwrapExpression(incrementor);
  if (!step) return false;
  if (ts.isPostfixUnaryExpression(step) || ts.isPrefixUnaryExpression(step))
    return (
      step.operator === ts.SyntaxKind.PlusPlusToken &&
      ts.isIdentifier(step.operand) &&
      step.operand.text === counter.text
    );
  return (
    ts.isBinaryExpression(step) &&
    step.operatorToken.kind === ts.SyntaxKind.PlusEqualsToken &&
    ts.isIdentifier(step.left) &&
    step.left.text === counter.text &&
    ts.isNumericLiteral(step.right) &&
    step.right.text === '1'
  );
}

function writesCounter(body: Node, counter: Identifier, checker: CheckerAdapter): boolean {
  const symbol = valueSymbol(counter, checker);
  return containsMatchingNode(
    body,
    (node) =>
      ts.isIdentifier(node) &&
      node.text === counter.text &&
      valueSymbol(node, checker) === symbol &&
      (ts.isAssignmentTarget(node) ||
        ((ts.isPrefixUnaryExpression(node.parent) || ts.isPostfixUnaryExpression(node.parent)) &&
          (node.parent.operator === ts.SyntaxKind.PlusPlusToken ||
            node.parent.operator === ts.SyntaxKind.MinusMinusToken))),
  );
}

// `for (let i = 0; i < Math.min(limit, items.length); i++)` starts at most `limit` workers. Taking the
// minimum of two collection sizes bounds nothing, so one operand must not be a size read.
function isCappedCountLoop(loop: Node, checker: CheckerAdapter): boolean {
  if (
    !ts.isForStatement(loop) ||
    !loop.condition ||
    !loop.initializer ||
    !ts.isVariableDeclarationList(loop.initializer)
  )
    return false;
  const [counterDeclaration] = loop.initializer.declarations;
  const start = counterDeclaration?.initializer;
  if (loop.initializer.declarations.length !== 1 || !ts.isIdentifier(counterDeclaration.name)) return false;
  if (!start || !ts.isNumericLiteral(start) || start.text !== '0') return false;
  const condition = unwrapExpression(loop.condition);
  if (
    !ts.isBinaryExpression(condition) ||
    condition.operatorToken.kind !== ts.SyntaxKind.LessThanToken ||
    !ts.isIdentifier(condition.left) ||
    condition.left.text !== counterDeclaration.name.text
  )
    return false;
  const cap = unwrapExpression(condition.right);
  if (!ts.isCallExpression(cap) || !isGlobalMethodCall(cap, 'Math', 'min', checker)) return false;
  return (
    cap.arguments.some(
      (argument) =>
        !ts.isSpreadElement(argument) && !isSizeRead(argument, checker) && !isRequestDerived(argument, checker),
    ) &&
    isCountUp(loop.incrementor, counterDeclaration.name) &&
    !writesCounter(loop.statement, counterDeclaration.name, checker)
  );
}

// A request-controlled operand, such as `req.query.limit`, is as unbounded as the collection it is meant to cap.
function isRequestDerived(argument: Expression, checker: CheckerAdapter): boolean {
  return containsMatchingNode(
    unwrapExpression(argument),
    (node) => ts.isPropertyAccessExpression(node) && isRequestPayload(node, checker),
  );
}

const sizeProperties = new Set(['length', 'size']);
const maxAliasDepth = 8;

// A collection size read directly or through a chain of const aliases, as in `const count = other.length`.
// Anything mentioning a size, such as `other.length * 2`, scales with that collection and caps nothing.
function isSizeRead(argument: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(argument);
  if (containsMatchingNode(value, (node) => ts.isPropertyAccessExpression(node) && sizeProperties.has(node.name.text)))
    return true;
  if (!ts.isIdentifier(value) || depth >= maxAliasDepth) return false;
  const declaration = valueSymbol(value, checker)?.declarations?.[0];
  if (declaration && ts.isBindingElement(declaration)) {
    const property = declaration.propertyName ?? declaration.name;
    if (ts.isIdentifier(property) && sizeProperties.has(property.text)) return true;
  }
  const source = constSource(value, checker);
  return source !== undefined && isSizeRead(source, checker, depth + 1);
}

function isBoundedLoop(loop: Node, checker: CheckerAdapter): boolean {
  if (ts.isForOfStatement(loop)) return !loop.awaitModifier && isSmallReadOnlyLiteralList(loop.expression, checker);
  return isCappedCountLoop(loop, checker);
}

// Whether every append to `batch` runs at most a fixed number of times per loop with a proven trip
// count, such as one worker per entry of a short private list or one runner up to a concurrency cap.
function isLoopBoundedBatch(batch: Identifier, checker: CheckerAdapter): boolean {
  const source = constSource(batch, checker);
  const binding = valueSymbol(batch, checker);
  const declaration = binding?.valueDeclaration;
  if (
    !source ||
    !ts.isArrayLiteralExpression(source) ||
    source.elements.length > 0 ||
    !declaration ||
    !ts.isVariableDeclaration(declaration)
  )
    return false;
  const scope = declaration.parent.parent.parent;
  if (!ts.isBlock(scope)) return false;
  const pushes = (identifiersByName(scope).get(batch.text) ?? []).filter(
    (reference) => reference !== declaration.name && reference !== batch && valueSymbol(reference, checker) === binding,
  );
  // The batch handed to Promise.all is found among the references, so only pushes are expected here.
  const appended = pushes.filter((reference) => !isPromiseAllArgument(reference, checker));
  return appended.length > 0 && appended.every((reference) => isPushInBoundedLoop(reference, scope, checker));
}

function isPromiseAllArgument(reference: Identifier, checker: CheckerAdapter): boolean {
  const call = reference.parent;
  return (
    ts.isCallExpression(call) &&
    call.arguments.includes(reference) &&
    isGlobalMethodCall(call, 'Promise', 'all', checker)
  );
}

function isPushInBoundedLoop(reference: Identifier, scope: Node, checker: CheckerAdapter): boolean {
  const member = reference.parent;
  if (!ts.isPropertyAccessExpression(member) || member.expression !== reference || member.name.text !== 'push')
    return false;
  const call = member.parent;
  if (!ts.isCallExpression(call) || call.expression !== member || !ts.isExpressionStatement(call.parent)) return false;
  if (call.arguments.some(ts.isSpreadElement)) return false;
  let owner: Node = call.parent.parent;
  // A push straight in the declaring block has no loop of its own; climbing past it would find a loop
  // that encloses the declaration and repeats with a fresh batch rather than bounding this one.
  while (owner !== scope && (ts.isBlock(owner) || ts.isIfStatement(owner) || ts.isTryStatement(owner)))
    owner = owner.parent;
  if (owner === scope || !isBoundedLoop(owner, checker)) return false;
  // Any further loop between this one and the declaring block repeats the whole bounded loop.
  for (let outer: Node | undefined = owner.parent; outer !== scope; outer = outer.parent) {
    if (!outer || ts.isFunctionLike(outer) || isLoopNode(outer)) return false;
  }
  return true;
}

function isLoopNode(node: Node): node is Statement {
  return (
    ts.isForStatement(node) ||
    ts.isForOfStatement(node) ||
    ts.isForInStatement(node) ||
    ts.isWhileStatement(node) ||
    ts.isDoStatement(node)
  );
}

// A const that is only ever measured, so its transforms keep the bound of the literal they start from.
function isOnlyMeasured(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  const source = constSource(identifier, checker);
  const binding = valueSymbol(identifier, checker);
  const declaration = binding?.valueDeclaration;
  if (!source || !declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const unmeasured = (identifiersByName(identifier.getSourceFile()).get(identifier.text) ?? []).some((reference) => {
    if (reference === declaration.name || reference === identifier || valueSymbol(reference, checker) !== binding)
      return false;
    const parent = reference.parent;
    return !(ts.isPropertyAccessExpression(parent) && parent.expression === reference && parent.name.text === 'length');
  });
  return unmeasured ? undefined : source;
}

export { isLoopBoundedBatch, isOnlyMeasured, mappedTask, schedulesLimitedWork, sharedSemaphoreCoverage };

import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../../security/bindings.js';
import { hasPromiseType } from '../async/awaits.js';
import { mayWriteLimit } from './http-options-writes.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import { effectiveProperty, isUnshadowedGlobal, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { constSource, containsMatchingNode, identifiersByName, valueSymbol } from './phase5-ast.js';
import type { CallExpression, CatchClause, Expression, Identifier, Node } from 'typescript';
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

export { mappedTask, schedulesLimitedWork, sharedSemaphoreCoverage };

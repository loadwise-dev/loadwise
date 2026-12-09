// Rules about what a catch block or a throw does with an error: a replacement error that drops the original, a thrown
// value that is not an Error, and a log line that keeps the message but loses the stack.
import { ts } from '../performance/engine/compiler.js';
import { walkNodes } from './walk.js';
import { findingAt, isIgnoredSource } from './source-helpers.js';
import { insideNestedFunction, outermostWrapper } from './resource-leaks.js';
import { errorCausePlan, planErrorCause } from './error-cause-plan.js';
import type { CauseFinding } from './error-cause-plan.js';
import { planThrownString, throwStringPlan } from './throw-string-plan.js';
import type { ThrowStringFinding } from './throw-string-plan.js';
import {
  constInitializer,
  directGetterValue,
  effectiveProperty,
  isUnshadowedGlobal,
  outermostExpression,
  resolveImportedBinding,
  staticMemberName,
  staticPropertyName,
  symbolOf,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type {
  Block,
  CatchClause,
  Expression,
  Identifier,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  SourceFile,
  ThrowStatement,
} from 'typescript';
import type { CheckerAdapter, Finding, ProgramAdapter } from '../shared/types.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import { isGlobalNamed } from '../shared/analysis/ast-helpers.js';
import { loggerLibraryOf } from '../shared/analysis/logger-libraries.js';
import { createdWithOption } from '../shared/analysis/logger-options.js';
import { stableConstValue } from '../shared/analysis/stable-const-value.js';

interface CaughtError {
  name: string;
  // Undefined without a checker, when references are matched by name.
  symbol: object | undefined;
}

// Only the built-in error classes: a domain or HTTP error (AppError, NotFoundException) usually translates a failure on
// purpose, while a plain Error thrown from a catch block is just a worse copy of the original.
const builtInError = /^(?:Error|TypeError|RangeError|SyntaxError|ReferenceError|EvalError|URIError|AggregateError)$/;
// A failure level: a warning that drops the stack is usually a deliberate downgrade of an expected failure.
const failureLogMethods = new Set(['error', 'fatal']);
// Fixtures, end-to-end helpers, test utilities and one-off migrations throw and log loosely on purpose.
const looseFolder =
  /(?:^|\/)(?:__fixtures__|__mocks__|fixtures?|e2e|migrations?|tests?|__tests__|testing|test[-_][\w-]*|[\w-]*[-_]tests?)\//i;
const globalObjectName = /^(?:globalThis|global|window|self)$/;
const loggerName = /^(?:console|_?logger|_?log)$/i;

// Statements of the catch block itself, not of callbacks declared inside it.
function ownNodes(block: Block, visit: (node: Node) => void): void {
  walkNodes(block, (node: Node) => {
    if (node !== block && !insideNestedFunction(node, block)) visit(node);
  });
}

function caughtError(clause: CatchClause, checker: CheckerAdapter | undefined): CaughtError | undefined {
  const binding = clause.variableDeclaration?.name;
  if (!binding || !ts.isIdentifier(binding)) return;
  return { name: binding.text, symbol: checker?.getSymbolAtLocation(binding) };
}

function isGlobalErrorConstructor(identifier: Identifier, checker: CheckerAdapter | undefined): boolean {
  if (isGlobalNamed(identifier, identifier.text, checker)) return true;
  // A merged global interface adds types without introducing a different constructor.
  const declarations = checker?.getSymbolAtLocation(identifier)?.declarations ?? [];
  const fromDeclarationFile = (declaration: Node) => declaration.getSourceFile().isDeclarationFile;
  return (
    declarations.some(fromDeclarationFile) &&
    declarations.every((declaration) => fromDeclarationFile(declaration) || ts.isInterfaceDeclaration(declaration))
  );
}

// With a checker the binding decides, so a parameter, variable or nested catch that reuses the name is another value.
function readsCaughtError(
  node: Node,
  caught: CaughtError,
  clause: CatchClause,
  checker: CheckerAdapter | undefined,
): node is Identifier {
  if (!ts.isIdentifier(node) || node.text !== caught.name) return false;
  if (checker && caught.symbol) return symbolOf(node, checker) === caught.symbol;
  const isPropertyName = ts.isPropertyAccessExpression(node.parent) && node.parent.name === node;
  return !isPropertyName && !isShadowedByNestedCatch(node, caught.name, clause);
}

function mentions(clause: CatchClause, caught: CaughtError, checker: CheckerAdapter | undefined): boolean {
  let found = false;
  walkNodes(clause.block, (node: Node) => {
    if (readsCaughtError(node, caught, clause, checker)) found = true;
  });
  return found;
}

// The built-in error class `thrown` constructs. `throw Error('x')` constructs the same error as `throw new Error('x')`.
function builtInErrorConstructed(thrown: Expression, checker: CheckerAdapter | undefined): string | undefined {
  const expression = unwrapExpression(thrown);
  if (!ts.isNewExpression(expression) && !ts.isCallExpression(expression)) return;
  const callee = unwrapExpression(expression.expression);
  if (ts.isIdentifier(callee))
    return builtInError.test(callee.text) && isGlobalErrorConstructor(callee, checker) ? callee.text : undefined;
  // Only `globalThis.Error` is certainly the built-in; `domain.Error` is a domain constructor.
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const name = staticMemberName(callee);
  const owner = unwrapExpression(callee.expression);
  const isGlobalObject =
    ts.isIdentifier(owner) && globalObjectName.test(owner.text) && isGlobalNamed(owner, owner.text, checker);
  return name !== undefined && builtInError.test(name) && isGlobalObject ? name : undefined;
}

// `new Error('x', { cause: previous })` already keeps a cause, just not the caught one.
function mayCarryCause(thrown: Expression, constructorName: string): boolean {
  const expression = unwrapExpression(thrown);
  if (!ts.isNewExpression(expression) && !ts.isCallExpression(expression)) return false;
  const optionsIndex = constructorName === 'AggregateError' ? 2 : 1;
  // A spread can supply the options or shift a later argument into that position.
  if (expression.arguments?.slice(0, optionsIndex + 1).some(ts.isSpreadElement)) return true;
  const argument = expression.arguments?.[optionsIndex];
  if (!argument) return false;
  const options = unwrapExpression(argument);
  return (
    ts.isObjectLiteralExpression(options) &&
    options.properties.some((property) => staticPropertyName(property.name) === 'cause')
  );
}
function checkRethrowWithoutCause(
  clause: CatchClause,
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter | undefined,
  supportsErrorOptions: boolean,
): Finding | undefined {
  const caught = caughtError(clause, checker);
  // An underscore name says the value is unused on purpose; any other use in the block means the code looked at it.
  if (caught === undefined || caught.name.startsWith('_') || mentions(clause, caught, checker)) return;
  const { name } = caught;
  // A block that does anything besides throw (reports to the user, cleans up) is translating the failure on purpose.
  const [statement] = clause.block.statements;
  if (clause.block.statements.length !== 1 || !ts.isThrowStatement(statement) || !statement.expression) return;
  const created = builtInErrorConstructed(statement.expression, checker);
  if (created === undefined || mayCarryCause(statement.expression, created)) return;
  const finding: CauseFinding = findingAt(
    sourceFile,
    file,
    statement,
    'error-rethrown-without-cause',
    `This throws a new ${created} from a catch block without the caught error, so the original message and stack are lost. Pass it as \`{ cause: ${name} }\`.`,
  );
  const edit =
    created === 'Error' && supportsErrorOptions && checker && planErrorCause(statement.expression, name, checker);
  if (edit) {
    // Keep the catch binding in the same hunk so application rejects a rename after the scan.
    const start = clause.getStart();
    const source = sourceFile.text;
    finding[errorCausePlan] = { source, edit: { ...edit, start, text: source.slice(start, edit.start) + edit.text } };
  }
  return finding;
}

// `{ ...error, stack: error.stack }` keeps the trace only when the final `stack` reads, in place,
// the stack of a spread value. Spread sources must be plain references, so equal text in the same
// literal names the same binding, and with a checker their type must declare `stack`.
function preservesStackOnClonedObject(node: ObjectLiteralExpression, checker: CheckerAdapter | undefined): boolean {
  const spreadSources = new Set<string>();
  for (const property of node.properties) {
    if (!ts.isSpreadAssignment(property)) continue;
    const source = unwrapExpression(property.expression);
    if (isPlainReference(source) && declaresStack(source, checker)) spreadSources.add(source.getText());
  }
  let preserved = false;
  for (const property of node.properties) {
    if (ts.isPropertyAssignment(property) && staticPropertyName(property.name) === 'stack')
      preserved = isSpreadStackRead(unwrapExpression(property.initializer), spreadSources);
    else if (mayDefineStack(property)) preserved = false;
  }
  return preserved;
}

// Spreads, accessors, methods and unresolved computed keys can all replace a copied `stack`; a
// spread object literal cannot when none of its own properties can.
function mayDefineStack(property: ObjectLiteralElementLike): boolean {
  if (ts.isSpreadAssignment(property)) {
    const source = unwrapExpression(property.expression);
    return !ts.isObjectLiteralExpression(source) || source.properties.some(mayDefineStack);
  }
  const name = staticPropertyName(property.name);
  return name === undefined || name === 'stack';
}

function isPlainReference(expression: Expression): boolean {
  if (ts.isIdentifier(expression) || expression.kind === ts.SyntaxKind.ThisKeyword) return true;
  return (
    ts.isPropertyAccessExpression(expression) &&
    !expression.questionDotToken &&
    isPlainReference(unwrapExpression(expression.expression))
  );
}

function declaresStack(source: Expression, checker: CheckerAdapter | undefined): boolean {
  return !checker || checker.getPropertyOfType(checker.getTypeAtLocation(source), 'stack') !== undefined;
}

function isSpreadStackRead(value: Expression, spreadSources: Set<string>): boolean {
  return (
    (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) &&
    !value.questionDotToken &&
    staticMemberName(value) === 'stack' &&
    spreadSources.has(unwrapExpression(value.expression).getText())
  );
}

function nonErrorValueKind(expression: Expression, checker: CheckerAdapter | undefined): string | undefined {
  const value = unwrapExpression(expression);
  if (ts.isStringLiteralLike(value) || ts.isTemplateExpression(value)) return 'a string';
  if (ts.isNumericLiteral(value) || ts.isBigIntLiteral(value)) return 'a number';
  if (ts.isPrefixUnaryExpression(value) && nonErrorValueKind(value.operand, checker) === 'a number') return 'a number';
  if (ts.isIdentifier(value) && isGlobalNamed(value, 'undefined', checker)) return 'undefined';
  if (ts.isObjectLiteralExpression(value))
    return preservesStackOnClonedObject(value, checker) ? undefined : 'an object literal';
  if (ts.isArrayLiteralExpression(value)) return 'an array';
  if (value.kind === ts.SyntaxKind.TrueKeyword || value.kind === ts.SyntaxKind.FalseKeyword) return 'a boolean';
  if (value.kind === ts.SyntaxKind.NullKeyword) return 'null';
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return nonErrorValueKind(value.left, checker) === 'a string' ||
      nonErrorValueKind(value.right, checker) === 'a string'
      ? 'a string'
      : undefined;
  return undefined;
}

function handlesLocalFallback(clause: CatchClause, checker: CheckerAdapter | undefined): boolean {
  const final = clause.block.statements.at(-1);
  if (!final || !ts.isReturnStatement(final)) return false;
  if (!clause.variableDeclaration) return true;
  const binding = caughtError(clause, checker);
  return binding !== undefined && !mentions(clause, binding, checker);
}

function returnsLocalFallback(
  node: ThrowStatement,
  checker: CheckerAdapter | undefined,
  fallbackByCatch: WeakMap<CatchClause, boolean>,
): boolean {
  let child: Node = node;
  for (let parent = node.parent; parent; parent = parent.parent) {
    if (ts.isFunctionLike(parent) || ts.isClassLike(parent)) return false;
    if (ts.isTryStatement(parent) && parent.tryBlock === child && parent.catchClause) {
      const clause = parent.catchClause;
      const cached = fallbackByCatch.get(clause);
      if (cached !== undefined) return cached;
      const accepted = handlesLocalFallback(clause, checker);
      fallbackByCatch.set(clause, accepted);
      return accepted;
    }
    child = parent;
  }
  return false;
}

function checkThrowNonError(
  node: ThrowStatement,
  sourceFile: SourceFile,
  file: string,
  {
    checker,
    program,
    fallbackByCatch,
  }: { checker?: CheckerAdapter; program?: ProgramAdapter; fallbackByCatch: WeakMap<CatchClause, boolean> },
  findings: Finding[],
) {
  const expression = node.expression && unwrapExpression(node.expression);
  const kind = expression && nonErrorValueKind(expression, checker);
  if (!kind || returnsLocalFallback(node, checker, fallbackByCatch)) return;
  const finding: ThrowStringFinding = findingAt(
    sourceFile,
    file,
    node,
    'throw-non-error',
    `This throws ${kind}, which has no stack trace and fails \`instanceof Error\` checks. Throw an Error (or a subclass) instead.`,
  );
  if (checker && program && expression && ts.isStringLiteralLike(expression)) {
    const plan = planThrownString(expression, checker, program);
    if (plan) finding[throwStringPlan] = plan;
  }
  findings.push(finding);
}

function isFailureLog(node: Node, checker: CheckerAdapter | undefined): boolean {
  if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return false;
  if (!failureLogMethods.has(node.expression.name.text)) return false;
  if (checker && loggerLibraryOf(node.expression, checker) !== undefined) return true;
  let receiver = unwrapExpression(node.expression.expression);
  while (ts.isPropertyAccessExpression(receiver)) {
    if (loggerName.test(receiver.name.text)) return true;
    receiver = unwrapExpression(receiver.expression);
  }
  return ts.isIdentifier(receiver) && loggerName.test(receiver.text);
}

// `err instanceof Error` only inspects the value, so it neither logs nor hands the error on.
function isTypeGuard(reference: Identifier): boolean {
  const value = outermostWrapper(reference);
  const guard = value.parent;
  return (
    ts.isBinaryExpression(guard) && guard.operatorToken.kind === ts.SyntaxKind.InstanceOfKeyword && guard.left === value
  );
}

function isMessageRead(reference: Identifier): boolean {
  const value = outermostWrapper(reference);
  const access = value.parent;
  return (
    (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) &&
    access.expression === value &&
    staticMemberName(access) === 'message'
  );
}

function enclosingFailureLog(reference: Node, block: Block, checker: CheckerAdapter | undefined): Node | undefined {
  for (let current: Node | undefined = reference; current && current !== block; current = current.parent)
    if (isFailureLog(current, checker)) return current;
}

// The global `process` or the `process` module (`import proc from 'node:process'`); a local `process` is another object.
function isProcess(node: Node, checker: CheckerAdapter | undefined): boolean {
  if (!ts.isIdentifier(node)) return false;
  if (!checker) return node.text === 'process';
  if (isUnshadowedGlobal(node, 'process', checker)) return true;
  const binding = resolveImportedBinding(node, checker);
  return (
    binding?.module === 'process' &&
    (binding.exported === '*' ||
      (binding.exported === 'default' && resolveImportedBinding(node, checker, { allowRequire: false }) !== undefined))
  );
}

function isProcessExit(node: Node, checker: CheckerAdapter | undefined): boolean {
  if (!ts.isCallExpression(node)) return false;
  const callee = unwrapExpression(node.expression);
  return (
    (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) &&
    staticMemberName(callee) === 'exit' &&
    isProcess(unwrapExpression(callee.expression), checker)
  );
}

function isNonZeroLiteral(expression: Expression): boolean {
  let value = unwrapExpression(expression);
  if (
    ts.isPrefixUnaryExpression(value) &&
    (value.operator === ts.SyntaxKind.MinusToken || value.operator === ts.SyntaxKind.PlusToken)
  )
    value = unwrapExpression(value.operand);
  return ts.isNumericLiteral(value) && Number(value.text.replaceAll('_', '')) !== 0;
}

// Whether the catch leaves a non-zero `process.exitCode`, following assignments in source order.
// Only a literal non-zero code assigned by a statement of the block itself sets a failure; an
// assignment on a conditional path may not run, so it can only clear one.
function nextExitCodeFailure(
  node: Node,
  block: Block,
  failure: boolean,
  checker: CheckerAdapter | undefined,
): boolean | undefined {
  if (
    !(ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) ||
    staticMemberName(node) !== 'exitCode' ||
    !isProcess(unwrapExpression(node.expression), checker)
  ) {
    return;
  }
  const target = outermostExpression(node);
  if (!ts.isAssignmentTarget(target)) return;
  // `++`, `--`, destructuring and other writes leave an unknown code.
  const assignment = target.parent;
  if (!ts.isBinaryExpression(assignment)) return false;
  const statement = outermostExpression(assignment).parent;
  const unconditional = ts.isExpressionStatement(statement) && statement.parent === block;
  const sets = unconditional && isNonZeroLiteral(assignment.right);
  switch (assignment.operatorToken.kind) {
    case ts.SyntaxKind.EqualsToken:
      return sets;
    // `||=` and `??=` never replace a non-zero code; `&&=` replaces only a non-zero one.
    case ts.SyntaxKind.BarBarEqualsToken:
      return failure || sets;
    case ts.SyntaxKind.QuestionQuestionEqualsToken:
      return failure;
    case ts.SyntaxKind.AmpersandAmpersandEqualsToken:
      return failure && sets;
    default:
      return false;
  }
}

function exitsOrThrows(block: Block, checker: CheckerAdapter | undefined): boolean {
  let exits = false;
  let exitCodeFailure = false;
  ownNodes(block, (node: Node) => {
    if (ts.isThrowStatement(node) || isProcessExit(node, checker)) exits = true;
    exitCodeFailure = nextExitCodeFailure(node, block, exitCodeFailure, checker) ?? exitCodeFailure;
  });
  return exits || exitCodeFailure;
}

// A nested catch that reuses the name declares its own binding, so its references are not the outer error.
function isShadowedByNestedCatch(node: Node, name: string, outer: CatchClause): boolean {
  for (let current: Node | undefined = node; current && current !== outer.block; current = current.parent)
    if (ts.isCatchClause(current) && caughtError(current, undefined)?.name === name) return true;
  return false;
}

function checkLoggedWithoutStack(
  clause: CatchClause,
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter | undefined,
  findings: Finding[],
) {
  const caught = caughtError(clause, checker);
  if (caught === undefined || exitsOrThrows(clause.block, checker)) return;
  const { name } = caught;
  const references: Identifier[] = [];
  walkNodes(clause.block, (node: Node) => {
    if (readsCaughtError(node, caught, clause, checker)) references.push(node);
  });
  const logReads = references.filter((reference) => !isTypeGuard(reference));
  if (!logReads.length || !logReads.every(isMessageRead)) return;
  const logged = logReads.map((reference) => enclosingFailureLog(reference, clause.block, checker)).find(Boolean);
  if (!logged) return;
  findings.push(
    findingAt(
      sourceFile,
      file,
      logged,
      'error-logged-without-stack',
      `This catch block logs only ${name}.message and carries on, so the stack trace and any cause are lost. Log the error itself (for example \`logger.error({ err: ${name} }, ...)\`) or rethrow it.`,
    ),
  );
}

// The logged argument that carries `reference`: the reference itself, or an object or array
// literal that holds it as a value (`{ err }`, `{ ...{ err } }`, `[err]`, `[...[err]]`).
function loggedArgumentOf(reference: Identifier, checker: CheckerAdapter): Node {
  let value: Node = outermostWrapper(reference);
  let activeProperty: ObjectLiteralElementLike | undefined;
  let activeKey: string | undefined;
  for (;;) {
    const parent = value.parent;
    if ((ts.isPropertyAssignment(parent) && parent.initializer === value) || ts.isShorthandPropertyAssignment(parent)) {
      const object = parent.parent;
      const key = staticPropertyName(parent.name, checker);
      const property = key === undefined ? undefined : effectiveProperty(object, key, { checker });
      if (property !== parent && property !== 'unknown') return value;
      activeProperty = parent;
      activeKey = key;
      value = outermostWrapper(object);
    } else if (ts.isSpreadAssignment(parent) && ts.isObjectLiteralExpression(parent.parent)) {
      if (!activeProperty || activeKey === undefined) return value;
      const outer = parent.parent;
      const property = effectiveProperty(outer, activeKey, { checker });
      if (property !== activeProperty && property !== 'unknown') return value;
      value = outermostWrapper(outer);
    } else if (
      ts.isArrayLiteralExpression(parent) ||
      (ts.isSpreadElement(parent) && ts.isArrayLiteralExpression(parent.parent))
    ) {
      activeProperty = undefined;
      activeKey = undefined;
      value = outermostWrapper(ts.isSpreadElement(parent) ? parent.parent : parent);
    } else return value;
  }
}

function isStringMessage(message: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!message) return false;
  const value = unwrapExpression(message);
  if (ts.isStringLiteralLike(value) || ts.isTemplateExpression(value)) return true;
  const type = checker.getTypeAtLocation(value);
  if (!type.isUnion()) return Boolean(type.flags & ts.TypeFlags.StringLike);
  return type.types?.some((member) => Boolean(member.flags & ts.TypeFlags.StringLike)) === true;
}

interface StackSearchContext {
  caught: CaughtError;
  clause: CatchClause;
  checker: CheckerAdapter;
}

function isCaughtStackAccess(expr: Expression, ctx: StackSearchContext): boolean {
  if (
    ts.isPropertyAccessExpression(expr) &&
    expr.name.text === 'stack' &&
    readsCaughtError(unwrapExpression(expr.expression), ctx.caught, ctx.clause, ctx.checker)
  )
    return true;
  return (
    ts.isElementAccessExpression(expr) &&
    ts.isStringLiteralLike(expr.argumentExpression) &&
    expr.argumentExpression.text === 'stack' &&
    readsCaughtError(unwrapExpression(expr.expression), ctx.caught, ctx.clause, ctx.checker)
  );
}

function serializesObjectStack(
  expr: ObjectLiteralExpression,
  ctx: StackSearchContext,
  depth: number,
  visited: Set<Node>,
  seenKeys = new Set<string>(),
): boolean {
  for (const property of expr.properties.toReversed()) {
    if (ts.isSpreadAssignment(property)) {
      const spread = stableConstValue(property.expression, ctx.checker) ?? unwrapExpression(property.expression);
      if (ts.isObjectLiteralExpression(spread) && serializesObjectStack(spread, ctx, depth + 1, visited, seenKeys))
        return true;
      continue;
    }
    const key = staticPropertyName(property.name, ctx.checker);
    if (key !== undefined) {
      if (seenKeys.has(key)) continue;
      seenKeys.add(key);
    }
    const propValue = ts.isPropertyAssignment(property)
      ? property.initializer
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : directGetterValue(property);
    if (propValue && serializesCaughtStack(propValue, ctx, depth + 1, visited)) return true;
  }
  return false;
}

function serializesCaughtStack(node: Node, ctx: StackSearchContext, depth = 0, visited = new Set<Node>()): boolean {
  if (depth > 6 || visited.has(node) || !ts.isExpression(node)) return false;
  visited.add(node);
  try {
    const expr = unwrapExpression(node);
    if (isCaughtStackAccess(expr, ctx)) return true;
    if (ts.isIdentifier(expr)) {
      const init = constInitializer(expr, ctx.checker);
      return Boolean(init && serializesCaughtStack(init, ctx, depth + 1, visited));
    }
    if (ts.isObjectLiteralExpression(expr)) return serializesObjectStack(expr, ctx, depth, visited);
    if (!ts.isArrayLiteralExpression(expr)) return false;
    return expr.elements.some((element) => {
      const target = ts.isSpreadElement(element)
        ? (stableConstValue(element.expression, ctx.checker) ?? unwrapExpression(element.expression))
        : element;
      return serializesCaughtStack(target, ctx, depth + 1, visited);
    });
  } finally {
    visited.delete(node);
  }
}

function isCaughtStackString(node: Node, ctx: StackSearchContext, depth = 0, visited = new Set<Node>()): boolean {
  if (depth > 6 || visited.has(node) || !ts.isExpression(node)) return false;
  visited.add(node);
  try {
    const expr = unwrapExpression(node);
    if (isCaughtStackAccess(expr, ctx)) return true;
    if (!ts.isIdentifier(expr)) return false;
    const init = constInitializer(expr, ctx.checker);
    return Boolean(init && isCaughtStackString(init, ctx, depth + 1, visited));
  } finally {
    visited.delete(node);
  }
}

// Object-serializing Pino placeholders (`%j`, `%o`, `%O`) write the argument's own properties
// into `msg`, so an object literal that serializes the caught error's `.stack` preserves it there;
// `%s` preserves a direct `.stack` string. A stable message or a template expression evaluates to the
// same format string, and a `${error.stack}` substitution already writes the stack into `msg`.
function hasInterpolatedStack(args: readonly Expression[], ctx: StackSearchContext): boolean {
  const message = args[0];
  if (!message) return false;
  let node = unwrapExpression(message);
  for (let depth = 0; depth < 6 && ts.isIdentifier(node); depth++) {
    const resolved = constInitializer(node, ctx.checker);
    if (!resolved) break;
    node = unwrapExpression(resolved);
  }
  if (ts.isTemplateExpression(node) && node.templateSpans.some((span) => isCaughtStackString(span.expression, ctx)))
    return true;
  const text = ts.isTemplateExpression(node)
    ? node.head.text + node.templateSpans.map((span) => span.literal.text).join('')
    : ts.isStringLiteralLike(node)
      ? node.text
      : undefined;
  if (text === undefined) return false;
  let placeholderIndex = 0;
  for (const match of text.matchAll(/%([%sdifjoO])/g)) {
    const specifier = match[1];
    if (specifier === '%') continue;
    placeholderIndex++;
    const value = args[placeholderIndex];
    if (!value) break;
    if (specifier === 's' && isCaughtStackString(value, ctx)) return true;
    if ((specifier === 'j' || specifier === 'o' || specifier === 'O') && serializesCaughtStack(value, ctx)) return true;
  }
  return false;
}

// pino reads a string first argument as the message and uses later arguments only as values for its
// format placeholders, which drop an error or turn it into text (`%s`, `%j`, `%o`), so
// `logger.error('failed', err)` and `logger.error('failed: %o', { err })` lose the stack. A logger
// built with `hooks`, or with options that cannot be read, may rewrite the arguments
// (`hooks.logMethod`), so it is left alone.
function pinoDroppedError(reference: Identifier, ctx: StackSearchContext): Node | undefined {
  const value = loggedArgumentOf(reference, ctx.checker);
  const call = value.parent;
  if (!ts.isCallExpression(call)) return;
  const argumentIndex = call.arguments.findIndex((argument) => argument === value);
  if (argumentIndex < 1) return;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !failureLogMethods.has(callee.name.text)) return;
  if (!isStringMessage(call.arguments[0], ctx.checker)) return;
  if (loggerLibraryOf(callee, ctx.checker) !== 'pino' || createdWithOption(callee.expression, 'hooks', ctx.checker))
    return;
  if (hasInterpolatedStack(call.arguments, ctx)) return;
  return call;
}

function checkPinoArgumentOrder(
  clause: CatchClause,
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter | undefined,
  findings: Finding[],
) {
  if (!checker) return;
  const caught = caughtError(clause, checker);
  if (!caught || exitsOrThrows(clause.block, checker)) return;
  const ctx: StackSearchContext = { caught, clause, checker };
  let dropped: Node | undefined;
  walkNodes(clause.block, (node: Node) => {
    if (!dropped && readsCaughtError(node, caught, clause, checker)) dropped = pinoDroppedError(node, ctx);
  });
  if (!dropped) return;
  findings.push(
    findingAt(
      sourceFile,
      file,
      dropped,
      'error-logged-without-stack',
      `pino uses arguments after a string message only as values for its format placeholders, which drop ${caught.name} or turn it into text, so its stack is lost from this log line. Pass the error first: \`logger.error({ err: ${caught.name} }, '...')\`.`,
    ),
  );
}

// Without a checker, names stand for their globals and catch-variable references are matched by name.
function checkErrorValues(
  sourceFile: SourceFile,
  file: string,
  checker?: CheckerAdapter,
  supportsErrorOptions = false,
  program?: ProgramAdapter,
): Finding[] {
  if (isIgnoredSource(sourceFile, file) || looseFolder.test(normalizeSlashes(file))) return [];
  const findings: Finding[] = [];
  const throwContext = { checker, program, fallbackByCatch: new WeakMap<CatchClause, boolean>() };
  walkNodes(sourceFile, (node: Node) => {
    if (ts.isCatchClause(node)) {
      const rethrow = checkRethrowWithoutCause(node, sourceFile, file, checker, supportsErrorOptions);
      if (rethrow) findings.push(rethrow);
      checkLoggedWithoutStack(node, sourceFile, file, checker, findings);
      checkPinoArgumentOrder(node, sourceFile, file, checker, findings);
    } else if (ts.isThrowStatement(node)) checkThrowNonError(node, sourceFile, file, throwContext, findings);
  });
  return findings;
}

export { checkErrorValues };

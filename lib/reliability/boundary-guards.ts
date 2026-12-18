import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import { isKeyTestCallee } from './key-test-callee.js';
import { normalized } from './boundary-validation.js';
import { constInitializer, isAccess, MAX_ALIAS_DEPTH, withoutParentheses } from './source-helpers.js';
import type { AccessExpression } from './source-helpers.js';
import type {
  BinaryExpression,
  CallExpression,
  Expression,
  IfStatement,
  Node,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// Calls that show the same receiver was checked for the value before it was looked up.
const presenceMethods = new Set(['some', 'includes']);
const assertionFunctions = new Set(['assert', 'invariant']);

export function identifierNamed(node: Node, pattern: RegExp | string): boolean {
  return ts.isIdentifier(node) && (typeof pattern === 'string' ? node.text === pattern : pattern.test(node.text));
}

// What a guard has to look at: the subject's own text, and for a lookup call such as `map.get(key)` also the
// receiver and keys, because `map.has(key)` or `list.some(...)` guards it without ever repeating the call.
interface GuardSubject {
  checker: CheckerAdapter;
  text: string;
  lookup?: { receiver: string; keys: string };
  // For `req.body.user`: `'user' in req.body` guards it without ever repeating the read.
  member?: { receiver: string; name: string };
}

function memberOf(access: AccessExpression, sourceFile: SourceFile): GuardSubject['member'] {
  const receiver = normalized(access.expression.getText(sourceFile));
  if (ts.isPropertyAccessExpression(access)) return { receiver, name: access.name.text };
  const key = access.argumentExpression;
  return ts.isStringLiteralLike(key) ? { receiver, name: key.text } : undefined;
}

function guardSubjectOf(subject: Expression, sourceFile: SourceFile): Omit<GuardSubject, 'checker'> {
  const text = normalized(subject.getText(sourceFile));
  const call = withoutParentheses(subject);
  if (isAccess(call)) return { text, member: memberOf(call, sourceFile) };
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return { text };
  return {
    text,
    lookup: {
      receiver: normalized(call.expression.expression.getText(sourceFile)),
      keys: normalizedArguments(call, sourceFile),
    },
  };
}

function normalizedArguments(call: CallExpression, sourceFile: SourceFile): string {
  return normalized(call.arguments.map((argument) => argument.getText(sourceFile)).join(','));
}

function isLookupGuardCall(
  call: CallExpression,
  lookup: NonNullable<GuardSubject['lookup']>,
  sourceFile: SourceFile,
): boolean {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee)) return false;
  if (normalized(callee.expression.getText(sourceFile)) !== lookup.receiver) return false;
  if (presenceMethods.has(callee.name.text)) return true;
  return callee.name.text === 'has' && normalizedArguments(call, sourceFile) === lookup.keys;
}

// `_.has(req.body, 'user')` or `Object.hasOwn(req.body, 'user')` tests the key as `'user' in req.body` does.
function isKeyTestCall(node: Node, { member, checker }: GuardSubject, sourceFile: SourceFile): boolean {
  if (!member || !ts.isCallExpression(node) || node.arguments.length !== 2) return false;
  const [receiver, key] = node.arguments;
  return (
    ts.isStringLiteralLike(key) &&
    key.text === member.name &&
    normalized(receiver.getText(sourceFile)) === member.receiver &&
    isKeyTestCallee(node.expression, checker)
  );
}

function isMembershipTest(node: Node, subject: GuardSubject, sourceFile: SourceFile): boolean {
  const member = subject.member;
  if (!member) return false;
  if (isKeyTestCall(node, subject, sourceFile)) return true;
  return (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind === ts.SyntaxKind.InKeyword &&
    ts.isStringLiteralLike(node.left) &&
    node.left.text === member.name &&
    normalized(node.right.getText(sourceFile)) === member.receiver
  );
}

function matchesSubject(node: Node, subject: GuardSubject, sourceFile: SourceFile): boolean {
  if (isMembershipTest(node, subject, sourceFile)) return true;
  if (!(ts.isIdentifier(node) || isAccess(node) || ts.isCallExpression(node))) return false;
  if (normalized(node.getText(sourceFile)) === subject.text) return true;
  return (
    ts.isCallExpression(node) && subject.lookup !== undefined && isLookupGuardCall(node, subject.lookup, sourceFile)
  );
}

const nullish = ts.TypeFlags.Null | ts.TypeFlags.Undefined;

function excludedNullish(
  expression: Expression,
  truthy: boolean,
  subject: GuardSubject,
  sourceFile: SourceFile,
): number {
  const value = withoutParentheses(expression);
  if (matchesSubject(value, subject, sourceFile)) return truthy ? nullish : 0;
  if (truthy && isAccess(value) && value.questionDotToken)
    return excludedNullish(value.expression, true, subject, sourceFile);
  if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.ExclamationToken)
    return excludedNullish(value.operand, !truthy, subject, sourceFile);
  if (ts.isCallExpression(value)) return isArrayExclusions(value, truthy, subject, sourceFile);
  if (!ts.isBinaryExpression(value)) return 0;
  const kind = value.operatorToken.kind;
  if (kind === ts.SyntaxKind.AmpersandAmpersandToken || kind === ts.SyntaxKind.BarBarToken) {
    const left = excludedNullish(value.left, truthy, subject, sourceFile);
    const right = excludedNullish(value.right, truthy, subject, sourceFile);
    // With a truthy AND or a falsy OR, both tests hold. Otherwise only exclusions shared by both paths hold.
    return truthy === (kind === ts.SyntaxKind.AmpersandAmpersandToken) ? left | right : left & right;
  }
  return (
    typeofExclusions(value, truthy, subject, sourceFile) | comparisonExclusions(value, truthy, subject, sourceFile)
  );
}

// `typeof value === 'string'` rules out null and undefined; `'object'` still lets null through.
function typeofExclusions(
  value: BinaryExpression,
  truthy: boolean,
  subject: GuardSubject,
  sourceFile: SourceFile,
): number {
  const kind = value.operatorToken.kind;
  const isEquality = kind === ts.SyntaxKind.EqualsEqualsToken || kind === ts.SyntaxKind.EqualsEqualsEqualsToken;
  const isInequality =
    kind === ts.SyntaxKind.ExclamationEqualsToken || kind === ts.SyntaxKind.ExclamationEqualsEqualsToken;
  if (!isEquality && !isInequality) return 0;
  const left = withoutParentheses(value.left);
  const right = withoutParentheses(value.right);
  const [operand, literal] = ts.isTypeOfExpression(left) ? [left, right] : [right, left];
  if (!ts.isTypeOfExpression(operand) || !ts.isStringLiteralLike(literal)) return 0;
  if (!matchesSubject(withoutParentheses(operand.expression), subject, sourceFile)) return 0;
  const assertsType = isEquality === truthy;
  if (literal.text === 'undefined') return assertsType ? 0 : ts.TypeFlags.Undefined;
  if (!assertsType) return 0;
  return literal.text === 'object' ? ts.TypeFlags.Undefined : nullish;
}

// `Array.isArray(value)` is true only for an array, never for null or undefined.
function isArrayExclusions(
  call: CallExpression,
  truthy: boolean,
  subject: GuardSubject,
  sourceFile: SourceFile,
): number {
  const callee = call.expression;
  const isArrayCall =
    ts.isPropertyAccessExpression(callee) &&
    isUnshadowedGlobal(callee.expression, 'Array', subject.checker) &&
    callee.name.text === 'isArray';
  const [argument] = call.arguments;
  if (!truthy || !isArrayCall || !argument) return 0;
  return matchesSubject(withoutParentheses(argument), subject, sourceFile) ? nullish : 0;
}

function comparisonExclusions(
  value: BinaryExpression,
  truthy: boolean,
  subject: GuardSubject,
  sourceFile: SourceFile,
): number {
  const kind = value.operatorToken.kind;
  const loose = kind === (truthy ? ts.SyntaxKind.ExclamationEqualsToken : ts.SyntaxKind.EqualsEqualsToken);
  if (!loose && kind !== (truthy ? ts.SyntaxKind.ExclamationEqualsEqualsToken : ts.SyntaxKind.EqualsEqualsEqualsToken))
    return 0;
  const left = withoutParentheses(value.left);
  const right = withoutParentheses(value.right);
  const compared = matchesSubject(left, subject, sourceFile)
    ? right
    : matchesSubject(right, subject, sourceFile)
      ? left
      : undefined;
  if (!compared) return 0;
  if (compared.kind === ts.SyntaxKind.NullKeyword) return loose ? nullish : ts.TypeFlags.Null;
  if (isUnshadowedGlobal(compared, 'undefined', subject.checker)) return loose ? nullish : ts.TypeFlags.Undefined;
  return 0;
}

function provesPresence(
  expression: Expression,
  truthy: boolean,
  subject: GuardSubject,
  sourceFile: SourceFile,
): boolean {
  return excludedNullish(expression, truthy, subject, sourceFile) === nullish;
}

export function exitsEarly(statement: Statement): boolean {
  if (ts.isBlock(statement)) return statement.statements.some(exitsEarly);
  if (ts.isTryStatement(statement))
    return (
      (!!statement.finallyBlock && exitsEarly(statement.finallyBlock)) ||
      (exitsEarly(statement.tryBlock) && (!statement.catchClause || exitsEarly(statement.catchClause.block)))
    );
  if (ts.isIfStatement(statement))
    return !!statement.elseStatement && exitsEarly(statement.thenStatement) && exitsEarly(statement.elseStatement);
  return (
    ts.isReturnStatement(statement) ||
    ts.isThrowStatement(statement) ||
    ts.isBreakStatement(statement) ||
    ts.isContinueStatement(statement)
  );
}

// `assert(x)`, `invariant(x)` and `assert.ok(x)` throw when the check fails.
function assertionCall(statement: Statement): CallExpression | undefined {
  if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) return;
  const callee = statement.expression.expression;
  if (ts.isIdentifier(callee) && assertionFunctions.has(callee.text)) return statement.expression;
  const isAssertOk =
    ts.isPropertyAccessExpression(callee) && identifierNamed(callee.expression, 'assert') && callee.name.text === 'ok';
  return isAssertOk ? statement.expression : undefined;
}

// Writes the subject itself (`user = {}`), or for a lookup stores under its key (`map.set(key, value)`).
function setsSubject(node: Node, subject: GuardSubject, sourceFile: SourceFile): boolean {
  if (ts.isBinaryExpression(node))
    return node.operatorToken.kind === ts.SyntaxKind.EqualsToken && matchesSubject(node.left, subject, sourceFile);
  if (!ts.isCallExpression(node) || !subject.lookup || !ts.isPropertyAccessExpression(node.expression)) return false;
  const callee = node.expression;
  const [key] = node.arguments;
  return (
    callee.name.text === 'set' &&
    key !== undefined &&
    normalized(callee.expression.getText(sourceFile)) === subject.lookup.receiver &&
    normalized(key.getText(sourceFile)) === subject.lookup.keys
  );
}

function establishes(root: Node, subject: GuardSubject, sourceFile: SourceFile): boolean {
  if (ts.isParenthesizedExpression(root)) return establishes(root.expression, subject, sourceFile);
  if (ts.isBlock(root)) return root.statements.some((statement) => establishes(statement, subject, sourceFile));
  if (ts.isIfStatement(root))
    return (
      !!root.elseStatement &&
      (exitsEarly(root.thenStatement) || establishes(root.thenStatement, subject, sourceFile)) &&
      (exitsEarly(root.elseStatement) || establishes(root.elseStatement, subject, sourceFile))
    );
  if (ts.isExpressionStatement(root)) return setsSubject(root.expression, subject, sourceFile);
  return setsSubject(root, subject, sourceFile);
}

// An early exit, or the get-or-create idiom `if (!map.has(key)) map.set(key, value)`.
function ifGuards(statement: IfStatement, subject: GuardSubject, sourceFile: SourceFile): boolean {
  return (
    (provesPresence(statement.expression, false, subject, sourceFile) &&
      (exitsEarly(statement.thenStatement) || establishes(statement.thenStatement, subject, sourceFile))) ||
    (!!statement.elseStatement &&
      provesPresence(statement.expression, true, subject, sourceFile) &&
      (exitsEarly(statement.elseStatement) || establishes(statement.elseStatement, subject, sourceFile)))
  );
}

// `cache.get(key) || cache.set(key, value)` and `req.body.user ??= {}` leave the subject present.
function fallbackEstablishes(expression: Expression, subject: GuardSubject, sourceFile: SourceFile): boolean {
  const value = withoutParentheses(expression);
  if (!ts.isBinaryExpression(value)) return false;
  const kind = value.operatorToken.kind;
  if (kind === ts.SyntaxKind.QuestionQuestionEqualsToken || kind === ts.SyntaxKind.BarBarEqualsToken)
    return matchesSubject(withoutParentheses(value.left), subject, sourceFile);
  const isFallback = kind === ts.SyntaxKind.BarBarToken || kind === ts.SyntaxKind.QuestionQuestionToken;
  return (
    isFallback &&
    matchesSubject(withoutParentheses(value.left), subject, sourceFile) &&
    establishes(value.right, subject, sourceFile)
  );
}

function guardsLater(statement: Statement, subject: GuardSubject, sourceFile: SourceFile): boolean {
  if (ts.isIfStatement(statement)) return ifGuards(statement, subject, sourceFile);
  if (ts.isExpressionStatement(statement) && fallbackEstablishes(statement.expression, subject, sourceFile))
    return true;
  const assertion = assertionCall(statement);
  return assertion?.arguments[0] !== undefined && provesPresence(assertion.arguments[0], true, subject, sourceFile);
}

function precedingStatementGuards(parent: Node, child: Node, subject: GuardSubject, sourceFile: SourceFile): boolean {
  if (!ts.isBlock(parent) && !ts.isSourceFile(parent) && !ts.isCaseClause(parent) && !ts.isDefaultClause(parent))
    return false;
  const index = parent.statements.findIndex((statement: Statement) => statement === child);
  return parent.statements
    .slice(0, Math.max(index, 0))
    .some((statement: Statement) => guardsLater(statement, subject, sourceFile));
}

// Whether `child`, one step below `parent`, only runs when the surrounding condition has looked at
// the subject.
function conditionGuards(parent: Node, child: Node, subject: GuardSubject, sourceFile: SourceFile): boolean {
  if (ts.isIfStatement(parent) && child !== parent.expression)
    return provesPresence(parent.expression, child === parent.thenStatement, subject, sourceFile);
  if (ts.isConditionalExpression(parent) && child !== parent.condition)
    return provesPresence(parent.condition, child === parent.whenTrue, subject, sourceFile);
  if (ts.isWhileStatement(parent) && child === parent.statement)
    return provesPresence(parent.expression, true, subject, sourceFile);
  if (!ts.isBinaryExpression(parent) || child !== parent.right) return false;
  const kind = parent.operatorToken.kind;
  if (kind === ts.SyntaxKind.AmpersandAmpersandToken || kind === ts.SyntaxKind.BarBarToken)
    return provesPresence(parent.left, kind === ts.SyntaxKind.AmpersandAmpersandToken, subject, sourceFile);
  return false;
}

function isCaughtBy(parent: Node, child: Node): boolean {
  return ts.isTryStatement(parent) && parent.tryBlock === child && parent.catchClause !== undefined;
}

// An enclosing try/catch (inside the same function), an enclosing condition that checks the subject, or an
// earlier `if (!subject) return` keeps absent data from reaching the read. For a const alias such as
// `const user = res.data.me`, a guard on `res.data.me` around the declaration covers the alias too.
export function isGuarded(
  read: Node,
  subject: Expression,
  sourceFile: SourceFile,
  checker: CheckerAdapter,
  aliasDepth = 0,
): boolean {
  const guardSubject = { ...guardSubjectOf(subject, sourceFile), checker };
  let insideSameFunction = true;
  for (let child: Node = read, parent = read.parent; parent; child = parent, parent = parent.parent) {
    if (insideSameFunction && isCaughtBy(parent, child)) return true;
    if (conditionGuards(parent, child, guardSubject, sourceFile)) return true;
    if (precedingStatementGuards(parent, child, guardSubject, sourceFile)) return true;
    if (ts.isFunctionLike(parent)) insideSameFunction = false;
  }
  const alias = withoutParentheses(subject);
  if (aliasDepth >= MAX_ALIAS_DEPTH || !ts.isIdentifier(alias)) return false;
  const initializer = constInitializer(alias, checker);
  return initializer !== undefined && isGuarded(initializer, initializer, sourceFile, checker, aliasDepth + 1);
}

// Guards that leave a value no room for injected text before it is used: an anchored closed regex,
// a literal allowlist, equality with a literal, `typeof value === 'number'`,
// `Number.isInteger(value)`, or a `switch` case over literals. Every guard is recognised from
// project syntax, so it applies the same with or without types.
import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { mayBeThenableType } from '../../shared/analysis/thenable-type.js';
import { literalListValues, staticAccessPath, stringConversionOperand } from '../pg-identifier-guards.js';
import { filenameValidation, excludedFilenameParts, excludesFilenamePart } from './filename-guard.js';
import { sinkValidation } from './sink-alphabets.js';
import { guardBoundary } from './guard-boundary.js';
import { isPathRewritten, isReassigned } from './path-rewrites.js';
import { alwaysOverwrites, assignmentsTo, fieldWritesTo, stableDeclarationKind } from './assignment-index.js';
import type { FieldWrite } from './assignment-index.js';
import type {
  CallExpression,
  CaseClause,
  ConditionalExpression,
  Expression,
  Identifier,
  Node,
  Statement,
  SyntaxKind,
} from 'typescript';
import type { CheckerAdapter, SinkKind, SymbolAdapter } from '../../shared/types.js';
import type { EvidenceTest, SubjectTest } from '../types/condition-guards.js';
import type { ValidatorResult } from '../../shared/project-models.js';

const scalarTypeofResults = new Set(['number', 'boolean', 'bigint']);
const numberChecks = new Set(['isInteger', 'isSafeInteger', 'isFinite']);

type ConditionTest = (condition: Expression) => boolean;

/**
 * What a guard needs to recognise the protected value; `filename` is set when the value is used as
 * a file name, and `sinkKind` names the sink whose syntax the value must not carry.
 */
interface Guard {
  name: string;
  checker: CheckerAdapter;
  isSubject: SubjectTest;
  filename?: boolean;
  sinkKind?: SinkKind;
}

function isLiteral(node: Expression) {
  const value = unwrapExpression(node);
  return (
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    (ts.isPrefixUnaryExpression(value) &&
      value.operator === ts.SyntaxKind.MinusToken &&
      ts.isNumericLiteral(value.operand))
  );
}

function equalityKind(operator: SyntaxKind): 'equal' | 'unequal' | undefined {
  if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken) return 'equal';
  if (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken) return 'unequal';
}

// The guarded value is `root[.path]`, or `String(root[.path])`, and nothing else.
function createSubject(symbol: SymbolAdapter, path: readonly string[], checker: CheckerAdapter): SubjectTest {
  return (node) => {
    const value = unwrapExpression(stringConversionOperand(node, checker) ?? node);
    const access = staticAccessPath(value);
    if (!access || access.path.length !== path.length) return false;
    if (checker.getSymbolAtLocation(access.root) !== symbol) return false;
    return access.path.every((segment, index) => segment === path[index]);
  };
}

// `value === 'asc'` or `typeof value === 'number'` (either operand order): 'equal' or 'unequal'
// when the comparison pins the value to a scalar, otherwise undefined.
function pinningComparison(condition: Expression, isSubject: SubjectTest): 'equal' | 'unequal' | undefined {
  if (!ts.isBinaryExpression(condition)) return;
  const kind = equalityKind(condition.operatorToken.kind);
  if (!kind) return;
  for (const [operand, other] of [
    [condition.left, condition.right],
    [condition.right, condition.left],
  ]) {
    if (isSubject(operand) && isLiteral(other)) return kind;
    const typeOf = unwrapExpression(operand);
    const result = unwrapExpression(other);
    if (
      ts.isTypeOfExpression(typeOf) &&
      isSubject(typeOf.expression) &&
      ts.isStringLiteralLike(result) &&
      scalarTypeofResults.has(result.text)
    )
      return kind;
  }
}

// A name no project code declares: it is the runtime built-in, or has no declaration without types.
// A local `const Number = ...` or `parseInt` function can return anything, so it earns no credit.
function isBuiltinReference(identifier: Identifier, checker: CheckerAdapter) {
  const declarations = checker.getSymbolAtLocation(identifier)?.declarations;
  return !declarations || declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile);
}

function isNumberCheck(condition: Expression, isSubject: SubjectTest, checker: CheckerAdapter) {
  if (!ts.isCallExpression(condition) || condition.arguments.length !== 1 || !isSubject(condition.arguments[0]))
    return false;
  const callee = unwrapExpression(condition.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'Number' &&
    numberChecks.has(callee.name.text) &&
    isBuiltinReference(callee.expression, checker)
  );
}

// `ALLOWED.includes(value)`: the call checks the guarded binding itself, not another one that
// shares its name.
function checksSubject(condition: Expression, isSubject: SubjectTest) {
  const call = ts.skipOuterExpressions(condition);
  return ts.isCallExpression(call) && call.arguments.length === 1 && isSubject(call.arguments[0]);
}

// When `condition` is true, the value is safe.
function confirms(node: Expression, guard: Guard): boolean {
  const condition = unwrapExpression(node);
  if (ts.isBinaryExpression(condition)) {
    const operator = condition.operatorToken.kind;
    if (operator === ts.SyntaxKind.AmpersandAmpersandToken)
      return confirms(condition.left, guard) || confirms(condition.right, guard);
    if (operator === ts.SyntaxKind.BarBarToken)
      return confirms(condition.left, guard) && confirms(condition.right, guard);
    return pinningComparison(condition, guard.isSubject) === 'equal';
  }
  if (ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken)
    return rejects(condition.operand, guard);
  if (guard.filename) {
    // A pattern that is not a filename shape can still close the value for the sink: a class with no
    // path separator (see sink-alphabets), so only a confirmed filename returns early.
    if (filenameValidation(condition, guard.isSubject, guard.checker)) return true;
  }
  return (
    isNumberCheck(condition, guard.isSubject, guard.checker) ||
    (checksSubject(condition, guard.isSubject) && sinkValidation(condition, guard.name, guard.sinkKind, guard.checker))
  );
}

// When `condition` is false, the value is safe.
function rejects(node: Expression, guard: Guard): boolean {
  const condition = unwrapExpression(node);
  if (ts.isBinaryExpression(condition)) {
    const operator = condition.operatorToken.kind;
    if (operator === ts.SyntaxKind.BarBarToken)
      return rejects(condition.left, guard) || rejects(condition.right, guard);
    if (operator === ts.SyntaxKind.AmpersandAmpersandToken)
      return rejects(condition.left, guard) && rejects(condition.right, guard);
    return pinningComparison(condition, guard.isSubject) === 'unequal';
  }
  if (ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken)
    return confirms(condition.operand, guard);
  return false;
}

function exits(statement: Statement): boolean {
  if (
    ts.isReturnStatement(statement) ||
    ts.isThrowStatement(statement) ||
    ts.isBreakStatement(statement) ||
    ts.isContinueStatement(statement)
  )
    return true;
  if (!ts.isBlock(statement)) return false;
  const lastStatement = statement.statements.at(-1);
  return lastStatement !== undefined && exits(lastStatement);
}

function precedingGuard(statements: readonly Statement[], child: Node, rejected: ConditionTest) {
  return statements
    .slice(
      0,
      statements.findIndex((statement) => statement === child),
    )
    .some(
      (statement: Statement) =>
        ts.isIfStatement(statement) &&
        !statement.elseStatement &&
        exits(statement.thenStatement) &&
        rejected(statement.expression),
    );
}

// `case 'a': case 'b': use(value)` in `switch (value)`: every clause that can reach this one is a
// literal case.
function literalCase(clause: CaseClause, guard: Guard) {
  const switchStatement = clause.parent.parent;
  if (!guard.isSubject(switchStatement.expression)) return false;
  const clauses = clause.parent.clauses;
  for (let index = clauses.indexOf(clause); index >= 0; index--) {
    const current = clauses[index];
    if (!ts.isCaseClause(current) || !isLiteral(current.expression)) return false;
    const previous = clauses[index - 1];
    const previousLast = previous?.statements.at(-1);
    if (!previous || (previousLast && exits(previousLast))) return true;
  }
  return true;
}

function guardedBy(child: Node, parent: Node, accepted: ConditionTest, rejected: ConditionTest): boolean {
  if (ts.isIfStatement(parent)) {
    if (parent.thenStatement === child) return accepted(parent.expression);
    if (parent.elseStatement === child) return rejected(parent.expression);
  }
  if (ts.isConditionalExpression(parent)) {
    if (parent.whenTrue === child) return accepted(parent.condition);
    if (parent.whenFalse === child) return rejected(parent.condition);
  }
  if (ts.isBinaryExpression(parent) && parent.right === child) {
    if (parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken) return accepted(parent.left);
    if (parent.operatorToken.kind === ts.SyntaxKind.BarBarToken) return rejected(parent.left);
  }
  return ts.isBlock(parent) && precedingGuard(parent.statements, child, rejected);
}

function isPathRewrittenBetween(subject: Expression, guard: Node, use: Node, checker: CheckerAdapter): boolean {
  const access = staticAccessPath(subject);
  const symbol = access && checker.getSymbolAtLocation(access.root);
  if (!access || !symbol || guard.end >= use.pos) return false;
  const scope = ts.findAncestor(use, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!scope) return false;
  return isPathRewritten(scope, symbol, access.path, checker, { range: { start: guard.end, end: use.pos } });
}

// The use of `subject` runs only after a guard pinned its value, and the value is not rewritten
// in the function.
function isGuardedUse(
  subject: Expression,
  use: Node,
  checker: CheckerAdapter,
  filename?: boolean,
  sinkKind?: SinkKind,
): boolean {
  const access = staticAccessPath(subject);
  if (!access) return false;
  const symbol = checker.getSymbolAtLocation(access.root);
  const declaration = symbol?.valueDeclaration;
  const kind = declaration && stableDeclarationKind(declaration);
  if (!symbol || !declaration || !kind) return false;
  const fn = ts.findAncestor(use, ts.isFunctionLike);
  const body = fn && 'body' in fn ? fn.body : undefined;
  if (!fn || !body) return false;
  const boundary = guardBoundary(declaration, fn);
  const guard: Guard = {
    name: access.path.length ? `${access.root.text}.${access.path.join('.')}` : access.root.text,
    checker,
    isSubject: createSubject(symbol, access.path, checker),
    filename,
    sinkKind,
  };
  // The guard is looked for first: the rewrite checks walk the whole function, and most uses have
  // no guard.
  const holds = (guardScope: Node | undefined) => {
    // A sibling closure may mutate a captured object between the guard and the use.
    const scope = ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
    return (
      !!scope &&
      (kind === 'fixed' || !isReassigned(scope, symbol, checker)) &&
      !isPathRewritten(scope, symbol, access.path, checker, { callback: guardScope })
    );
  };
  for (let child = use, parent = use.parent; parent && child !== boundary; child = parent, parent = parent.parent) {
    if (
      (ts.isCaseClause(parent) && literalCase(parent, guard)) ||
      guardedBy(
        child,
        parent,
        (node) => confirms(node, guard),
        (node) => rejects(node, guard),
      )
    ) {
      return holds(ts.findAncestor(parent, ts.isFunctionLike));
    }
  }
  if (
    filename &&
    excludedFilenameParts.every((part) =>
      isGuardedByCondition(use, (condition, truth) => excludesFilenamePart(condition, truth, part, guard.isSubject)),
    )
  )
    return holds(undefined);
  return false;
}

function impliesEvidence(node: Expression, truth: boolean, evidence: EvidenceTest): boolean {
  const condition = unwrapExpression(node);
  if (ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken)
    return impliesEvidence(condition.operand, !truth, evidence);
  if (ts.isBinaryExpression(condition)) {
    const operator = condition.operatorToken.kind;
    if (operator === ts.SyntaxKind.AmpersandAmpersandToken || operator === ts.SyntaxKind.BarBarToken) {
      const left = impliesEvidence(condition.left, truth, evidence);
      const right = impliesEvidence(condition.right, truth, evidence);
      return truth === (operator === ts.SyntaxKind.AmpersandAmpersandToken) ? left || right : left && right;
    }
  }
  return evidence(condition, truth);
}

// Only credit conditions whose truth follows from reaching the use in this function invocation.
function isGuardedByCondition(use: Node, evidence: EvidenceTest): boolean {
  const accepted = (node: Expression) => impliesEvidence(node, true, evidence);
  const rejected = (node: Expression) => impliesEvidence(node, false, evidence);
  for (
    let child = use, parent = use.parent;
    parent && !ts.isFunctionLike(child);
    child = parent, parent = parent.parent
  ) {
    if (guardedBy(child, parent, accepted, rejected)) return true;
  }
  return false;
}

/**
 * The result a project-declared validator returns for a safe argument at `argumentIndex`: true,
 * false, or 'returns' when it throws on an unsafe one. Undefined when `call` is not such a validator.
 */
type DeclaredValidatorResult = (call: CallExpression, argumentIndex: number) => ValidatorResult | undefined;

// `isAllowed(value)` or `await isAllowed(value)`: the call and every run-time position the guarded value takes in it.
function callOnSubject(node: Expression, isSubject: SubjectTest) {
  let call = unwrapExpression(node);
  if (ts.isAwaitExpression(call)) call = unwrapExpression(call.expression);
  if (!ts.isCallExpression(call)) return;
  const argumentIndexes = subjectPositions(call, isSubject);
  return argumentIndexes.length ? { call, argumentIndexes } : undefined;
}

// A spread of an array literal moves the arguments after it by its length; a spread of any other value hides
// which position every later argument takes, so none of them counts.
function subjectPositions(call: CallExpression, isSubject: SubjectTest): number[] {
  const positions: number[] = [];
  let position = 0;
  for (const argument of call.arguments) {
    if (ts.isSpreadElement(argument)) {
      const spread = unwrapExpression(argument.expression);
      if (!ts.isArrayLiteralExpression(spread) || spread.elements.some(ts.isSpreadElement)) return positions;
      position += spread.elements.length;
      continue;
    }
    if (isSubject(argument)) positions.push(position);
    position++;
  }
  return positions;
}

function validatorResultAt(
  checked: { call: CallExpression; argumentIndexes: readonly number[] },
  validatorResult: DeclaredValidatorResult,
  expected: ValidatorResult,
) {
  return checked.argumentIndexes.some((argumentIndex) => validatorResult(checked.call, argumentIndex) === expected);
}

// `assertAllowed(value); use(value)`: an earlier statement of a block around the use, which runs
// before it and leaves the function by throwing when the value is rejected.
function assertingValidatorCall(use: Node, isSubject: SubjectTest, validatorResult: DeclaredValidatorResult) {
  for (
    let child = use, parent = use.parent;
    parent && !ts.isFunctionLike(child);
    child = parent, parent = parent.parent
  ) {
    if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) continue;
    for (const statement of parent.statements) {
      if (statement === child) break;
      if (!ts.isExpressionStatement(statement)) continue;
      const checked = callOnSubject(statement.expression, isSubject);
      if (checked && validatorResultAt(checked, validatorResult, 'returns')) return checked.call;
    }
  }
}

// A condition can hold several validator calls, and only some of them decide whether the use runs,
// so each candidate is confirmed on its own before it is named as the guard.
function conditionValidatorCall(use: Node, isSubject: SubjectTest, validatorResult: DeclaredValidatorResult) {
  const candidates = new Set<CallExpression>();
  const accepts = (only?: CallExpression): EvidenceTest => {
    return (condition, truth) => {
      const checked = callOnSubject(condition, isSubject);
      if (!checked || (only && checked.call !== only)) return false;
      if (!validatorResultAt(checked, validatorResult, truth)) return false;
      candidates.add(checked.call);
      return true;
    };
  };
  if (!isGuardedByCondition(use, accepts())) return;
  return [...candidates].find((candidate) => isGuardedByCondition(use, accepts(candidate)));
}

// A promise that is not awaited is always truthy and rejects only after the code has moved on, so
// a validator that returns one, even only sometimes, has checked nothing by the time the value is used.
function isPendingResult(call: CallExpression, checker: CheckerAdapter): boolean {
  if (!mayBeThenableType(checker.getTypeAtLocation(call), checker)) return false;
  let outer: Node = call.parent;
  while (ts.isParenthesizedExpression(outer)) outer = outer.parent;
  return !ts.isAwaitExpression(outer);
}

/**
 * The call to a project-declared validator that the use of `subject` runs behind: a condition that
 * must hold (`if (!isAllowed(value)) return`), or an earlier asserting statement. As with the built-in
 * guards, the value must not be rewritten in the function.
 */
function declaredValidatorGuard(
  subject: Expression,
  use: Node,
  checker: CheckerAdapter,
  validatorResult: DeclaredValidatorResult,
): CallExpression | undefined {
  const access = staticAccessPath(subject);
  if (!access) return;
  const symbol = checker.getSymbolAtLocation(access.root);
  const declaration = symbol?.valueDeclaration;
  const kind = declaration && stableDeclarationKind(declaration);
  if (!symbol || !declaration || !kind) return;
  const isSubject = createSubject(symbol, access.path, checker);
  const settledResult: DeclaredValidatorResult = (call, argumentIndex) =>
    isPendingResult(call, checker) ? undefined : validatorResult(call, argumentIndex);
  const guard =
    assertingValidatorCall(use, isSubject, settledResult) ?? conditionValidatorCall(use, isSubject, settledResult);
  if (!guard) return;
  const scope = ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  const unchanged =
    !!scope &&
    (kind === 'fixed' || !isReassigned(scope, symbol, checker)) &&
    !isPathRewritten(scope, symbol, access.path, checker, { callback: ts.findAncestor(guard, ts.isFunctionLike) });
  return unchanged ? guard : undefined;
}

function samePureExpression(left: Expression, right: Expression, checker: CheckerAdapter): boolean {
  const a = ts.skipOuterExpressions(left);
  const b = ts.skipOuterExpressions(right);
  if (a.kind !== b.kind) return false;
  if (ts.isIdentifier(a) && ts.isIdentifier(b))
    return a.text === b.text && checker.getSymbolAtLocation(a) === checker.getSymbolAtLocation(b);
  if (ts.isStringLiteralLike(a) && ts.isStringLiteralLike(b)) return a.text === b.text;
  if (ts.isNumericLiteral(a) && ts.isNumericLiteral(b)) return a.text === b.text;
  if (ts.isPrefixUnaryExpression(a) && ts.isPrefixUnaryExpression(b))
    return a.operator === b.operator && samePureExpression(a.operand, b.operand, checker);
  if (ts.isPropertyAccessExpression(a) && ts.isPropertyAccessExpression(b))
    return a.name.text === b.name.text && samePureExpression(a.expression, b.expression, checker);
  if (ts.isElementAccessExpression(a) && ts.isElementAccessExpression(b))
    return (
      samePureExpression(a.expression, b.expression, checker) &&
      samePureExpression(a.argumentExpression, b.argumentExpression, checker)
    );
  if (ts.isCallExpression(a) && ts.isCallExpression(b))
    return (
      !a.questionDotToken &&
      !b.questionDotToken &&
      a.arguments.length === b.arguments.length &&
      samePureExpression(a.expression, b.expression, checker) &&
      a.arguments.every((argument, index) => samePureExpression(argument, b.arguments[index], checker))
    );
  return (
    a.kind === ts.SyntaxKind.ThisKeyword ||
    a.kind === ts.SyntaxKind.TrueKeyword ||
    a.kind === ts.SyntaxKind.FalseKeyword ||
    a.kind === ts.SyntaxKind.NullKeyword
  );
}

// `ALLOWED.includes(expr) ? expr : fallback` (or `!ALLOWED.includes(expr) ? fallback : expr`):
// the allowlisted branch can only hold one of the literal strings.
function conditionalAllowlistBranches(
  expression: ConditionalExpression,
  checker: CheckerAdapter,
  sinkKind?: SinkKind,
): readonly Expression[] {
  const allBranches = [expression.whenTrue, expression.whenFalse];
  let condition = unwrapExpression(expression.condition);
  let negated = false;
  if (ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken) {
    negated = true;
    condition = unwrapExpression(condition.operand);
  }
  if (!ts.isCallExpression(condition) || condition.arguments.length !== 1) return allBranches;
  const callee = unwrapExpression(condition.expression);
  if (!ts.isPropertyAccessExpression(callee) || !['includes', 'has'].includes(callee.name.text)) return allBranches;
  const values = literalListValues(callee.expression, checker);
  if (!values) return allBranches;
  if (sinkKind === 'path' && values.some((item) => !item || item === '.' || /[/\\\0]|\.\./.test(item))) {
    return allBranches;
  }
  const guardedBranch = negated ? expression.whenFalse : expression.whenTrue;
  if (!samePureExpression(condition.arguments[0], guardedBranch, checker)) return allBranches;
  return [negated ? expression.whenTrue : expression.whenFalse];
}

export {
  conditionalAllowlistBranches,
  declaredValidatorGuard,
  isBuiltinReference,
  isGuardedUse,
  isGuardedByCondition,
  isPathRewrittenBetween,
  isReassigned,
  assignmentsTo,
  fieldWritesTo,
  alwaysOverwrites,
};
export type { DeclaredValidatorResult, FieldWrite };

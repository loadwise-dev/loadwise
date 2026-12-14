// Guards that leave a value no room for injected text before it is used: an anchored closed regex,
// a literal allowlist, equality with a literal, `typeof value === 'number'`,
// `Number.isInteger(value)`, or a `switch` case over literals. Every guard is recognised from
// project syntax, so it applies the same with or without types.
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { literalListValues, staticAccessPath, stringConversionOperand } from '../pg-identifier-guards.js';
import { filenameValidation, excludedFilenameParts, excludesFilenamePart } from './filename-guard.js';
import { sinkValidation } from './sink-alphabets.js';
import { guardBoundary } from './guard-boundary.js';
import type {
  BinaryExpression,
  CaseClause,
  ConditionalExpression,
  Expression,
  Identifier,
  Node,
  Statement,
  SyntaxKind,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, SinkKind, SymbolAdapter } from '../../shared/types.js';
import type { EvidenceTest, SubjectTest } from '../types/condition-guards.js';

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
  if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken)
    return 'equal';
  if (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsToken)
    return 'unequal';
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

// `before` limits the check to writes that already happened at that source position, so a later reassignment does
// not change what an earlier use denotes.
function isReassigned(
  scope: Node,
  symbol: SymbolAdapter,
  checker: CheckerAdapter,
  properties = false,
  before?: number,
): boolean {
  function isSubject(node: Expression) {
    let value = unwrapExpression(node);
    while (properties && (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))) {
      value = unwrapExpression(value.expression);
    }
    return ts.isIdentifier(value) && checker.getSymbolAtLocation(value) === symbol;
  }
  return !!(function visit(node: Node): boolean | undefined {
    if (before !== undefined && node.pos >= before) return;
    if (ts.isIdentifier(node) && node.text === symbol.name && ts.isAssignmentTarget(node)) {
      const assigned = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node);
      if (assigned === symbol) return true;
    }
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
      isSubject(node.left)
    )
      return true;
    if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      isSubject(node.operand)
    )
      return true;
    return ts.forEachChild(node, visit);
  })(scope);
}

// Writes that can store the right-hand value in the variable.
const valueAssignmentOperators = syntaxKindSet(() => [
  ts.SyntaxKind.EqualsToken,
  ts.SyntaxKind.PlusEqualsToken,
  ts.SyntaxKind.BarBarEqualsToken,
  ts.SyntaxKind.QuestionQuestionEqualsToken,
  ts.SyntaxKind.AmpersandAmpersandEqualsToken,
]);

const assignmentIndexes = new WeakMap<CheckerAdapter, WeakMap<Node, Map<Node, BinaryExpression[]>>>();

// The `=`, `+=`, `||=`, `??=` and `&&=` writes to `declaration` inside `scope`, in source order. The
// writes of a scope are indexed once per checker, so resolving each `let` of a long function or
// module does not walk the whole scope again.
function assignmentsTo(declaration: Node, scope: Node, checker: CheckerAdapter): BinaryExpression[] {
  let byScope = assignmentIndexes.get(checker);
  if (!byScope) assignmentIndexes.set(checker, (byScope = new WeakMap()));
  let byDeclaration = byScope.get(scope);
  if (!byDeclaration) {
    byDeclaration = new Map();
    const writes = byDeclaration;
    (function visit(node: Node): void {
      if (
        ts.isBinaryExpression(node) &&
        valueAssignmentOperators.has(node.operatorToken.kind) &&
        ts.isIdentifier(node.left)
      ) {
        const symbol = checker.getSymbolAtLocation(node.left);
        const written = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
        if (written && !writes.has(written)) writes.set(written, []);
        if (written) writes.get(written)?.push(node);
      }
      ts.forEachChild(node, visit);
    })(scope);
    byScope.set(scope, byDeclaration);
  }
  return byDeclaration.get(declaration) ?? [];
}

/** A write to one field of an object binding; `name` is undefined for a computed key. */
interface FieldWrite {
  path: (string | undefined)[];
  assignment: BinaryExpression;
}

const fieldWriteIndexes = new WeakMap<CheckerAdapter, WeakMap<Node, Map<Node, FieldWrite[]>>>();

function writtenFieldName(target: Expression): string | undefined {
  if (ts.isPropertyAccessExpression(target)) return target.name.text;
  if (!ts.isElementAccessExpression(target)) return;
  const key = ts.skipOuterExpressions(target.argumentExpression);
  return ts.isStringLiteralLike(key) || ts.isNumericLiteral(key) ? key.text : undefined;
}

// The `object.field = value` and `object['field'] = value` writes (also `+=`, `||=`, `??=`, `&&=`)
// to fields of `declaration` inside `scope`, in source order. `const` pins only the binding, so a
// literal initializer is not the whole value once a field is written. Indexed once per scope, as
// `assignmentsTo` is.
function fieldWritesTo(declaration: Node, scope: Node, checker: CheckerAdapter): FieldWrite[] {
  let byScope = fieldWriteIndexes.get(checker);
  if (!byScope) fieldWriteIndexes.set(checker, (byScope = new WeakMap()));
  let byDeclaration = byScope.get(scope);
  if (!byDeclaration) {
    byDeclaration = new Map();
    const writes = byDeclaration;
    (function visit(node: Node): void {
      if (
        ts.isBinaryExpression(node) &&
        valueAssignmentOperators.has(node.operatorToken.kind) &&
        (ts.isPropertyAccessExpression(node.left) || ts.isElementAccessExpression(node.left))
      ) {
        const path = [writtenFieldName(node.left)];
        let object = ts.skipOuterExpressions(node.left.expression);
        while (ts.isPropertyAccessExpression(object) || ts.isElementAccessExpression(object)) {
          path.unshift(writtenFieldName(object));
          object = ts.skipOuterExpressions(object.expression);
        }
        const symbol = ts.isIdentifier(object) ? checker.getSymbolAtLocation(object) : undefined;
        const written = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
        if (written && !writes.has(written)) writes.set(written, []);
        if (written) writes.get(written)?.push({ path, assignment: node });
      }
      ts.forEachChild(node, visit);
    })(scope);
    byScope.set(scope, byDeclaration);
  }
  return byDeclaration.get(declaration) ?? [];
}

// A plain `=` statement in the declaration's own block runs whenever the declaration does. A write
// inside an `if`, a loop or a callback, or a `||=`, may not run, so the field keeps its earlier value.
function alwaysOverwrites(assignment: BinaryExpression, declaration: VariableDeclaration) {
  return (
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isExpressionStatement(assignment.parent) &&
    assignment.parent.parent === declaration.parent.parent.parent
  );
}

// A parameter, a `const`, a `let` with an initializer, or a name destructured from one: 'fixed', or
// 'let' when it is stable only if no write other than its initializer exists.
// A `var` initializer inside a loop rewrites the one function-wide binding, so `var` stays out.
function stableDeclarationKind(declaration: Node): 'fixed' | 'let' | undefined {
  let current: Node = declaration;
  while (ts.isBindingElement(current)) current = current.parent.parent;
  if (ts.isParameter(current)) return 'fixed';
  if (!ts.isVariableDeclaration(current)) return;
  if (hasBitFlag(current.parent.flags, ts.NodeFlags.Const)) return 'fixed';
  return hasBitFlag(current.parent.flags, ts.NodeFlags.Let) && current.initializer ? 'let' : undefined;
}

function isPathPrefix(prefix: readonly string[], full: readonly string[]): boolean {
  return prefix.length <= full.length && prefix.every((segment, index) => segment === full[index]);
}

function accessPathPrefix(
  node: Expression,
): { root: Identifier; path: readonly string[]; hasDynamic: boolean } | undefined {
  const staticPath = staticAccessPath(node);
  if (staticPath) return { ...staticPath, hasDynamic: false };
  let current = unwrapExpression(node);
  const path: string[] = [];
  let hasDynamic = false;
  while (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) {
    if (ts.isPropertyAccessExpression(current)) {
      path.unshift(current.name.text);
    } else {
      const key = ts.skipOuterExpressions(current.argumentExpression);
      if (ts.isStringLiteralLike(key)) path.unshift(key.text);
      else {
        path.length = 0;
        hasDynamic = true;
      }
    }
    current = unwrapExpression(current.expression);
  }
  return ts.isIdentifier(current) ? { root: current, path, hasDynamic } : undefined;
}

function objectLiteralCopiesKey(source: Expression, key: string): boolean {
  const value = unwrapExpression(source);
  if (!ts.isObjectLiteralExpression(value)) return true;
  return value.properties.some((property) => {
    if (ts.isSpreadAssignment(property)) return true;
    const name = property.name;
    if (!name || (!ts.isIdentifier(name) && !ts.isStringLiteralLike(name))) return true;
    return name.text === key;
  });
}

function isObjectAssignTarget(
  node: Node,
  remainingForTarget: (expr: Expression) => readonly string[] | undefined,
): boolean {
  if (!ts.isCallExpression(node) || node.arguments.length < 2) return false;
  const callee = unwrapExpression(node.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.name.text !== 'assign' ||
    !ts.isIdentifier(callee.expression) ||
    callee.expression.text !== 'Object'
  )
    return false;
  const remaining = remainingForTarget(node.arguments[0]);
  if (!remaining) return false;
  if (!remaining.length) return true;
  const targetKey = remaining[0];
  return node.arguments.slice(1).some((arg) => objectLiteralCopiesKey(arg, targetKey));
}

// A direct assignment in the declaring function before an inline callback is created
// precedes its local guard. A sibling function can run later regardless of source order.
function precedesCallback(node: Node, scope: Node, callback: Node | undefined): boolean {
  if (!callback || node.end > callback.pos || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)))
    return false;
  const statement = node.parent;
  return ts.isExpressionStatement(statement) && ts.isBlock(statement.parent) && statement.parent.parent === scope;
}

function isPathRewritten(
  scope: Node,
  symbol: SymbolAdapter,
  path: readonly string[],
  checker: CheckerAdapter,
  { range, callback }: { range?: { start: number; end: number }; callback?: Node },
): boolean {
  if (!path.length && !range) return isReassigned(scope, symbol, checker);
  const aliases = new Map<SymbolAdapter, readonly string[]>();
  (function collectAliases(node: Node): void {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      const rhs = staticAccessPath(unwrapExpression(node.initializer));
      if (
        rhs &&
        rhs.path.length < path.length &&
        checker.getSymbolAtLocation(rhs.root) === symbol &&
        isPathPrefix(rhs.path, path)
      ) {
        const aliasSymbol = checker.getSymbolAtLocation(node.name);
        if (aliasSymbol) aliases.set(aliasSymbol, path.slice(rhs.path.length));
      }
    }
    ts.forEachChild(node, collectAliases);
  })(scope);

  const remainingForTarget = (expr: Expression): readonly string[] | undefined => {
    const access = accessPathPrefix(unwrapExpression(expr));
    if (!access) return;
    const rootSymbol = checker.getSymbolAtLocation(access.root);
    if (!rootSymbol) return;
    const targetPath = rootSymbol === symbol ? path : aliases.get(rootSymbol);
    if (!targetPath) return;
    if (rootSymbol !== symbol && access.path.length === 0 && !access.hasDynamic) return;
    if (access.hasDynamic) {
      return access.path.length < targetPath.length && isPathPrefix(access.path, targetPath) ? [] : undefined;
    }
    return isPathPrefix(access.path, targetPath) ? targetPath.slice(access.path.length) : undefined;
  };

  const matchesGuardedPrefix = (expr: Expression): boolean =>
    remainingForTarget(expr) !== undefined && !precedesCallback(expr.parent, scope, callback);

  return !!(function visit(node: Node): boolean | undefined {
    if (range && (node.end <= range.start || node.pos >= range.end)) return;
    if (range && (node.pos < range.start || node.end > range.end)) return ts.forEachChild(node, visit);
    if (
      range &&
      (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
      ts.isAssignmentTarget(node) &&
      matchesGuardedPrefix(node)
    )
      return true;
    if (ts.isIdentifier(node) && ts.isAssignmentTarget(node)) {
      const assigned = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node);
      if (assigned === symbol) return true;
    }
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
      matchesGuardedPrefix(node.left)
    )
      return true;
    if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken) &&
      matchesGuardedPrefix(node.operand)
    )
      return true;
    if (path.length && isObjectAssignTarget(node, remainingForTarget)) return true;
    return ts.forEachChild(node, visit);
  })(scope);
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
  isBuiltinReference,
  isGuardedUse,
  isGuardedByCondition,
  isPathRewrittenBetween,
  isReassigned,
  assignmentsTo,
  fieldWritesTo,
  alwaysOverwrites,
};
export type { FieldWrite };

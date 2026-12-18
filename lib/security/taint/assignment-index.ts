// Indexes of the writes to a variable and to its fields inside a scope, shared by the guard and
// provenance analyses so each scope is walked once per checker.
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import type { BinaryExpression, Expression, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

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

export { alwaysOverwrites, assignmentsTo, fieldWritesTo, stableDeclarationKind };
export type { FieldWrite };

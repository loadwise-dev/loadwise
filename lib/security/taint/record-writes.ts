// Ordering rules for the field writes to a local record (`record.name = value`): which write a read
// can see, and how a write changes the field taint of the record.
import { stripExpression as strip } from '../bindings.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { ts } from '../../shared/analysis/compiler.js';
import { declarationOf, eitherField, partOf } from './trace-nodes.js';
import { alwaysOverwrites } from './guards.js';
import type { FieldWrite } from './guards.js';
import type {
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyName,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, TaintResult } from '../../shared/types.js';

// `Object.create(null)`: a record with no fields until one is written.
export function isNullRecordCall(initializer: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!initializer || !ts.isCallExpression(initializer) || !ts.isPropertyAccessExpression(initializer.expression))
    return false;
  return (
    initializer.expression.name.text === 'create' &&
    isUnshadowedGlobal(initializer.expression.expression, 'Object', checker) &&
    initializer.arguments.length === 1 &&
    strip(initializer.arguments[0]).kind === ts.SyntaxKind.NullKeyword
  );
}

export function escapedBefore(
  declaration: VariableDeclaration,
  scope: Node,
  use: Identifier,
  checker: CheckerAdapter,
): boolean {
  function escaped(node: Node): boolean | undefined {
    if (node.pos >= use.pos) return;
    if (
      ts.isIdentifier(node) &&
      node !== declaration.name &&
      node.text === use.text &&
      declarationOf(node, checker) === declaration
    ) {
      const parent = node.parent;
      if ((ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === node)
        return;
      if (ts.isBinaryExpression(parent) && parent.left === node) return;
      return true;
    }
    return ts.forEachChild(node, escaped);
  }
  return !!escaped(scope);
}

// True when `block` contains `use` with no function boundary between them: a later write in an
// enclosing block cannot reach a read in a nested block, but can reach one inside a callback.
export function enclosesWithoutCallback(block: Node, use: Node): boolean {
  for (let node = use.parent; node; node = node.parent) {
    if (node === block) return true;
    if (ts.isFunctionLike(node)) return false;
  }
  return false;
}

// A hoisted `var` read before its initializer in a loop sees the previous iteration's write.
export function loopCarriedBeforeInitializer(declaration: VariableDeclaration, assignment: Node, use: Node): boolean {
  if (declaration.pos < use.end) return false;
  for (let node = use.parent; node && !ts.isFunctionLike(node); node = node.parent) {
    if (ts.isIterationStatement(node, false) && node.pos <= assignment.pos && assignment.end <= node.end) return true;
  }
  return false;
}

// True when an unconditional write to the same field runs earlier in the loop body than the read,
// so every iteration's read sees that write rather than the previous iteration's loop-carried one.
export function overwrittenBeforeReadInLoop(
  writes: FieldWrite[],
  carried: FieldWrite,
  declaration: VariableDeclaration,
  use: Node,
): boolean {
  const loop = ts.findAncestor(
    use,
    (node: Node) =>
      ts.isIterationStatement(node, false) && node.pos <= carried.assignment.pos && carried.assignment.end <= node.end,
  );
  return writes.some(
    ({ path, assignment }) =>
      assignment !== carried.assignment &&
      path.length === carried.path.length &&
      path.every((name, index) => name !== undefined && name === carried.path[index]) &&
      loop !== undefined &&
      loop.pos <= assignment.pos &&
      assignment.end <= use.pos &&
      alwaysOverwrites(assignment, declaration) &&
      enclosesWithoutCallback(assignment.parent.parent, use),
  );
}

export function updateField(
  previous: TaintResult | undefined,
  path: (string | undefined)[],
  value: TaintResult | undefined,
  replace: boolean,
): TaintResult | undefined {
  const [name, ...remaining] = path;
  if (name === undefined) return value ? partOf(value) : previous;
  const unknownObjectField = previous?.objectFields ? previous.unknownObjectField : previous;
  const existing =
    previous?.objectFields?.get(name) ?? (previous?.cleanObjectFields?.has(name) ? undefined : unknownObjectField);
  const updated = remaining.length ? updateField(existing, remaining, value, replace) : value;
  const base = previous ?? (updated && partOf(updated));
  if (!base) return;
  const fields = new Map(previous?.objectFields);
  const clean = new Set(previous?.cleanObjectFields);
  if (updated) {
    fields.set(name, replace ? updated : eitherField(existing, updated));
    clean.delete(name);
  } else if (replace) {
    fields.delete(name);
    clean.add(name);
  }
  return {
    ...base,
    objectFields: fields,
    cleanObjectFields: clean,
    unknownObjectField,
    objectSteps: previous?.objectSteps ?? base.steps.length,
  };
}

function propertyKey(name: PropertyName): string | undefined {
  if (ts.isIdentifier(name) || ts.isStringLiteralLike(name) || ts.isNumericLiteral(name)) return name.text;
}

// The object is tainted as a whole (for sinks that take it), and each named field keeps its own
// taint, so
// `{ filename: tainted, sourcePath }` read back as `.sourcePath` is clean. A tainted spread or
// computed key taints every field.
export function objectLiteralResult(
  expression: ObjectLiteralExpression,
  next: (node: Expression | undefined) => TaintResult | undefined,
): TaintResult | undefined {
  const fields = new Map<string, TaintResult>();
  let whole: TaintResult | undefined;
  let unknownField: TaintResult | undefined;
  const clean = new Set<string>();
  for (const property of expression.properties) {
    if (ts.isSpreadAssignment(property)) {
      const spread = partOf(next(property.expression), true);
      if (!spread) continue;
      if (!spread.objectFields || spread.unknownObjectField) {
        fields.clear();
        clean.clear();
        unknownField = spread.unknownObjectField ?? spread;
      }
      whole ??= { ...spread, objectFields: undefined };
      for (const name of spread.cleanObjectFields ?? []) {
        fields.delete(name);
        clean.add(name);
      }
      for (const [name, field] of spread.objectFields ?? []) {
        fields.set(name, field);
        clean.delete(name);
      }
      continue;
    }
    const value = ts.isPropertyAssignment(property)
      ? property.initializer
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : undefined;
    const result = value && partOf(next(value), true);
    const name = propertyKey(property.name);
    if (!result) {
      // A clean later property overrides the same field of an earlier spread. A getter or method
      // is not modelled, so the spread's taint for that field stays.
      if (value && name !== undefined) {
        fields.delete(name);
        clean.add(name);
      }
      continue;
    }
    whole ??= partOf(result);
    if (name === undefined) return whole;
    fields.set(name, result);
    clean.delete(name);
  }
  return (
    whole && {
      ...whole,
      objectFields: fields,
      unknownObjectField: unknownField,
      cleanObjectFields: clean,
      objectSteps: whole.steps.length,
    }
  );
}

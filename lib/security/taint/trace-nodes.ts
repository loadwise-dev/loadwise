import { stripExpression as strip } from '../bindings.js';
import { ts } from '../../shared/analysis/compiler.js';
import type { ElementAccessExpression, Expression, Identifier, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, TaintResult, Trace, TraceStep } from '../../shared/types.js';
import { relativePosix } from '../../shared/system/posix-path.js';

const maxStepTextLength = 80;

export function oneLine(text: string, limit: number) {
  const line = text.replaceAll(/\s+/g, ' ').trim();
  return line.length > limit ? line.slice(0, limit - 3) + '...' : line;
}

// The value read through a member access: a container yields nothing, and a non-parameter result
// loses its object shape unless `keepWhole`.
export function partOf(result: TaintResult | undefined, keepWhole?: boolean): TaintResult | undefined {
  if (!result || result.container) return result?.container ? undefined : result;
  return keepWhole || result.parameter !== undefined ? result : { ...result, taint: 'scalar', objectFields: undefined };
}

// The taint of a field that holds either its earlier value or the written one.
export function eitherField(earlier: TaintResult | undefined, written: TaintResult): TaintResult {
  if (!earlier?.objectFields) return earlier ?? written;
  if (!written.objectFields) return written;
  const fields = new Map(earlier.objectFields);
  for (const [name, field] of written.objectFields) fields.set(name, eitherField(fields.get(name), field));
  const unknownObjectField = earlier.unknownObjectField ?? written.unknownObjectField;
  const cleanObjectFields = new Set(
    [...(earlier.cleanObjectFields ?? []), ...(written.cleanObjectFields ?? [])].filter(
      (name) =>
        !fields.has(name) &&
        (!earlier.unknownObjectField || earlier.cleanObjectFields?.has(name)) &&
        (!written.unknownObjectField || written.cleanObjectFields?.has(name)),
    ),
  );
  return { ...written, objectFields: fields, unknownObjectField, cleanObjectFields };
}

export function step(node: Node): TraceStep {
  const sourceFile = node.getSourceFile();
  const { line } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
  const file = relativePosix(process.cwd(), sourceFile.fileName);
  return { file, line: line + 1, text: oneLine(node.getText(sourceFile), maxStepTextLength) };
}

export function propertyName(access: PropertyAccessExpression | ElementAccessExpression): string | undefined {
  if (ts.isPropertyAccessExpression(access)) return access.name.text;
  const argument = strip(access.argumentExpression);
  return argument && (ts.isStringLiteralLike(argument) || ts.isNumericLiteral(argument)) ? argument.text : undefined;
}

export function declarationOf(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  const symbol = ts.isShorthandPropertyAssignment(identifier.parent)
    ? checker.getShorthandAssignmentValueSymbol(identifier.parent)
    : checker.getSymbolAtLocation(identifier);
  if (!symbol || symbol.flags & ts.SymbolFlags.Alias) return;
  return symbol.valueDeclaration ?? symbol.declarations?.[0];
}

// `promise.then((value) => ...)`: the promise whose settled value the callback's first parameter
// receives.
export function promiseOfThenCallback(fn: Node): Expression | undefined {
  if (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn)) return;
  const call = fn.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== fn) return;
  const callee = strip(call.expression);
  return ts.isPropertyAccessExpression(callee) && callee.name.text === 'then' ? callee.expression : undefined;
}

// Array methods whose callback receives each element as its first parameter.
const elementCallbackMethods = new Set(['forEach', 'map', 'flatMap', 'filter', 'find', 'findLast', 'some', 'every']);

// `items.forEach((item) => ...)` or `items.reduce((total, item) => ..., start)`: the array whose
// elements the callback parameter at `index` receives, as `for (const item of items)` would.
export function arrayOfElementCallback(fn: Node, index: number, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn)) return;
  const call = fn.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== fn) return;
  const callee = strip(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  const elementIndex =
    method === 'reduce' || method === 'reduceRight' ? 1 : elementCallbackMethods.has(method) ? 0 : undefined;
  if (index !== elementIndex) return;
  const receiver = checker.getTypeAtLocation(callee.expression);
  const cases = receiver.isUnion() ? (receiver.types ?? []) : [receiver];
  // Untyped request arrays have no method declaration. An explicit non-array method can pass any value.
  if (
    checker.getSymbolAtLocation(callee.name)?.declarations?.length &&
    !cases.some((type) => checker.isArrayType(type) || checker.isTupleType?.(type))
  )
    return;
  return callee.expression;
}

const defaultCallerHops = 3;
const extendedCallerHops = 4;

export function callerHopLimit(): number {
  const setting = process.env.LOADWISE_TAINT_CALL_HOPS;
  if (setting === undefined || setting === String(defaultCallerHops)) return defaultCallerHops;
  if (setting === String(extendedCallerHops)) return extendedCallerHops;
  throw new Error('LOADWISE_TAINT_CALL_HOPS must be 3 or 4.');
}

/**
 * A result that carries taint: it always has the label and node of the request data it came from.
 */
type TracedResult = TaintResult & { label: string; sourceNode: Node };

export function isTraced(result: TaintResult | undefined): result is TracedResult {
  return !!result?.taint && result.label !== undefined && result.sourceNode !== undefined;
}

export function publicTrace(result: TracedResult, expression: Expression, checker: CheckerAdapter): Trace {
  const type = checker.getTypeAtLocation(expression);
  const flags = type.flags;
  const shape =
    flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)
      ? 'unknown'
      : flags & ts.TypeFlags.StringLike
        ? 'string'
        : flags & ts.TypeFlags.Object
          ? 'object'
          : 'unknown';
  return {
    label: result.label,
    sourceNode: result.sourceNode,
    sourceKind: result.sourceKind ?? 'request',
    hops: result.hops,
    whole: result.taint === 'whole',
    shape,
    steps: result.steps,
  };
}

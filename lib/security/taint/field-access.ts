// Helpers the taint resolver uses to project a traced value: the field of a tainted value, the field
// of an object literal result, binary-operator operand selection and sanitizing-helper calls.
import { ts } from '../../shared/analysis/compiler.js';
import { oneLine, partOf } from './trace-nodes.js';
import { validatedField, schemaShape } from './validators.js';
import { argumentValidations } from './summaries.js';
import type { BinaryExpression, CallExpression, Expression } from 'typescript';
import type { ProgramAdapter, SchemaShape, SinkKind, TaintResult } from '../../shared/types.js';

type ResolveNext = (node: Expression | undefined) => TaintResult | undefined;
type FirstOf = (nodes: readonly Expression[], resolveNode: ResolveNext, keepWhole?: boolean) => TaintResult | undefined;

// Validation kinds (lib/shared/analysis/function-summaries.ts) whose sanitizing helpers leave a clean value
// for a sink kind.
const sanitizedKinds = new Map<string, string[]>([
  ['redirect', ['url']],
  ['url', ['url']],
  ['path', ['path', 'id']],
]);
const maxLabelLength = 60;

function resolveBinary(expression: BinaryExpression, next: ResolveNext, first: FirstOf): TaintResult | undefined {
  const operator = expression.operatorToken.kind;
  if (operator === ts.SyntaxKind.PlusToken) return first([expression.left, expression.right], next);
  if (operator === ts.SyntaxKind.PlusEqualsToken) return first([expression.left, expression.right], next);
  if (
    operator === ts.SyntaxKind.QuestionQuestionToken ||
    operator === ts.SyntaxKind.BarBarToken ||
    operator === ts.SyntaxKind.QuestionQuestionEqualsToken ||
    operator === ts.SyntaxKind.BarBarEqualsToken
  )
    return first([expression.left, expression.right], next, true);
  if (
    operator === ts.SyntaxKind.AmpersandAmpersandToken ||
    operator === ts.SyntaxKind.AmpersandAmpersandEqualsToken ||
    operator === ts.SyntaxKind.CommaToken ||
    operator === ts.SyntaxKind.EqualsToken
  )
    return next(expression.right);
}

// A field of a tainted value: clean when validation pinned it (a class-validator DTO property, a
// closed schema field), the parsed value for a `safeParse(...).data` style wrapper, otherwise a
// scalar part of the value.
function fieldOf(
  receiver: TaintResult,
  name: string | undefined,
  sinkKind: SinkKind,
  program: ProgramAdapter,
): TaintResult | undefined {
  const checker = program.getTypeChecker();
  if (receiver.wrapper) return name === receiver.wrapper ? { ...receiver, wrapper: undefined } : undefined;
  if (
    receiver.dto &&
    receiver.taint === 'whole' &&
    name !== undefined &&
    validatedField(receiver.dto, name, sinkKind, program, checker)
  )
    return;
  let schema: SchemaShape | undefined;
  if (receiver.schema?.kind === 'object') {
    const fieldSchema = name === undefined ? undefined : receiver.schema.fields?.get(name);
    schema = fieldSchema && schemaShape(fieldSchema, checker, 0, sinkKind);
    if ((name !== undefined && !fieldSchema && !receiver.schema.keepsUnknownFields) || schema?.kind === 'closed')
      return;
  }
  const part = partOf(receiver);
  return part && { ...part, schema, dto: undefined };
}

// A field of an object literal result, with the steps taken since the literal (call, parameter)
// appended.
function objectField(receiver: TaintResult, name: string | undefined): TaintResult | undefined {
  if (name === undefined) return partOf(receiver);
  if (receiver.cleanObjectFields?.has(name) && !receiver.objectFields?.has(name)) return;
  const field = receiver.objectFields?.get(name) ?? receiver.unknownObjectField;
  return field && { ...field, steps: [...field.steps, ...receiver.steps.slice(receiver.objectSteps)] };
}

// A destructured field of a value that crossed a call: the helper's parameter name means nothing
// at the source, so the label keeps the request path (`save(req.body)` into `({ name })` reads
// `req.body.name`), as a property read does. A `safeParse(...)` wrapper's `data` is the parsed
// value itself, so its label stays.
function boundField(
  receiver: TaintResult,
  name: string | undefined,
  sinkKind: SinkKind,
  program: ProgramAdapter,
): TaintResult | undefined {
  const field = fieldOf(receiver, name, sinkKind, program);
  if (!field || !receiver.hops || !receiver.label || receiver.wrapper || name === undefined) return field;
  return { ...field, label: oneLine(`${receiver.label}.${name}`, maxLabelLength) };
}

// A project helper that returns its validated argument, or a literal fallback, returns clean
// data.
function isSanitizingCall(call: CallExpression, sinkKind: SinkKind, program: ProgramAdapter) {
  const kinds = sanitizedKinds.get(sinkKind);
  return Boolean(
    kinds && argumentValidations(call, program).some(({ kind, mode }) => mode === 'returns' && kinds.includes(kind)),
  );
}

export { boundField, fieldOf, isSanitizingCall, maxLabelLength, objectField, resolveBinary };
export type { ResolveNext };

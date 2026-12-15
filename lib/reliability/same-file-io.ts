import { ts } from '../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { executedOwner, exportOf, pathKeys } from './parse-failure-paths.js';
import { findingAt, isAccess, isIgnoredSource } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type {
  CallExpression,
  Expression,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import type { Scan } from './types/parse-failure.js';

function samePath(left: Expression | undefined, right: Expression | undefined, scan: Scan): boolean {
  const names = new Set(pathKeys(left, scan, false));
  return names.size > 0 && pathKeys(right, scan, false).some((key) => names.has(key));
}

function nodeFsCall(
  expression: Expression | undefined,
  name: string,
  checker: CheckerAdapter,
): CallExpression | undefined {
  const value = unwrapExpression(expression);
  const call = value && ts.isIdentifier(value) ? constInitializer(value, checker) : value;
  if (!call || !ts.isCallExpression(call) || call.arguments.some(ts.isSpreadElement)) return;
  if (value && call !== value && (call.end > value.pos || executedOwner(call) !== executedOwner(value))) return;
  const target = exportOf(call.expression, checker);
  return target?.module === 'fs' && target.name === name ? call : undefined;
}

const literalWriteOptions = new Set([
  'flags',
  'fd',
  'encoding',
  'mode',
  'autoClose',
  'emitClose',
  'start',
  'highWaterMark',
  'flush',
]);

function isLiteralWriteOption(property: ObjectLiteralElementLike): boolean {
  if (!ts.isPropertyAssignment(property) || !literalWriteOptions.has(staticPropertyName(property.name) ?? ''))
    return false;
  const value = unwrapExpression(property.initializer);
  return (
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

function validWriteStart(options: ObjectLiteralExpression): boolean {
  const start = effectiveProperty(options, 'start');
  if (!start) return true;
  if (start === 'unknown' || !ts.isPropertyAssignment(start)) return false;
  const offset = unwrapExpression(start.initializer);
  // Node validates the effective start as a nonnegative safe integer before opening the file.
  return ts.isNumericLiteral(offset) && Number.isSafeInteger(Number(offset.text));
}

function truncatingStream(options: Expression | undefined): boolean {
  const value = unwrapExpression(options);
  if (!value) return true;
  if (!ts.isObjectLiteralExpression(value) || !value.properties.every(isLiteralWriteOption)) return false;
  if (!validWriteStart(value)) return false;
  const descriptor = effectiveProperty(value, 'fd');
  if (
    descriptor &&
    (descriptor === 'unknown' ||
      !ts.isPropertyAssignment(descriptor) ||
      unwrapExpression(descriptor.initializer).kind !== ts.SyntaxKind.NullKeyword)
  )
    return false;
  const flags = effectiveProperty(value, 'flags');
  if (!flags) return true;
  if (flags === 'unknown' || !ts.isPropertyAssignment(flags)) return false;
  const literal = unwrapExpression(flags.initializer);
  return ts.isStringLiteralLike(literal) && (literal.text === 'w' || literal.text === 'w+');
}

function literalEncoding(value: Expression): boolean {
  return ts.isStringLiteralLike(value) && Buffer.isEncoding(value.text);
}

function usesDefaultReadPath(options: Expression | undefined): boolean {
  const value = unwrapExpression(options);
  if (!value || literalEncoding(value)) return true;
  if (!ts.isObjectLiteralExpression(value)) return false;
  return value.properties.every((property) => {
    if (!ts.isPropertyAssignment(property) || staticPropertyName(property.name) !== 'encoding') return false;
    const encoding = unwrapExpression(property.initializer);
    return encoding.kind === ts.SyntaxKind.NullKeyword || literalEncoding(encoding);
  });
}

function firstPipeSource(expression: Expression): Expression {
  let source = unwrapExpression(expression);
  while (ts.isCallExpression(source) && source.arguments.length === 1 && !ts.isSpreadElement(source.arguments[0])) {
    const access = unwrapExpression(source.expression);
    if (!isAccess(access) || staticMemberName(access) !== 'pipe') break;
    source = unwrapExpression(access.expression);
  }
  return source;
}

function streamPair(call: CallExpression, checker: CheckerAdapter): readonly [Expression, Expression] | undefined {
  const callee = unwrapExpression(call.expression);
  if (call.arguments.some(ts.isSpreadElement)) return;
  if (isAccess(callee) && staticMemberName(callee) === 'pipe' && call.arguments.length === 1)
    return [callee.expression, call.arguments[0]];
  const target = exportOf(callee, checker);
  if (target?.name !== 'pipeline') return;
  if (target.module !== 'stream/promises' && target.module !== 'stream') return;
  const first = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (first && ts.isArrayLiteralExpression(first)) {
    const streams = first.elements;
    if (streams.length < 2 || streams.some(ts.isSpreadElement) || call.arguments.length > 2) return;
    return [streams[0], streams[streams.length - 1]];
  }
  const last = call.arguments.length - 1;
  if (last < 1) return;
  // Callback pipeline ends in a callback. Promise pipeline can end in a literal options object.
  const tail = unwrapExpression(call.arguments[last]);
  const options = ts.isIdentifier(tail) ? constInitializer(tail, checker) : tail;
  const hasTail = target.module === 'stream' || (options && ts.isObjectLiteralExpression(options));
  const destination = hasTail ? last - 1 : last;
  if (destination > 0) return [call.arguments[0], call.arguments[destination]];
}

function sameFileStreams(call: CallExpression, scan: Scan): boolean {
  const pair = streamPair(call, scan.checker);
  if (!pair) return false;
  const writer = nodeFsCall(pair[1], 'createWriteStream', scan.checker);
  if (!writer || writer.arguments.length > 2 || !truncatingStream(writer.arguments[1])) return false;
  const reader = nodeFsCall(firstPipeSource(pair[0]), 'createReadStream', scan.checker);
  return (
    !!reader &&
    reader.arguments.length <= 2 &&
    usesDefaultReadPath(reader.arguments[1]) &&
    samePath(reader.arguments[0], writer.arguments[0], scan)
  );
}

function checkSameFileStreams(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  const { text } = sourceFile;
  if (!text.includes('createReadStream') || !text.includes('createWriteStream') || isIgnoredSource(sourceFile, file))
    return [];
  const scan: Scan = {
    sourceFile,
    checker,
    ids: new Map(),
    references: new Map(),
    callSites: new Map(),
    wrappers: new Map(),
  };
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node) => {
    if (!ts.isCallExpression(node)) return;
    if (sameFileStreams(node, scan)) {
      findings.push(
        findingAt(
          sourceFile,
          file,
          node,
          'same-file-stream-truncation',
          'The write stream can truncate the same file before its read stream finishes. Write to a different temporary file and replace the original only after success.',
        ),
      );
    }
  });
  return findings;
}

export { checkSameFileStreams };

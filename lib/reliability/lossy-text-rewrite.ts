import { directoryChangeSites, stableDirectoryBetween } from './working-directory.js';
import { ts } from '../shared/analysis/compiler.js';
import { constInitializer, staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { exportOf, isFunctionNode, isPublic, maxDepth, stableParameter } from './parse-failure-paths.js';
import { findingAt, isAccess, isIgnoredSource } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import type { Scan } from './types/parse-failure.js';

function origin(expression: Expression | undefined, checker: CheckerAdapter, depth = 0): Expression | undefined {
  const value = unwrapExpression(expression);
  if (!value || !ts.isIdentifier(value) || depth >= maxDepth) return value;
  const initializer = constInitializer(value, checker);
  return initializer ? origin(initializer, checker, depth + 1) : value;
}

function fsCall(expression: Expression | undefined, name: string, checker: CheckerAdapter): CallExpression | undefined {
  if (!expression || !ts.isCallExpression(expression) || expression.arguments.some(ts.isSpreadElement)) return;
  const target = exportOf(expression.expression, checker);
  return target?.module === 'fs' && target.name === name ? expression : undefined;
}

function utf8(expression: Expression | undefined): boolean {
  const value = unwrapExpression(expression);
  return !!value && ts.isStringLiteralLike(value) && /^utf-?8$/i.test(value.text);
}

function readUtf8(expression: Expression | undefined, checker: CheckerAdapter) {
  const value = origin(expression, checker);
  const direct = fsCall(value, 'readFileSync', checker);
  if (direct?.arguments.length === 2 && utf8(direct.arguments[1])) return direct;
  if (
    !value ||
    !ts.isCallExpression(value) ||
    value.arguments.length > 1 ||
    (value.arguments.length && !utf8(value.arguments[0]))
  )
    return;
  const method = unwrapExpression(value.expression);
  if (!isAccess(method) || staticMemberName(method) !== 'toString') return;
  const read = fsCall(origin(method.expression, checker), 'readFileSync', checker);
  return read?.arguments.length === 1 ? read : undefined;
}

function overwritesEditedText(
  call: CallExpression,
  scan: Scan,
  stableDirectory: (read: Node, write: Node) => boolean,
): boolean {
  const { checker } = scan;
  if (
    !fsCall(call, 'writeFileSync', checker) ||
    call.arguments.length < 2 ||
    call.arguments.length > 3 ||
    (call.arguments.length === 3 && !utf8(call.arguments[2]))
  )
    return false;
  const edit = origin(call.arguments[1], checker);
  if (!edit || !ts.isCallExpression(edit) || edit.arguments.length !== 2 || edit.arguments.some(ts.isSpreadElement))
    return false;
  const method = unwrapExpression(edit.expression);
  if (!isAccess(method) || !['replace', 'replaceAll'].includes(staticMemberName(method) ?? '')) return false;
  const read = readUtf8(method.expression, checker);
  if (!read) return false;
  const source = origin(read.arguments[0], checker);
  const destination = origin(call.arguments[0], checker);
  if (!source || !destination || !ts.isIdentifier(source) || !ts.isIdentifier(destination)) return false;
  const parameter = checker.getSymbolAtLocation(source)?.valueDeclaration;
  return (
    !!parameter &&
    ts.isParameter(parameter) &&
    checker.getSymbolAtLocation(destination)?.valueDeclaration === parameter &&
    !!(checker.getTypeAtLocation(source).flags & ts.TypeFlags.String) &&
    isFunctionNode(parameter.parent) &&
    isPublic(parameter.parent, scan) &&
    stableParameter(parameter, scan) &&
    stableDirectory(read, call)
  );
}

export function checkLossyTextRewrite(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (
    !sourceFile.text.includes('readFileSync') ||
    !sourceFile.text.includes('writeFileSync') ||
    isIgnoredSource(sourceFile, file)
  )
    return [];
  const scan: Scan = {
    sourceFile,
    checker,
    ids: new Map(),
    references: new Map(),
    callSites: new Map(),
    wrappers: new Map(),
  };
  let directoryChanges: readonly Node[] | undefined;
  const stableDirectory = (read: Node, write: Node) =>
    stableDirectoryBetween(read, write, (directoryChanges ??= directoryChangeSites(scan)));
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node) => {
    if (!ts.isCallExpression(node) || !overwritesEditedText(node, scan, stableDirectory)) return;
    const finding = findingAt(
      sourceFile,
      file,
      node,
      'lossy-same-file-text-rewrite',
      'This in-place text edit decodes bytes as UTF-8 with replacement. Invalid UTF-8 outside the edit can change when the file is overwritten.',
    );
    finding.contextualReason = 'Check whether callers guarantee valid UTF-8 or validate the input before writing.';
    findings.push(finding);
  });
  return findings;
}

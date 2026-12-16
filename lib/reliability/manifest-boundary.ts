import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { ts } from '../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { createManifestReader } from './manifest-snapshot.js';
import { isAccess, isAssignmentOperator } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type { CallExpression, Expression, NewExpression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';
import type { AccessExpression } from './source-helpers.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';

const maxExpressionDepth = 12;

function nodeExport(expression: Expression, module: string, checker: CheckerAdapter): string | undefined {
  const member = unwrapExpression(expression);
  const owner = ts.isPropertyAccessExpression(member) ? unwrapExpression(member.expression) : member;
  const binding = resolveImportedBinding(owner, checker, { includeNamespaceImports: true, allowRequire: true });
  if (!binding || binding.module.replace(/^node:/, '') !== module) return;
  if (!ts.isPropertyAccessExpression(member)) return binding.exported;
  if (binding.exported === '*' || binding.exported === 'default') return member.name.text;
}

function importMetaUrl(expression: Expression): boolean {
  const value = unwrapExpression(expression);
  return (
    ts.isPropertyAccessExpression(value) &&
    value.name.text === 'url' &&
    ts.isMetaProperty(value.expression) &&
    value.expression.keywordToken === ts.SyntaxKind.ImportKeyword &&
    value.expression.name.text === 'meta'
  );
}

function relativeUrlPath(value: NewExpression, checker: CheckerAdapter): string | undefined {
  if (
    value.arguments?.length !== 2 ||
    (!isUnshadowedGlobal(value.expression, 'URL', checker) && nodeExport(value.expression, 'url', checker) !== 'URL')
  )
    return;
  const [relative, base] = value.arguments.map((argument) => unwrapExpression(argument));
  if (!ts.isStringLiteralLike(relative) || !importMetaUrl(base)) return;
  if (/^(?:[a-z][a-z\d+.-]*:|[\\/])/i.test(relative.text)) return;
  try {
    return fileURLToPath(new URL(relative.text, pathToFileURL(value.getSourceFile().fileName)));
  } catch {
    return;
  }
}

function sourcePathCall(value: CallExpression, checker: CheckerAdapter, depth: number): string | undefined {
  const filename = value.getSourceFile().fileName;
  if (!value.arguments.length) return;
  const fromSource = (argument: Expression) => sourceRelativePath(argument, checker, depth + 1);
  const [first, ...remaining] = value.arguments;
  if (nodeExport(value.expression, 'url', checker) === 'fileURLToPath' && !remaining.length)
    return importMetaUrl(first) ? filename : fromSource(first);
  const operation = nodeExport(value.expression, 'path', checker);
  if (operation !== 'dirname' && operation !== 'join' && operation !== 'resolve') return;
  const base = fromSource(first);
  if (!base) return;
  if (operation === 'dirname') return remaining.length === 0 ? path.dirname(base) : undefined;
  const segments: string[] = [];
  for (const argument of remaining) {
    const value = unwrapExpression(argument);
    if (!ts.isStringLiteralLike(value) || path.isAbsolute(value.text) || /^[A-Za-z]:/.test(value.text)) return;
    segments.push(value.text);
  }
  return operation === 'join' ? path.join(base, ...segments) : path.resolve(base, ...segments);
}

function sourceRelativePath(expression: Expression, checker: CheckerAdapter, depth = 0): string | undefined {
  const value = unwrapExpression(expression);
  if (depth >= maxExpressionDepth) return;
  const filename = value.getSourceFile().fileName;
  if (isUnshadowedGlobal(value, '__filename', checker)) return filename;
  if (isUnshadowedGlobal(value, '__dirname', checker)) return path.dirname(filename);
  if (ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    return initializer && sourceRelativePath(initializer, checker, depth + 1);
  }
  if (ts.isNewExpression(value)) return relativeUrlPath(value, checker);
  if (ts.isCallExpression(value)) return sourcePathCall(value, checker, depth);
}

const manifestFileName = /(?:^|[\\/])package\.json$/;

// The file a path expression names: the first argument of `new URL(...)`, the last of `path.join(...)`.
function namesManifest(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(expression);
  if (depth >= maxExpressionDepth) return false;
  if (ts.isStringLiteralLike(value)) return manifestFileName.test(value.text);
  if (ts.isTemplateExpression(value)) {
    const lastSpan = value.templateSpans.at(-1);
    return lastSpan !== undefined && manifestFileName.test(lastSpan.literal.text);
  }
  if (ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    return initializer !== undefined && namesManifest(initializer, checker, depth + 1);
  }
  const named = ts.isNewExpression(value)
    ? value.arguments?.[0]
    : ts.isCallExpression(value)
      ? value.arguments.at(-1)
      : undefined;
  return named !== undefined && namesManifest(named, checker, depth + 1);
}

function readsNodeFile(callee: Expression, checker: CheckerAdapter): boolean {
  if (nodeExport(callee, 'fs', checker) === 'readFileSync' || nodeExport(callee, 'fs/promises', checker) === 'readFile')
    return true;
  const member = unwrapExpression(callee);
  return (
    ts.isPropertyAccessExpression(member) &&
    member.name.text === 'readFile' &&
    nodeExport(member.expression, 'fs', checker) === 'promises'
  );
}

function readFunctionName(callee: Expression): string | undefined {
  const value = unwrapExpression(callee);
  if (ts.isIdentifier(value)) return value.text;
  if (ts.isPropertyAccessExpression(value)) return value.name.text;
}

interface ManifestRead {
  path: Expression;
  // Only Node's own file reads are compared with the file on disk; another reader may not return it.
  fromNodeFs: boolean;
}

// The path argument of `readFileSync(path)` or `await readFile(path)` when that path names a package.json.
// The read may sit one const away, as in `const raw = readFileSync(path); JSON.parse(raw)`.
function manifestRead(expression: Expression, checker: CheckerAdapter): ManifestRead | undefined {
  let read = unwrapExpression(expression);
  if (ts.isIdentifier(read)) {
    const initializer = constInitializer(read, checker);
    if (!initializer) return;
    read = unwrapExpression(initializer);
  }
  if (ts.isAwaitExpression(read)) read = unwrapExpression(read.expression);
  if (!ts.isCallExpression(read) || !read.arguments[0]) return;
  // Node's readers are recognized by binding, so an aliased import still counts.
  const fromNodeFs = readsNodeFile(read.expression, checker);
  const name = readFunctionName(read.expression);
  if (!fromNodeFs && name !== 'readFileSync' && name !== 'readFile') return;
  if (!namesManifest(read.arguments[0], checker)) return;
  return { path: read.arguments[0], fromNodeFs };
}

function recordedReceiver(access: AccessExpression, keys?: string[]): Expression | undefined {
  if (!keys) return access.expression;
  if (access.questionDotToken) return;
  const key = staticMemberName(access);
  if (key === undefined) return;
  keys.unshift(key);
  return access.expression;
}

function parsedOrigin(expression: Expression, checker: CheckerAdapter, keys?: string[]): CallExpression | undefined {
  let value = expression;
  for (let depth = 0; depth < maxExpressionDepth; depth++) {
    value = unwrapExpression(value);
    if (ts.isIdentifier(value)) {
      const initializer = constInitializer(value, checker);
      if (!initializer) return;
      value = initializer;
    } else if (isAccess(value)) {
      const receiver = recordedReceiver(value, keys);
      if (!receiver) return;
      value = receiver;
    } else break;
  }
  if (!ts.isCallExpression(value) || value.arguments.length !== 1) return;
  const parse = unwrapExpression(value.expression);
  if (
    ts.isPropertyAccessExpression(parse) &&
    parse.name.text === 'parse' &&
    isUnshadowedGlobal(parse.expression, 'JSON', checker)
  )
    return value;
}

function assignmentTargets(left: Expression): AccessExpression[] {
  const targets: AccessExpression[] = [];
  const pending: Node[] = [left];
  for (let candidate = pending.pop(); candidate; candidate = pending.pop()) {
    const target = unwrapExpression(candidate);
    if (isAccess(target)) targets.push(target);
    else if (ts.isArrayLiteralExpression(target)) {
      for (const element of target.elements) pending.push(element);
    } else if (ts.isObjectLiteralExpression(target)) {
      for (const property of target.properties) pending.push(property);
    } else if (ts.isPropertyAssignment(target)) pending.push(target.initializer);
    else if (ts.isSpreadElement(target) || ts.isSpreadAssignment(target)) pending.push(target.expression);
    // Default-value assignments are visited separately as binary expressions.
  }
  return targets;
}

function writtenExpressions(node: Node): readonly Expression[] {
  if (ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)) return assignmentTargets(node.left);
  if (ts.isDeleteExpression(node)) return [node.expression];
  if (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) {
    if (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
      return [node.operand];
  }
  return [];
}

function storedExpressions(node: Node): readonly Expression[] {
  if (ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)) return [node.right];
  if (ts.isPropertyAssignment(node)) return [node.initializer];
  if (ts.isShorthandPropertyAssignment(node)) return [node.name];
  if (ts.isArrayLiteralExpression(node)) return node.elements;
  if (ts.isSpreadAssignment(node) || ts.isExportAssignment(node)) return [node.expression];
  if (ts.isReturnStatement(node) || ts.isYieldExpression(node)) return node.expression ? [node.expression] : [];
  if (ts.isArrowFunction(node) && !ts.isBlock(node.body)) return [node.body];
  if (!ts.isVariableDeclaration(node) || !node.initializer) return [];
  const parent = node.parent.parent;
  const exported =
    ts.isVariableStatement(parent) &&
    parent.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword);
  return exported || !ts.isIdentifier(node.name) || !hasBitFlag(node.parent.flags, ts.NodeFlags.Const)
    ? [node.initializer]
    : [];
}

const nonMutatingMemberCalls = new Set([
  'join',
  'includes',
  'indexOf',
  'lastIndexOf',
  'slice',
  'at',
  'concat',
  'keys',
  'values',
  'entries',
  'split',
  'trim',
  'toLowerCase',
  'toUpperCase',
  'startsWith',
  'endsWith',
  'replace',
  'replaceAll',
  'match',
]);

const nonMutatingGlobalCalls: Record<string, ReadonlySet<string>> = {
  Object: new Set(['keys', 'values', 'entries']),
  JSON: new Set(['stringify']),
  Array: new Set(['isArray']),
};

function isNonMutatingGlobalCall(callee: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const method = callee.name.text;
  const receiver = unwrapExpression(callee.expression);
  return Object.entries(nonMutatingGlobalCalls).some(
    ([globalName, methods]) => methods.has(method) && isUnshadowedGlobal(receiver, globalName, checker),
  );
}

function escapingExpressions(node: Node, checker: CheckerAdapter): readonly Expression[] {
  if (!ts.isCallExpression(node) && !ts.isNewExpression(node)) return storedExpressions(node);
  const callee = unwrapExpression(node.expression);
  const argumentsList = node.arguments ?? [];
  if (ts.isCallExpression(node) && isNonMutatingGlobalCall(callee, checker)) return [];
  if (!isAccess(callee)) return argumentsList;
  if (
    ts.isCallExpression(node) &&
    ts.isPropertyAccessExpression(callee) &&
    nonMutatingMemberCalls.has(callee.name.text)
  )
    return argumentsList;
  return [callee.expression, ...argumentsList];
}

function namedExportValue(node: Node, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isExportSpecifier(node) || node.isTypeOnly) return;
  const statement = node.parent.parent;
  if (statement.isTypeOnly || statement.moduleSpecifier) return;
  const name = node.propertyName ?? node.name;
  const symbol = checker.resolveName(name.text, node, ts.SymbolFlags.Value, true);
  const declaration = symbol?.valueDeclaration;
  if (declaration && ts.isVariableDeclaration(declaration)) return declaration.initializer;
}

interface ManifestUse {
  node: Node;
  escapedField?: string[];
  // The keys a write or delete names below the parsed value: `manifest.main = x` writes ['main'].
  writtenField?: string[];
}

function possibleOriginExpressions(value: Expression, checker: CheckerAdapter): readonly Expression[] {
  if (ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    return initializer ? [initializer] : [];
  }
  if (isAccess(value)) return [value.expression];
  if (ts.isConditionalExpression(value)) return [value.whenTrue, value.whenFalse];
  if (!ts.isBinaryExpression(value)) return [];
  switch (value.operatorToken.kind) {
    case ts.SyntaxKind.AmpersandAmpersandToken:
      // Only the right result can be an object because the left result must be falsy.
      return [value.right];
    case ts.SyntaxKind.BarBarToken:
    case ts.SyntaxKind.QuestionQuestionToken:
      return [value.left, value.right];
    case ts.SyntaxKind.CommaToken:
      return [value.right];
    default:
      return [];
  }
}

function traceManifestUse(
  expression: Expression,
  checker: CheckerAdapter,
  escape: boolean,
  report: (origin: CallExpression, escapedField: string[] | undefined) => void,
  depth = 0,
): void {
  if (depth >= maxExpressionDepth) return;
  const value = unwrapExpression(ts.isSpreadElement(expression) ? expression.expression : expression);
  const keys: string[] = [];
  const fieldOrigin = escape ? parsedOrigin(value, checker, keys) : undefined;
  const origin = fieldOrigin ?? parsedOrigin(value, checker);
  if (origin) {
    report(origin, fieldOrigin ? keys : undefined);
    return;
  }
  for (const possible of possibleOriginExpressions(value, checker)) {
    traceManifestUse(possible, checker, escape, report, depth + 1);
  }
}

function possibleMutations(sourceFile: SourceFile, checker: CheckerAdapter): Map<number, ManifestUse[]> {
  const mutations = new Map<number, ManifestUse[]>();
  const addUse = (origin: CallExpression, use: ManifestUse) => {
    const change = mutations.get(origin.pos);
    if (change) change.push(use);
    else mutations.set(origin.pos, [use]);
  };
  walkNodes(sourceFile, (node) => {
    const record = (expression: Expression, escape = false) => {
      traceManifestUse(expression, checker, escape, (origin, escapedField) => addUse(origin, { node, escapedField }));
    };
    for (const written of writtenExpressions(node)) {
      const writtenField: string[] = [];
      const origin = parsedOrigin(written, checker, writtenField);
      if (origin) addUse(origin, { node, writtenField });
      else record(written);
    }
    const exported = namedExportValue(node, checker);
    if (exported) record(exported, true);
    for (const escaped of escapingExpressions(node, checker)) record(escaped, true);
  });
  return mutations;
}

function inLaterStatement(access: Expression, functionNode: Node): boolean {
  return Boolean(
    ts.findAncestor(access, (node) => {
      const block = node.parent;
      return (
        block &&
        (ts.isBlock(block) || ts.isSourceFile(block) || ts.isModuleBlock(block)) &&
        node.end <= functionNode.pos &&
        functionNode.end <= block.end
      );
    }),
  );
}

function couldPrecede(mutation: Node, access: Expression, origin: CallExpression): boolean {
  if (mutation.end <= access.pos) return true;
  const scope = ts.findAncestor(access, ts.isFunctionLike);
  let mutationScope = ts.findAncestor(mutation, ts.isFunctionLike);
  if (scope !== mutationScope) {
    // Only the outermost function inside the access's scope determines when the
    // mutation could run. A hoisted declaration can create nested functions early.
    while (mutationScope) {
      const enclosing = ts.findAncestor(mutationScope.parent, ts.isFunctionLike);
      if (enclosing === scope) break;
      mutationScope = enclosing;
    }
    if (
      !mutationScope ||
      !(ts.isArrowFunction(mutationScope) || ts.isFunctionExpression(mutationScope)) ||
      !inLaterStatement(access, mutationScope)
    )
      return true;
  }
  // A previous invocation or iteration may have reached a later mutation.
  if (scope && scope !== ts.findAncestor(origin, ts.isFunctionLike)) return true;
  return Boolean(
    ts.findAncestor(
      access,
      (ancestor) =>
        ts.isIterationStatement(ancestor, false) && ancestor.pos <= mutation.pos && mutation.end <= ancestor.end,
    ),
  );
}

function verifiedField(field: unknown, keys: readonly string[]): unknown {
  for (const key of keys) {
    if (field === null || field === undefined) return;
    if (typeof field !== 'object' || (Array.isArray(field) && !Object.hasOwn(field, key))) {
      const boxed = Object(field);
      if (!(key in boxed)) return;
      field = Reflect.get(boxed, key);
      continue;
    }
    if (!Object.hasOwn(field, key)) return;
    field = Reflect.get(field, key);
  }
  return field;
}

// A write can only remove the read field when it names that field or one of its parents: writing `manifest.main`
// leaves `manifest.exports['.']` as the file declares it.
function writeReaches(use: ManifestUse, keys: readonly string[]): boolean {
  return !use.writtenField || use.writtenField.every((key, index) => keys[index] === key);
}

function mutableEscape(manifest: unknown, escape: ManifestUse): boolean {
  if (!escape.escapedField) return true;
  const field = verifiedField(manifest, escape.escapedField);
  return field !== undefined && field !== null && typeof field === 'object';
}

function createVerifiedManifestAccess(sourceFile: SourceFile, checker: CheckerAdapter) {
  const readManifest = createManifestReader();
  let mutations: Map<number, ManifestUse[]> | undefined;
  return (access: AccessExpression): boolean => {
    let finalAccess = access;
    while (isAccess(finalAccess.parent) && finalAccess.parent.expression === finalAccess)
      finalAccess = finalAccess.parent;
    const parent = finalAccess.parent;
    const writesLeaf =
      ts.isBinaryExpression(parent) &&
      parent.left === finalAccess &&
      parent.operatorToken.kind === ts.SyntaxKind.EqualsToken;
    const target = writesLeaf ? finalAccess.expression : access;
    const origin = parsedOrigin(target, checker);
    const read = origin && manifestRead(origin.arguments[0], checker);
    if (!read) return false;
    // A project reading its own package.json controls that file. Without the file or every key to compare
    // against, keep treating it as trusted, as before field verification existed.
    const keys: string[] = [];
    const value = parsedOrigin(target, checker, keys);
    const filename = read.fromNodeFs ? sourceRelativePath(read.path, checker) : undefined;
    const manifest = filename === undefined ? undefined : readManifest(filename);
    if (!value || manifest === undefined) return true;
    mutations ??= possibleMutations(sourceFile, checker);
    if (
      mutations
        .get(value.pos)
        ?.some(
          (use) =>
            writeReaches(use, keys) && couldPrecede(use.node, finalAccess, value) && mutableEscape(manifest, use),
        )
    )
      return false;
    const field = verifiedField(manifest, keys);
    if (writesLeaf) return !!field && typeof field === 'object';
    return field !== undefined && (field !== null || finalAccess === access);
  };
}

export { createVerifiedManifestAccess, sourceRelativePath };

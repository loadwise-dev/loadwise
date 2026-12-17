// path-traversal: a file-system path built from request data.
import { ts } from '../../shared/analysis/compiler.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import {
  constInitializer,
  effectiveProperty,
  staticNullish,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { isReassigned } from '../taint/guards.js';
import { strip, isResponseReceiver, hopReason, isContainedPath, isProjectValidated } from './shared.js';
import { checkedHelperReason, isContainedByHelper } from './contained-helper.js';
import { isRelativelyContained } from './relative-containment.js';
import { isMembershipGated, membershipGateReason } from './membership-gate.js';
import { collectionGateReason, isCollectionGated } from './collection-gate.js';
import { directoryListingReason } from './directory-listing.js';
import type { CallExpression, Expression, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const ruleId = 'path-traversal';
const message = (label: string) =>
  `This file path includes \`${label}\`. Check that its resolved location stays inside the intended directory, or validate the entire filename against the application's allowed format before opening it.`;
const uploadNameReason =
  'The path uses an uploaded file name; multer (busboy) strips directories from it, so confirm the upload parser does.';
const uploadNameLabel = /\.(?:originalname|originalFilename)\b/;

// Project helpers that check a path, or pin an id so that no separator remains (see
// lib/shared/analysis/function-summaries.ts).
const validatedKinds = ['path', 'id'];
const fsModules = new Set(['fs', 'fs/promises', 'fs-extra', 'graceful-fs']);
// fs functions whose first argument is a path; Sync and Promise forms share the name without the
// suffix.
const onePathFunctions = new Set([
  'access',
  'appendFile',
  'chmod',
  'chown',
  'createReadStream',
  'createWriteStream',
  'emptyDir',
  'ensureDir',
  'ensureFile',
  'lstat',
  'mkdir',
  'mkdirp',
  'mkdirs',
  'open',
  'opendir',
  'outputFile',
  'outputJson',
  'readFile',
  'readJson',
  'readdir',
  'readlink',
  'realpath',
  'remove',
  'rm',
  'rmdir',
  'stat',
  'truncate',
  'unlink',
  'utimes',
  'writeFile',
  'writeJson',
]);
// fs functions that take a source and a destination path.
const twoPathFunctions = new Set(['copy', 'copyFile', 'cp', 'link', 'move', 'rename', 'symlink']);
const allPathFunctions = new Set([...onePathFunctions, ...twoPathFunctions]);

function baseName(name: string | undefined) {
  return name?.endsWith('Sync') ? name.slice(0, -4) : name;
}

function optionsObject(argument: Expression, context: SecurityRuleContext): ObjectLiteralExpression | undefined {
  let current = unwrapExpression(argument);
  for (let depth = 0; depth < 4 && ts.isIdentifier(current); depth++) {
    const initializer = constInitializer(current, context.checker);
    if (!initializer) return;
    current = initializer;
  }
  return ts.isObjectLiteralExpression(current) ? current : undefined;
}

function isStaticPathSource(node: Expression, context: SecurityRuleContext, depth = 0): boolean {
  if (depth >= 4) return false;
  const value = unwrapExpression(node);
  if (ts.isStringLiteralLike(value)) return depth > 0 || value.text.trim().length > 0;
  if (ts.isTemplateExpression(value))
    return value.templateSpans.every((span) => isStaticPathSource(span.expression, context, depth + 1));
  if (ts.isIdentifier(value)) {
    if (value.text === '__dirname' || value.text === '__filename') return true;
    const initializer = constInitializer(value, context.checker);
    return initializer !== undefined && isStaticPathSource(initializer, context, depth + 1);
  }
  if (
    ts.isPropertyAccessExpression(value) &&
    value.name.text === 'dirname' &&
    ts.isMetaProperty(unwrapExpression(value.expression))
  ) {
    return true;
  }
  if (ts.isCallExpression(value)) {
    const callee = unwrapExpression(value.expression);
    if (
      ts.isPropertyAccessExpression(callee) &&
      ts.isIdentifier(callee.expression) &&
      callee.expression.text === 'process' &&
      callee.name.text === 'cwd' &&
      value.arguments.length === 0
    ) {
      return true;
    }
    const library = context.libraryCall(value);
    const isResolve = library?.method === 'resolve' || library?.exported === 'resolve';
    const isJoin = library?.method === 'join' || library?.exported === 'join';
    // `path.resolve()` and `path.join()` with no arguments are the working directory, like `process.cwd()`.
    if (library?.module === 'path' && (isJoin || isResolve)) {
      return value.arguments.every((argument) => isStaticPathSource(argument, context, depth + 1));
    }
  }
  return false;
}

function responseRootEvaluation(
  call: CallExpression,
  context: SecurityRuleContext,
): { confined: boolean; rootValue?: Expression } {
  let rootValue: Expression | undefined;
  for (const argument of call.arguments.slice(1)) {
    const options = optionsObject(argument, context);
    if (!options) continue;
    const property = effectiveProperty(options, 'root', { guardSpreadGetters: true });
    if (property === undefined || property === 'unknown') return { confined: false };
    const value: Expression | undefined = ts.isPropertyAssignment(property)
      ? property.initializer
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : undefined;
    if (!value) return { confined: false };
    rootValue = value;
  }
  if (!rootValue) return { confined: false };
  const unwrapped = unwrapExpression(rootValue);
  const resolved = ts.isIdentifier(unwrapped) ? (constInitializer(unwrapped, context.checker) ?? unwrapped) : unwrapped;
  if (staticNullish(resolved, context.checker)) return { confined: false };
  if (context.taint.trace(rootValue, 'path')) return { confined: false, rootValue };
  return isStaticPathSource(rootValue, context) ? { confined: true } : { confined: false, rootValue };
}

// The path arguments of an fs call, or of `res.sendFile` / `res.download` / `res.render` without a
// trusted static `root` option.
function pathArguments(call: CallExpression, context: SecurityRuleContext): readonly Expression[] {
  if (!call.arguments.length) return [];
  const callee = strip(call.expression);
  if (ts.isPropertyAccessExpression(callee) && isResponseReceiver(callee.expression)) {
    const method = callee.name.text;
    if (method === 'render') return call.arguments.slice(0, 1);
    if (method !== 'sendFile' && method !== 'download') return [];
    // `send` rejects `..` above `root`, so a trusted static root option makes the name safe.
    const root = responseRootEvaluation(call, context);
    if (root.confined) return [];
    return root.rootValue ? [call.arguments[0], root.rootValue] : call.arguments.slice(0, 1);
  }
  if (ts.isPropertyAccessExpression(callee)) {
    const base = baseName(callee.name.text);
    if (base === undefined || !allPathFunctions.has(base)) return [];
  }
  const library = context.libraryCall(call);
  if (!library || library.module === undefined || !fsModules.has(library.module)) return [];
  const name = baseName(library.method ?? library.exported);
  if (name === undefined) return [];
  if (onePathFunctions.has(name)) return call.arguments.slice(0, 1);
  if (twoPathFunctions.has(name)) return call.arguments.slice(0, 2);
  return [];
}

// A local const copy holds the same path string as its source. The containment matcher still
// proves that the source came from resolve/join and that its directory guard dominates the sink.
function localPathCopySource(argument: Expression, sink: CallExpression, checker: CheckerAdapter): Expression {
  const target = strip(argument);
  if (!ts.isIdentifier(target)) return argument;
  const binding = checker.getSymbolAtLocation(target);
  const declaration = binding?.valueDeclaration;
  if (
    !binding ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ||
    declaration.end > target.pos
  )
    return argument;
  const source = strip(declaration.initializer);
  if (!source || !ts.isIdentifier(source)) return argument;
  const sourceBinding = checker.getSymbolAtLocation(source);
  const sourceDeclaration = sourceBinding?.valueDeclaration;
  const owner = ts.findAncestor(sink, ts.isFunctionLike);
  if (
    !sourceDeclaration ||
    sourceDeclaration.end > source.pos ||
    !owner ||
    !('body' in owner) ||
    !owner.body ||
    ts.findAncestor(declaration, ts.isFunctionLike) !== owner ||
    ts.findAncestor(sourceDeclaration, ts.isFunctionLike) !== owner ||
    isReassigned(owner.body, binding, checker) ||
    isReassigned(owner.body, sourceBinding, checker)
  )
    return argument;
  return source;
}

// The first path argument of a file call that request data reaches with no containment check.
function uncontainedPathTrace(call: CallExpression, context: SecurityRuleContext) {
  for (const argument of pathArguments(call, context)) {
    const trace = context.taint.trace(argument, 'path');
    if (!trace) continue;
    const containmentTarget = localPathCopySource(argument, call, context.checker);
    if (
      isContainedPath(call, containmentTarget, context) ||
      isContainedByHelper(call, argument, context) ||
      isRelativelyContained(call, containmentTarget, context) ||
      isProjectValidated(call, argument, validatedKinds, context)
    )
      continue;
    return trace;
  }
}

function checkFilePath(call: CallExpression, context: SecurityRuleContext) {
  const trace = uncontainedPathTrace(call, context);
  if (!trace) return;
  const runtime = classifyExecutionContext(context.sourceFile).runtime;
  const paths = pathArguments(call, context);
  const reason =
    (runtime === 'cli-tooling' ? 'Runs in CLI or developer tooling rather than a server request path.' : undefined) ??
    hopReason(trace) ??
    (paths.length === 1 ? checkedHelperReason(call, paths[0], context) : undefined) ??
    (paths.length === 1 && isCollectionGated(call, paths[0], context) ? collectionGateReason : undefined) ??
    (paths.length === 1 && isMembershipGated(call, paths[0], context) ? membershipGateReason : undefined) ??
    (paths.length === 1 ? directoryListingReason(call, paths[0], trace, context) : undefined) ??
    (uploadNameLabel.test(trace.label) ? uploadNameReason : undefined);
  context.report(call, ruleId, message(trace.label), reason, { taint: trace });
}

export { checkFilePath, uncontainedPathTrace };

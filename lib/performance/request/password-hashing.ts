import path from 'node:path';
import { ts } from '../../shared/analysis/compiler.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import { isTestSource } from '../analysis/review-context.js';
import type { CallExpression, Expression, MemberName, Node, SignatureDeclaration, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';
import { functionSummaries } from '../../shared/analysis/function-summaries.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { requiredModuleOf } from './commonjs-bindings.js';

const BCRYPT_PACKAGES = ['bcrypt', 'bcryptjs', '@node-rs/bcrypt', '@types/bcrypt', '@types/bcryptjs'];
const BCRYPT_MODULES = new Set(['bcrypt', 'bcryptjs', '@node-rs/bcrypt']);
const ARGON2_PACKAGES = ['@node-rs/argon2'];
const ARGON2_MODULES = new Set(ARGON2_PACKAGES);
// @node-rs/bcrypt 1 takes a numeric cost and 2 takes `{ cost }`, so its advice keeps the call's own
// arguments.
const NODE_RS_BCRYPT_PACKAGES = ['@node-rs/bcrypt'];
const NODE_RS_BCRYPT_MODULES = new Set(NODE_RS_BCRYPT_PACKAGES);
const CRYPTO_MODULES = new Set(['crypto', 'node:crypto']);
const asyncReplacements = new Map([
  ['hashSync', 'await bcrypt.hash(password, rounds)'],
  ['compareSync', 'await bcrypt.compare(password, hash)'],
  ['genSaltSync', 'await bcrypt.genSalt(rounds)'],
  ['verifySync', 'await bcrypt.verify(password, hash)'],
]);
// The argon2 package is async only; @node-rs/argon2 adds sync twins that take the same arguments.
const argon2SyncFunctions = new Set(['hashSync', 'hashRawSync', 'verifySync']);
// node-fs.cjs reports these when they sit directly in async code; this module adds the one-hop
// helper case.
const cryptoReplacements = new Map([
  ['scryptSync', 'await promisify(crypto.scrypt)(password, salt, keyLength)'],
  ['pbkdf2Sync', 'await promisify(crypto.pbkdf2)(password, salt, iterations, keyLength, digest)'],
]);
const requestParameterNames = new Set(['req', 'request']);
const PASSWORD_HASH_KIND = 'password-hash';
// A hash reached through this many project functions below the callee is reported by default;
// deeper is contextual.
const MAX_DEFAULT_HELPER_HOPS = 1;
const SYNC_HASH_PATTERN = /\b(?:hashSync|compareSync|genSaltSync|verifySync)\b/;
const syncHashPresence = new WeakMap<ProgramAdapter, boolean>();

function programHasSyncHash(program: ProgramAdapter): boolean {
  const cached = syncHashPresence.get(program);
  if (cached !== undefined) return cached;
  const sources = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const found = sources.some(
    (source) =>
      !source.isDeclarationFile &&
      !/[\\/]node_modules[\\/]/.test(source.fileName) &&
      SYNC_HASH_PATTERN.test(source.text),
  );
  syncHashPresence.set(program, found);
  return found;
}

// The wording of a sync call's async replacement and the time the sync call blocks for.
interface SyncHashAdvice {
  cost: string;
  replacement: string;
}

// node-fs.cjs keeps its async-owner walk private; this is the same idea widened to request
// handlers.
function isRequestHandler(node: SignatureDeclaration) {
  const [first] = node.parameters;
  return !!first && ts.isIdentifier(first.name) && requestParameterNames.has(first.name.text);
}

function requestPathOwner(call: CallExpression): SignatureDeclaration | undefined {
  for (let parent = call.parent; parent; parent = parent.parent) {
    if (ts.isFunctionLike(parent) && (isAsyncFunction(parent) || isRequestHandler(parent))) return parent;
  }
}

function runsOnRequestPath(call: CallExpression) {
  return !!requestPathOwner(call);
}

// The module an import or `require` binds the call's root identifier to, for projects whose package
// types are not installed.
function importedModule(callee: Expression, checker: CheckerAdapter): string | undefined {
  const root = ts.isPropertyAccessExpression(callee) ? ts.skipOuterExpressions(callee.expression) : callee;
  if (!ts.isIdentifier(root)) return;
  const declaration = checker.getSymbolAtLocation(root)?.declarations?.[0];
  if (!declaration) return;
  const statement = ts.findAncestor(declaration, ts.isImportDeclaration);
  if (!statement) return requiredModuleOf(declaration, checker);
  if (statement.importClause?.isTypeOnly || !ts.isStringLiteral(statement.moduleSpecifier)) return;
  return statement.moduleSpecifier.text;
}

// A call into one of `packages`: by the declaration's installed package, or by the import when the
// package types are missing.
function isPackageCall(
  call: CallExpression,
  checker: CheckerAdapter,
  packages: readonly string[],
  modules: ReadonlySet<string>,
) {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration) {
    const importedFrom = importedModule(call.expression, checker);
    return importedFrom !== undefined && modules.has(importedFrom);
  }
  const filename = normalizeSlashes(declaration.getSourceFile().fileName);
  const start = filename.lastIndexOf('/node_modules/');
  if (start < 0) return false;
  const withinModules = filename.slice(start + '/node_modules/'.length);
  return packages.some((name) => withinModules.startsWith(name + '/'));
}

function isBcryptCall(call: CallExpression, checker: CheckerAdapter) {
  return isPackageCall(call, checker, BCRYPT_PACKAGES, BCRYPT_MODULES);
}

function calledName(callee: Expression): MemberName | undefined {
  if (ts.isPropertyAccessExpression(callee)) return callee.name;
  if (ts.isIdentifier(callee)) return callee;
}

function receiverLabel(callee: Expression, fallback = 'bcrypt') {
  if (!ts.isPropertyAccessExpression(callee)) return fallback;
  const receiver = ts.skipOuterExpressions(callee.expression);
  return ts.isIdentifier(receiver) ? receiver.text : fallback;
}

function declarationName(node: Node): string | undefined {
  if ((ts.isFunctionDeclaration(node) || ts.isMethodDeclaration(node)) && node.name && ts.isIdentifier(node.name))
    return node.name.text;
  if ((ts.isArrowFunction(node) || ts.isFunctionExpression(node)) && ts.isVariableDeclaration(node.parent))
    return ts.isIdentifier(node.parent.name) ? node.parent.name.text : undefined;
}

// The named sync function or method whose own body makes the call, so its callers decide where it
// runs.
function syncHelper(call: CallExpression): SignatureDeclaration | undefined {
  const helper = ts.findAncestor(call.parent, ts.isFunctionLike);
  if (
    !helper ||
    isAsyncFunction(helper) ||
    ('asteriskToken' in helper && helper.asteriskToken) ||
    isRequestHandler(helper)
  )
    return;
  return declarationName(helper) ? helper : undefined;
}

function projectSources(program: ProgramAdapter): SourceFile[] {
  const sources = program?.getToolingSourceFiles?.() ?? program?.getSourceFiles?.() ?? [];
  return sources.filter(
    (source) =>
      !source.isDeclarationFile &&
      !/[\\/]node_modules[\\/]/.test(source.fileName) &&
      !isTestSource(normalizeSlashes(source.fileName)),
  );
}

function isSameDeclaration(candidate: Node | undefined, helper: Node) {
  return (
    !!candidate &&
    candidate.pos === helper.pos &&
    candidate.getSourceFile().fileName === helper.getSourceFile().fileName
  );
}

// The first project call to `helper` that itself runs on a request path: one hop up the call graph.
function findRequestPathCaller(
  helper: SignatureDeclaration,
  context: PerformanceRuleContext,
): CallExpression | undefined {
  const name = declarationName(helper);
  if (name === undefined) return;
  for (const source of projectSources(context.program)) {
    if (!source.text.includes(name)) continue;
    let caller: CallExpression | undefined;
    (function visit(node: Node): void {
      if (caller) return;
      if (
        ts.isCallExpression(node) &&
        calledName(node.expression)?.text === name &&
        runsOnRequestPath(node) &&
        isSameDeclaration(context.checker.getResolvedSignature(node)?.declaration, helper)
      )
        caller = node;
      else ts.forEachChild(node, visit);
    })(source);
    if (caller) return caller;
  }
}

// The caller comes from every project file, so the answer belongs to one program: a watch refresh
// reuses the helper's node when only another file changed.
const requestPathCallers = new WeakMap<ProgramAdapter, WeakMap<SignatureDeclaration, CallExpression | undefined>>();

function requestPathCaller(helper: SignatureDeclaration, context: PerformanceRuleContext) {
  if (!context.program) return;
  let callers = requestPathCallers.get(context.program);
  if (!callers) requestPathCallers.set(context.program, (callers = new WeakMap()));
  if (!callers.has(helper)) callers.set(helper, findRequestPathCaller(helper, context));
  return callers.get(helper);
}

function callerDescription(caller: CallExpression) {
  const owner = requestPathOwner(caller);
  const ownerName = owner && declarationName(owner);
  const sourceFile = caller.getSourceFile();
  const { line } = sourceFile.getLineAndCharacterOfPosition(caller.getStart(sourceFile));
  const location = `${path.basename(sourceFile.fileName)}:${line + 1}`;
  return ownerName ? `\`${ownerName}\` (${location})` : location;
}

function reportThroughHelper(
  node: CallExpression,
  name: MemberName,
  ruleId: string,
  { cost, replacement }: SyncHashAdvice,
  context: PerformanceRuleContext,
) {
  const helper = syncHelper(node);
  const caller = helper && requestPathCaller(helper, context);
  if (!caller) return;
  const helperName = declarationName(helper);
  context.report(
    name,
    ruleId,
    `\`${name.text}\` runs inside the sync helper \`${helperName}\`, which ${callerDescription(caller)} calls on a request path, so it blocks the event loop for the whole hash (${cost}), stalling every other request. Make \`${helperName}\` async with \`${replacement}\` and await it at each caller.`,
  );
}

function reportSyncHash(
  node: CallExpression,
  name: MemberName,
  label: string,
  hash: SyncHashAdvice,
  context: PerformanceRuleContext,
) {
  if (!runsOnRequestPath(node)) {
    reportThroughHelper(node, name, 'password-hash-sync-in-async', hash, context);
    return;
  }
  context.report(
    name,
    'password-hash-sync-in-async',
    `\`${label}.${name.text}\` blocks the event loop for the whole hash (${hash.cost}), stalling every other request. Use \`${hash.replacement}\`.`,
  );
}

// `await argon2.hash(password, options)` for `argon2.hashSync(password, options)`, and `await hash(...)`
// for a named import: the async twin of the same binding with the same arguments.
function sameArgumentsReplacement(node: CallExpression, name: MemberName) {
  const asyncName = name.text.replace(/Sync$/, '');
  const callee = ts.isPropertyAccessExpression(node.expression)
    ? `${node.expression.expression.getText()}.${asyncName}`
    : asyncName;
  return `await ${callee}(${node.arguments.map((argument) => argument.getText()).join(', ')})`;
}

function checkBcryptCall(node: CallExpression, name: MemberName, context: PerformanceRuleContext) {
  if (!isBcryptCall(node, context.checker)) return;
  const label = receiverLabel(node.expression);
  const template = asyncReplacements.get(name.text);
  if (template === undefined) return;
  const replacement = isPackageCall(node, context.checker, NODE_RS_BCRYPT_PACKAGES, NODE_RS_BCRYPT_MODULES)
    ? sameArgumentsReplacement(node, name)
    : template.replace('bcrypt.', `${label}.`);
  reportSyncHash(node, name, label, { cost: 'about 50–100 ms at cost 10', replacement }, context);
}

function checkArgon2Call(node: CallExpression, name: MemberName, context: PerformanceRuleContext) {
  const label = receiverLabel(node.expression, 'argon2');
  const replacement = sameArgumentsReplacement(node, name);
  reportSyncHash(node, name, label, { cost: 'tens of milliseconds at the default memory cost', replacement }, context);
}

function checkCryptoHashCall(node: CallExpression, name: MemberName, context: PerformanceRuleContext) {
  const importedFrom = importedModule(node.expression, context.checker);
  if (runsOnRequestPath(node) || importedFrom === undefined || !CRYPTO_MODULES.has(importedFrom)) return;
  const label = receiverLabel(node.expression, 'crypto');
  const template = cryptoReplacements.get(name.text);
  if (template === undefined) return;
  const replacement = template.replace('crypto.', `${label}.`);
  const hash: SyncHashAdvice = { cost: 'often tens of milliseconds', replacement };
  reportThroughHelper(node, name, 'node-sync-crypto-in-async', hash, context);
}

// A request-path call to a project function that reaches a sync bcrypt call through further
// helpers. A direct call inside the callee is reported at the bcrypt call itself, by
// reportThroughHelper.
function checkHashReachedThroughCallee(node: CallExpression, name: MemberName, context: PerformanceRuleContext) {
  if (!context.program || !programHasSyncHash(context.program) || !runsOnRequestPath(node)) return;
  const summary = functionSummaries(context.program).summaryOfCall(node);
  const hash = summary?.blocking.find((effect) => effect.kind === PASSWORD_HASH_KIND && effect.via.length > 0);
  if (!hash) return;
  const route = [name.text, ...hash.via].map((step) => `\`${step}\``).join(' -> ');
  const reason =
    hash.via.length > MAX_DEFAULT_HELPER_HOPS || !summary?.complete
      ? 'The sync hash sits several helpers below this request-path call, or the call chain was cut short, so confirm every helper runs on the request path before making them async.'
      : undefined;
  context.report(
    name,
    'password-hash-sync-in-async',
    `\`${name.text}()\` runs on a request path and reaches \`${hash.label}\` through ${route}, which blocks the event loop for the whole hash (about 50–100 ms at cost 10), stalling every other request. Make the helpers async with \`${asyncReplacements.get(hash.label)}\` and await each of them.`,
    reason,
  );
}

function checkPasswordHashing(node: CallExpression, context: PerformanceRuleContext) {
  const name = calledName(node.expression);
  if (!name) return;
  if (argon2SyncFunctions.has(name.text) && isPackageCall(node, context.checker, ARGON2_PACKAGES, ARGON2_MODULES))
    checkArgon2Call(node, name, context);
  else if (asyncReplacements.has(name.text)) checkBcryptCall(node, name, context);
  else if (cryptoReplacements.has(name.text)) checkCryptoHashCall(node, name, context);
  else checkHashReachedThroughCallee(node, name, context);
}

export { asyncReplacements, checkPasswordHashing, isBcryptCall };

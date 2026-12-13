// `weak-hash`: a request credential (session token, Authorization header, API key) hashed with MD5
// or SHA-1. Checksums, ETags and cache keys over other data stay quiet: only the credential source
// makes the digest security-relevant. Passwords belong to weak-password-hash.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { digestName, libraryInfo, nameWords, propertyKeyName, resolveConstant } from './shared.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { SecurityRuleContext, Trace } from '../../shared/types.js';

const ruleId = 'weak-hash';
const weakNodeAlgorithms = new Set(['md5', 'sha1']);
const weakWebAlgorithms = new Set(['sha-1']);
const weakDigestMentions = new WeakMap<SourceFile, boolean>();
// Objects whose `crypto` property is the global Web Crypto.
const globalScopes = new Set(['globalThis', 'window', 'self']);
// Words in a request source's label that name a credential.
const credentialWords = new Set([
  'authorization',
  'bearer',
  'session',
  'sid',
  'token',
  'secret',
  'apikey',
  'credential',
  'credentials',
]);
// Tokens that carry no authority: pagination cursors and anti-forgery tokens.
const notCredentialWords = new Set(['page', 'cursor', 'continuation', 'next', 'csrf', 'xsrf', 'captcha']);
// Passwords are reported by weak-password-hash.
const passwordWords = new Set(['pass', 'password', 'passwd', 'pwd']);
// A digest stored under one of these names is a lookup or display value, not a security check.
const nonSecurityUsePattern = /cache|etag|checksum|bucket|shard|color|colour|avatar|gravatar/i;

function isCredentialLabel(label: string) {
  const words = nameWords(label.replaceAll(/api[-_]?key/gi, 'apikey'));
  if (words.some((word) => passwordWords.has(word) || notCredentialWords.has(word))) return false;
  return words.some((word) => credentialWords.has(word));
}

function weakAlgorithm(
  argument: Expression | undefined,
  context: SecurityRuleContext,
  algorithms: Set<string>,
  normalize: (algorithm: string) => string,
) {
  if (!argument) return;
  let value = resolveConstant(argument, context.checker);
  // `subtle.digest({ name: 'SHA-1' }, data)`
  if (ts.isObjectLiteralExpression(value)) {
    const name = value.properties.find(
      (property) => ts.isPropertyAssignment(property) && propertyKeyName(property.name) === 'name',
    );
    if (!name || !ts.isPropertyAssignment(name)) return;
    value = resolveConstant(name.initializer, context.checker);
  }
  if (!ts.isStringLiteralLike(value)) return;
  return algorithms.has(normalize(value.text)) ? value.text : undefined;
}

// `X.pipe(createHash('md5'))` hashes what X streams; for `Readable.from([a, b])` that is its items.
function pipedInputs(hashCall: CallExpression): Expression[] {
  const pipe = hashCall.parent;
  if (!pipe || !ts.isCallExpression(pipe) || pipe.arguments[0] !== hashCall) return [];
  const callee = ts.skipOuterExpressions(pipe.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'pipe') return [];
  const source = ts.skipOuterExpressions(callee.expression);
  if (ts.isCallExpression(source) && ts.isPropertyAccessExpression(source.expression)) {
    const from = source.expression;
    const items = source.arguments[0] && ts.skipOuterExpressions(source.arguments[0]);
    if (from.name.text === 'from' && from.expression.getText().endsWith('Readable') && items)
      return ts.isArrayLiteralExpression(items) ? [...items.elements] : [items];
  }
  return [source];
}

// `createHash('sha1').update(a).update(b).digest('hex')`: the outermost call of the chain and every
// update argument.
function updateChain(hashCall: CallExpression): { top: Node; updates: Expression[] } {
  const updates: Expression[] = [];
  let top: Node = hashCall;
  for (;;) {
    const access = top.parent;
    const call = access?.parent;
    if (!access || !ts.isPropertyAccessExpression(access) || access.expression !== top) break;
    if (!call || !ts.isCallExpression(call) || call.expression !== access) break;
    if (access.name.text === 'update' && call.arguments[0]) updates.push(call.arguments[0]);
    top = call;
  }
  return { top, updates };
}

// The variable, property or assignment target the finished digest is stored under.
function storedUnder(top: Node): string | undefined {
  let current = top;
  while (
    current.parent &&
    (ts.isParenthesizedExpression(current.parent) ||
      ts.isAsExpression(current.parent) ||
      ts.isAwaitExpression(current.parent))
  )
    current = current.parent;
  const parent = current.parent;
  if (!parent) return;
  if (ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name)) return parent.name.text;
  if (ts.isPropertyAssignment(parent)) return propertyKeyName(parent.name);
  if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return parent.left.getText();
}

interface WeakDigest {
  algorithm: string;
  top: Node;
  inputs: readonly Expression[];
}

function nodeDigest(call: CallExpression, context: SecurityRuleContext): WeakDigest | undefined {
  const info = libraryInfo(call, context);
  if (info?.module !== 'crypto' || (info.method ?? info.exported) !== 'createHash') return;
  const algorithm = weakAlgorithm(call.arguments[0], context, weakNodeAlgorithms, digestName);
  if (!algorithm) return;
  const { top, updates } = updateChain(call);
  return { algorithm, top, inputs: [...updates, ...pipedInputs(call)] };
}

// An identifier bound to the `crypto` module as one of `exports`; `'*'` and `'default'` stand for the
// module itself.
function isCryptoImport(node: Expression, context: SecurityRuleContext, ...exports: string[]) {
  const binding = importedFrom(node, context.checker);
  return binding?.module === 'crypto' && exports.includes(binding.exported ?? '');
}

// An identifier bound to a global (no declaration in the project, or one in a declaration file such
// as lib.dom); a local `const window = {...}` shadows it.
function isGlobalBinding(node: Expression, context: SecurityRuleContext, names: ReadonlySet<string>) {
  if (!ts.isIdentifier(node) || !names.has(node.text)) return false;
  const declaration = context.checker.getSymbolAtLocation(node)?.declarations?.[0];
  return !declaration || declaration.getSourceFile().isDeclarationFile;
}

const globalCryptoNames = new Set(['crypto']);

// The global `crypto`.
function isGlobalCrypto(node: Expression, context: SecurityRuleContext) {
  return isGlobalBinding(node, context, globalCryptoNames);
}

// Web Crypto's `SubtleCrypto`: `crypto.subtle` on the global, `globalThis`/`window`/`self`, or the
// `crypto` module; `webcrypto.subtle`; or `subtle` imported from `crypto`.
function isSubtleCrypto(receiver: Expression, context: SecurityRuleContext) {
  if (ts.isIdentifier(receiver)) return isCryptoImport(receiver, context, 'subtle');
  if (!ts.isPropertyAccessExpression(receiver) || receiver.name.text !== 'subtle') return false;
  const owner = ts.skipOuterExpressions(receiver.expression);
  if (ts.isIdentifier(owner))
    return isGlobalCrypto(owner, context) || isCryptoImport(owner, context, '*', 'default', 'webcrypto');
  if (!ts.isPropertyAccessExpression(owner)) return false;
  const root = ts.skipOuterExpressions(owner.expression);
  if (owner.name.text === 'crypto') return isGlobalBinding(root, context, globalScopes);
  return owner.name.text === 'webcrypto' && isCryptoImport(root, context, '*', 'default');
}

// `crypto.subtle.digest('SHA-1', data)`, from the global or the `crypto` module's webcrypto.
function webDigest(call: CallExpression, context: SecurityRuleContext): WeakDigest | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'digest') return;
  if (!isSubtleCrypto(ts.skipOuterExpressions(callee.expression), context)) return;
  // WebCrypto accepts only the hyphenated names, in any letter case.
  const algorithm = weakAlgorithm(call.arguments[0], context, weakWebAlgorithms, (name) => name.toLowerCase());
  if (!algorithm || !call.arguments[1]) return;
  return { algorithm, top: call, inputs: [call.arguments[1]] };
}

function credentialTrace(inputs: readonly Expression[], context: SecurityRuleContext): Trace | undefined {
  for (const input of inputs) {
    const trace = context.taint.trace(input, 'sql');
    if (trace && isCredentialLabel(trace.label)) return trace;
  }
}

function mentionsWeakDigest(source: SourceFile) {
  const cached = weakDigestMentions.get(source);
  if (cached !== undefined) return cached;
  const mentioned = /md5|sha-?1/i.test(source.text);
  weakDigestMentions.set(source, mentioned);
  return mentioned;
}

function checkWeakHash(call: CallExpression, context: SecurityRuleContext) {
  if (!mentionsWeakDigest(context.sourceFile)) return;
  const digest = nodeDigest(call, context) ?? webDigest(call, context);
  if (!digest) return;
  if (nonSecurityUsePattern.test(storedUnder(digest.top) ?? '')) return;
  const trace = credentialTrace(digest.inputs, context);
  if (!trace) return;
  context.report(
    call,
    ruleId,
    `\`${trace.label}\` is hashed with ${digest.algorithm}, whose collisions are practical to compute. Use SHA-256 or stronger, or HMAC-SHA-256 with a server key when the digest identifies a credential.`,
    undefined,
    { taint: trace },
  );
}

export { checkWeakHash };

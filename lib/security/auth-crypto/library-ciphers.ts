// Weak ciphers through crypto-js and node-forge, and fixed IVs passed to WebCrypto `subtle.encrypt`.
import { ts } from '../../performance/engine/compiler.js';
import { isUnshadowedGlobal, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../bindings.js';
import { fileMentions, libraryInfo, resolveConstant, findProperty, referencesOf } from './shared.js';
import { isStaticInitializationVector } from './transport-and-ciphers.js';
import type { CallExpression, Expression, Node, PropertyAssignment, ShorthandPropertyAssignment } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const ecbReason = 'ECB mode encrypts equal blocks to equal output';
const fixedIvReason = 'a fixed IV makes equal messages encrypt identically';
// The crypto-js helpers matching Node's `des`, `rc4` and `bf` algorithms.
const brokenCryptoJsCiphers = new Set(['DES', 'TripleDES', 'RC4', 'RC4Drop', 'Blowfish']);
const cryptoJsSubpathCiphers = new Map([
  ['crypto-js/aes', 'AES'],
  ['crypto-js/tripledes', 'TripleDES'],
  ['crypto-js/rc4', 'RC4'],
  ['crypto-js/blowfish', 'Blowfish'],
]);
const forgeWeakAlgorithm = /^(?:3?DES-\w+|AES-ECB)$/i;
// WebCrypto algorithms whose per-message value must never repeat, and the parameter carrying it.
const webCryptoNonceParameter = new Map([
  ['AES-CBC', 'iv'],
  ['AES-GCM', 'iv'],
  ['AES-CTR', 'counter'],
]);

function reportWeakCipher(node: Node, reason: string, remedy: string, context: SecurityRuleContext) {
  context.report(node, 'insecure-cipher', `This cipher setup is weak (${reason}). ${remedy}`);
}

// `CryptoJS.DES` in `CryptoJS.DES.encrypt(...)`, `DES` imported from crypto-js, or the default
// export of a crypto-js cipher subpath.
function cryptoJsCipherName(call: CallExpression, context: SecurityRuleContext) {
  const info = libraryInfo(call, context);
  if (!info?.module?.startsWith('crypto-js') || (info.method !== 'encrypt' && info.method !== 'decrypt')) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  const wholeModule = info.exported === 'default' || info.exported === '*';
  if (info.module !== 'crypto-js')
    return wholeModule && ts.isIdentifier(receiver) ? cryptoJsSubpathCiphers.get(info.module) : undefined;
  if (!wholeModule) return ts.isIdentifier(receiver) ? info.exported : undefined;
  const isCipherMember =
    (ts.isPropertyAccessExpression(receiver) || ts.isElementAccessExpression(receiver)) &&
    ts.isIdentifier(ts.skipOuterExpressions(receiver.expression));
  return isCipherMember ? staticMemberName(receiver) : undefined;
}

// `mode: CryptoJS.mode.ECB` or `mode: mode.ECB` in the options of a crypto-js call.
function cryptoJsEcbMode(options: Expression | undefined, checker: CheckerAdapter) {
  const object = options && resolveConstant(options, checker);
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  const mode = findProperty(object, 'mode');
  if (!mode || !ts.isPropertyAssignment(mode)) return;
  const value = ts.skipOuterExpressions(mode.initializer);
  if (!(ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))) return;
  if (staticMemberName(value) !== 'ECB') return;
  const owner = ts.skipOuterExpressions(value.expression);
  const ownerName = ts.isIdentifier(owner) ? owner.text : staticMemberName(owner);
  return ownerName === 'mode' ? mode : undefined;
}

function checkCryptoJsCipher(call: CallExpression, context: SecurityRuleContext) {
  const name = cryptoJsCipherName(call, context);
  if (!name) return;
  const remedy = 'Use `CryptoJS.AES` in CBC or CTR mode with a random IV and a MAC, or WebCrypto AES-GCM.';
  if (brokenCryptoJsCiphers.has(name))
    return reportWeakCipher(call, `${name} is a broken or outdated cipher`, remedy, context);
  const ecb = cryptoJsEcbMode(call.arguments[2], context.checker);
  if (ecb) reportWeakCipher(ecb, ecbReason, remedy, context);
}

// `forge.cipher.createCipher('DES-CBC', key)` or `cipher.createCipher(...)` imported from
// node-forge. The finding sits on the algorithm, so the Node `aes-256-gcm` rewrite never applies.
function checkForgeCipher(call: CallExpression, context: SecurityRuleContext) {
  const info = libraryInfo(call, context);
  if (info?.module !== 'node-forge' || (info.method !== 'createCipher' && info.method !== 'createDecipher')) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  const viaCipherNamespace =
    info.exported === 'cipher' ? ts.isIdentifier(receiver) : staticMemberName(receiver) === 'cipher';
  const argument = call.arguments[0];
  const algorithm = argument && resolveConstant(argument, context.checker);
  if (!viaCipherNamespace || !algorithm || !ts.isStringLiteralLike(algorithm)) return;
  if (!forgeWeakAlgorithm.test(algorithm.text)) return;
  const reason = /-ECB$/i.test(algorithm.text) ? ecbReason : `${algorithm.text} is a broken or outdated cipher`;
  reportWeakCipher(argument, reason, 'Use `AES-GCM` with a random 12-byte IV per message.', context);
}

// `crypto.subtle`, `globalThis.crypto.subtle`, `subtle` or `webcrypto.subtle` from node:crypto, or a
// const holding one of them.
function isSubtleCrypto(expression: Expression, checker: CheckerAdapter): boolean {
  const value = resolveConstant(expression, checker);
  if (ts.isIdentifier(value)) {
    const binding = importedFrom(value, checker);
    return binding?.module === 'crypto' && binding.exported === 'subtle';
  }
  if (!(ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))) return false;
  if (staticMemberName(value) !== 'subtle') return false;
  return isWebCryptoObject(ts.skipOuterExpressions(value.expression), checker);
}

function isWebCryptoObject(owner: Expression, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(owner)) {
    if (isUnshadowedGlobal(owner, 'crypto', checker)) return true;
    const binding = importedFrom(owner, checker);
    return binding?.module === 'crypto' && ['default', '*', 'webcrypto'].includes(binding.exported ?? '');
  }
  if (!(ts.isPropertyAccessExpression(owner) || ts.isElementAccessExpression(owner))) return false;
  const member = staticMemberName(owner);
  const base = ts.skipOuterExpressions(owner.expression);
  if (member === 'crypto')
    return ['globalThis', 'window', 'self'].some((name) => isUnshadowedGlobal(base, name, checker));
  if (member !== 'webcrypto' || !ts.isIdentifier(base)) return false;
  const binding = importedFrom(base, checker);
  return binding?.module === 'crypto' && (binding.exported === 'default' || binding.exported === '*');
}

// The expression a `name: value` or shorthand `name` property holds.
function propertyValue(property: PropertyAssignment | ShorthandPropertyAssignment, checker: CheckerAdapter) {
  if (ts.isPropertyAssignment(property)) return property.initializer;
  const declaration = checker.getShorthandAssignmentValueSymbol(property)?.valueDeclaration;
  return declaration && ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name)
    ? declaration.name
    : undefined;
}

// `new Uint8Array(12)` stays zero and `new Uint8Array([1, 2, 3])` or `encoder.encode('...')` is
// fixed.
function isFixedByteArray(value: Expression, checker: CheckerAdapter) {
  if (ts.isNewExpression(value)) {
    const constructor = ts.skipOuterExpressions(value.expression);
    if (!isUnshadowedGlobal(constructor, 'Uint8Array', checker) || value.arguments?.length !== 1) return false;
    const source = ts.skipOuterExpressions(value.arguments[0]);
    return (
      ts.isNumericLiteral(source) ||
      (ts.isArrayLiteralExpression(source) && source.elements.every((element) => ts.isNumericLiteral(element)))
    );
  }
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  if (value.expression.name.text !== 'encode' || value.arguments.length !== 1) return false;
  const text = resolveConstant(value.arguments[0], checker);
  const encoder = resolveConstant(value.expression.expression, checker);
  return (
    ts.isStringLiteralLike(text) &&
    ts.isNewExpression(encoder) &&
    isUnshadowedGlobal(ts.skipOuterExpressions(encoder.expression), 'TextEncoder', checker)
  );
}

// `const iv = new Uint8Array(12); crypto.getRandomValues(iv)`: a buffer handed to a call or written
// through an index may be filled with random bytes before use.
function mayBeFilledLater(expression: Expression, context: SecurityRuleContext) {
  const identifier = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(identifier)) return false;
  const declaration = context.checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  return referencesOf(declaration.name, context.sourceFile, context.checker).some((reference) => {
    let use: Node = reference;
    while (ts.isOuterExpression(use.parent)) use = use.parent;
    const parent = use.parent;
    return (
      (ts.isCallExpression(parent) && parent.arguments.some((argument) => argument === use)) ||
      ((ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === use)
    );
  });
}

function checkWebCryptoEncrypt(call: CallExpression, context: SecurityRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!(ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee))) return;
  if (staticMemberName(callee) !== 'encrypt' || !call.arguments[0]) return;
  if (!fileMentions(context.sourceFile, ['subtle'])) return;
  const algorithm = resolveConstant(call.arguments[0], context.checker);
  if (!ts.isObjectLiteralExpression(algorithm)) return;
  const nameProperty = findProperty(algorithm, 'name');
  const nameValue = nameProperty && propertyValue(nameProperty, context.checker);
  const name = nameValue && resolveConstant(nameValue, context.checker);
  const parameter =
    name && ts.isStringLiteralLike(name) ? webCryptoNonceParameter.get(name.text.toUpperCase()) : undefined;
  const nonce = parameter && findProperty(algorithm, parameter);
  const nonceValue = nonce && propertyValue(nonce, context.checker);
  if (!nonce || !nonceValue || !isSubtleCrypto(callee.expression, context.checker)) return;
  const fixed = resolveConstant(nonceValue, context.checker);
  const isFixed = isFixedByteArray(fixed, context.checker) || isStaticInitializationVector(fixed, context);
  if (!isFixed || mayBeFilledLater(nonceValue, context)) return;
  reportWeakCipher(
    nonce,
    fixedIvReason,
    'Generate a new IV with `crypto.getRandomValues(new Uint8Array(12))` for every message.',
    context,
  );
}

function checkLibraryCipher(call: CallExpression, context: SecurityRuleContext) {
  if (fileMentions(context.sourceFile, ['crypto-js'])) checkCryptoJsCipher(call, context);
  if (fileMentions(context.sourceFile, ['node-forge'])) checkForgeCipher(call, context);
  checkWebCryptoEncrypt(call, context);
}

export { checkLibraryCipher };

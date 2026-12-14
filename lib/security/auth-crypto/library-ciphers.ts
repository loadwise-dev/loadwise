// Weak ciphers through crypto-js and node-forge, and fixed IVs passed to WebCrypto `subtle.encrypt`.
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import {
  effectiveProperty,
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { fileMentions, isWebCryptoObject, moduleBinding, resolveConstant, resolveStable } from './shared.js';
import { isStaticInitializationVector } from './node-ciphers.js';
import { hasRandomFill, mayChangeBeforeUse } from './value-changes.js';
import type {
  CallExpression,
  Expression,
  Node,
  ObjectLiteralExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
} from 'typescript';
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
const arithmeticOperators = syntaxKindSet(() => [
  ts.SyntaxKind.PlusToken,
  ts.SyntaxKind.MinusToken,
  ts.SyntaxKind.AsteriskToken,
  ts.SyntaxKind.SlashToken,
  ts.SyntaxKind.PercentToken,
  ts.SyntaxKind.AsteriskAsteriskToken,
]);
const maxFillExpressionDepth = 5;

function reportWeakCipher(node: Node, reason: string, remedy: string, context: SecurityRuleContext) {
  context.report(node, 'insecure-cipher', `This cipher setup is weak (${reason}). ${remedy}`);
}

function isWholeModule(binding: { exported?: string }) {
  return binding.exported === 'default' || binding.exported === '*';
}

// The receiver of `.encrypt()` or `.createCipher()`, through const aliases such as
// `const des = CryptoJS.DES`.
function methodReceiver(call: CallExpression, methods: readonly string[], checker: CheckerAdapter) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !methods.includes(callee.name.text)) return;
  return resolveConstant(callee.expression, checker);
}

// `CryptoJS.DES` in `CryptoJS.DES.encrypt(...)`, `DES` imported from crypto-js, or a crypto-js
// cipher subpath, imported or required.
function cryptoJsCipherName(call: CallExpression, context: SecurityRuleContext) {
  const receiver = methodReceiver(call, ['encrypt', 'decrypt'], context.checker);
  if (!receiver) return;
  const direct = moduleBinding(receiver, context.checker);
  if (direct?.module === 'crypto-js') return isWholeModule(direct) ? undefined : direct.exported;
  if (direct) return isWholeModule(direct) ? cryptoJsSubpathCiphers.get(direct.module) : undefined;
  if (!ts.isPropertyAccessExpression(receiver) && !ts.isElementAccessExpression(receiver)) return;
  const owner = moduleBinding(ts.skipOuterExpressions(receiver.expression), context.checker);
  return owner?.module === 'crypto-js' && isWholeModule(owner) ? staticMemberName(receiver) : undefined;
}

// The property that sets `key` once later properties and spreads apply; undefined when a spread or
// accessor may change it.
function effectiveSetting(object: ObjectLiteralExpression, key: string) {
  const property = effectiveProperty(object, key);
  if (
    property &&
    property !== 'unknown' &&
    (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property))
  )
    return property;
}

function ecbBinding(value: Expression, checker: CheckerAdapter): boolean {
  const direct = moduleBinding(value, checker);
  if (direct?.module === 'crypto-js/mode-ecb') return isWholeModule(direct);
  if (!ts.isIdentifier(value)) return false;
  const binding = checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || !ts.isObjectBindingPattern(binding.parent)) return false;
  const name = binding.propertyName ? staticPropertyName(binding.propertyName) : value.text;
  const variable = binding.parent.parent;
  if (
    name !== 'ECB' ||
    !ts.isVariableDeclaration(variable) ||
    !variable.initializer ||
    !hasBitFlag(variable.parent.flags, ts.NodeFlags.Const)
  )
    return false;
  const modes = resolveConstant(variable.initializer, checker);
  const modeBinding = moduleBinding(modes, checker);
  if (modeBinding?.module === 'crypto-js' && modeBinding.exported === 'mode') return true;
  if (!ts.isPropertyAccessExpression(modes) || modes.name.text !== 'mode') return false;
  const library = moduleBinding(ts.skipOuterExpressions(modes.expression), checker);
  return library?.module === 'crypto-js' && isWholeModule(library);
}

// `mode: CryptoJS.mode.ECB` or `mode: mode.ECB` in the options of a crypto-js call, also through a
// variable or a shorthand `{ mode }`.
function cryptoJsEcbMode(options: Expression | undefined, context: SecurityRuleContext) {
  const object = options && resolveStable(options, context);
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  const mode = effectiveSetting(object, 'mode');
  if (!mode) return;
  const value = resolveStable(propertyValue(mode), context);
  if (ecbBinding(value, context.checker)) return mode;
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
  const ecb = cryptoJsEcbMode(call.arguments[2], context);
  // `options.mode = CryptoJS.mode.CTR` before the call replaces the literal's mode.
  const options = call.arguments[2] && ts.skipOuterExpressions(call.arguments[2]);
  if (ecb && options && !mayChangeBeforeUse(options, context, options, call))
    reportWeakCipher(ecb, ecbReason, remedy, context);
}

// `forge.cipher.createCipher('DES-CBC', key)` or `cipher.createCipher(...)` imported from
// node-forge. The finding sits on the algorithm, so the Node `aes-256-gcm` rewrite never applies.
function checkForgeCipher(call: CallExpression, context: SecurityRuleContext) {
  const receiver = methodReceiver(call, ['createCipher', 'createDecipher'], context.checker);
  if (!receiver) return;
  const direct = moduleBinding(receiver, context.checker);
  const owner =
    !direct && (ts.isPropertyAccessExpression(receiver) || ts.isElementAccessExpression(receiver))
      ? moduleBinding(ts.skipOuterExpressions(receiver.expression), context.checker)
      : undefined;
  const viaCipherNamespace = direct
    ? direct.module === 'node-forge' && direct.exported === 'cipher'
    : owner?.module === 'node-forge' && isWholeModule(owner) && staticMemberName(receiver) === 'cipher';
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
    const binding = moduleBinding(value, checker);
    return binding?.module === 'crypto' && binding.exported === 'subtle';
  }
  if (!(ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))) return false;
  if (staticMemberName(value) !== 'subtle') return false;
  return isWebCryptoObject(ts.skipOuterExpressions(value.expression), checker);
}

// The expression a `name: value` or shorthand `name` property holds; the shorthand name resolves to
// its variable.
function propertyValue(property: PropertyAssignment | ShorthandPropertyAssignment): Expression {
  return ts.isPropertyAssignment(property) ? property.initializer : property.name;
}

// `TextEncoder` as the global or imported from node:util.
function isTextEncoder(expression: Expression, checker: CheckerAdapter) {
  const constructor = resolveConstant(expression, checker);
  if (isUnshadowedGlobal(constructor, 'TextEncoder', checker)) return true;
  if (ts.isPropertyAccessExpression(constructor) || ts.isElementAccessExpression(constructor)) {
    const binding = moduleBinding(resolveConstant(constructor.expression, checker), checker);
    return binding?.module === 'util' && isWholeModule(binding) && staticMemberName(constructor) === 'TextEncoder';
  }
  const binding = moduleBinding(constructor, checker);
  return binding?.module === 'util' && binding.exported === 'TextEncoder';
}

// `new Uint8Array(12)` or `new Uint8Array(IV_LENGTH)` stays zero and `new Uint8Array([1, 2, 3])` or
// `encoder.encode('...')` is fixed.
function isFixedByteArray(value: Expression, checker: CheckerAdapter) {
  if (ts.isNewExpression(value)) {
    const constructor = ts.skipOuterExpressions(value.expression);
    if (!isUnshadowedGlobal(constructor, 'Uint8Array', checker) || value.arguments?.length !== 1) return false;
    const source = resolveConstant(value.arguments[0], checker);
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
    isTextEncoder(ts.skipOuterExpressions(encoder.expression), checker)
  );
}

function isConstantNumber(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > maxFillExpressionDepth) return false;
  const value = resolveConstant(expression, checker);
  if (ts.isNumericLiteral(value)) return true;
  if (ts.isPrefixUnaryExpression(value))
    return (
      (value.operator === ts.SyntaxKind.PlusToken || value.operator === ts.SyntaxKind.MinusToken) &&
      isConstantNumber(value.operand, checker, depth + 1)
    );
  return (
    ts.isBinaryExpression(value) &&
    arithmeticOperators.has(value.operatorToken.kind) &&
    isConstantNumber(value.left, checker, depth + 1) &&
    isConstantNumber(value.right, checker, depth + 1)
  );
}

// A one-argument `.fill()` replaces every element with the same number or literal string.
function constantFillReceiver(value: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return;
  if (value.expression.name.text !== 'fill' || value.arguments.length !== 1) return;
  const fill = resolveConstant(value.arguments[0], checker);
  const receiver = ts.skipOuterExpressions(value.expression.expression);
  if (!ts.isCallExpression(receiver) && !ts.isNewExpression(receiver)) return;
  if (ts.isStringLiteralLike(fill) || isConstantNumber(fill, checker)) return receiver;
}

function checkWebCryptoEncrypt(call: CallExpression, context: SecurityRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!(ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee))) return;
  if (staticMemberName(callee) !== 'encrypt' || !call.arguments[0]) return;
  if (!fileMentions(context.sourceFile, ['subtle'])) return;
  const algorithm = resolveStable(call.arguments[0], context);
  if (!ts.isObjectLiteralExpression(algorithm)) return;
  const nameProperty = effectiveSetting(algorithm, 'name');
  const name = nameProperty && resolveConstant(propertyValue(nameProperty), context.checker);
  const parameter =
    name && ts.isStringLiteralLike(name) ? webCryptoNonceParameter.get(name.text.toUpperCase()) : undefined;
  const nonce = parameter && effectiveSetting(algorithm, parameter);
  if (!nonce || !isSubtleCrypto(callee.expression, context.checker)) return;
  const nonceValue = ts.skipOuterExpressions(propertyValue(nonce));
  const initializer = resolveStable(nonceValue, context);
  const filled = constantFillReceiver(initializer, context.checker);
  const fixed = filled ?? initializer;
  const isFixed =
    isFixedByteArray(fixed, context.checker) ||
    (isStaticInitializationVector(fixed, context) && (filled !== undefined || !hasRandomFill(fixed, context)));
  if (!isFixed || mayChangeBeforeUse(nonceValue, context, nonceValue, call)) return;
  // `algorithm.iv = randomIv` after the literal replaces the fixed value.
  const argument = ts.skipOuterExpressions(call.arguments[0]);
  if (mayChangeBeforeUse(argument, context, argument, call)) return;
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

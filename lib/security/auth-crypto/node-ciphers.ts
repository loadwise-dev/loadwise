// Weak or misused Node `crypto` ciphers: deprecated `createCipher`, broken algorithms, ECB and fixed IVs.
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { fileMentions, libraryFunction, referencesOf, resolveConstant } from './shared.js';
import { importedFrom } from '../bindings.js';
import { hasRandomFill, mayChangeBeforeUse } from './value-changes.js';
import type { CallExpression, Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const brokenCipher = /^(?:des|des-ede|rc4|rc2|bf|blowfish|idea|cast5|rc5|seed)|-ecb$/i;
const cipherFunctions = new Set(['createCipher', 'createDecipher', 'createCipheriv', 'createDecipheriv']);
const aesKeyWrapAlgorithm = /^(?:id-)?aes(?:128|192|256)-wrap$/i;
const ivArgumentIndex = 2;

// Node's `Buffer`: the global or the export of node:buffer, not a local class of that name.
function isNodeBuffer(receiver: Expression, checker: CheckerAdapter) {
  if (isUnshadowedGlobal(receiver, 'Buffer', checker)) return true;
  const binding = importedFrom(receiver, checker);
  return binding?.module === 'buffer' && binding.exported === 'Buffer';
}

// A fixed IV: a string literal, `Buffer.alloc(...)`, or `Buffer.from(<literal>, ...)`.
function isStaticInitializationVector(node: Expression, context: SecurityRuleContext) {
  const value = resolveConstant(node, context.checker);
  if (ts.isStringLiteralLike(value)) return true;
  if (ts.isNewExpression(value) && isUnshadowedGlobal(value.expression, 'Uint8Array', context.checker)) {
    const input = value.arguments?.[0];
    return (
      !!input &&
      (ts.isNumericLiteral(input) ||
        (ts.isArrayLiteralExpression(input) && input.elements.every((element) => ts.isNumericLiteral(element))))
    );
  }
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  const { expression: receiver, name } = value.expression;
  if (
    name.text === 'fill' &&
    value.arguments.length === 1 &&
    ts.isNumericLiteral(value.arguments[0]) &&
    ts.isCallExpression(receiver) &&
    ts.isPropertyAccessExpression(receiver.expression) &&
    receiver.expression.name.text === 'allocUnsafe' &&
    isNodeBuffer(receiver.expression.expression, context.checker)
  )
    return true;
  if (isUnshadowedGlobal(receiver, 'Uint8Array', context.checker)) {
    const input = value.arguments[0];
    return (
      name.text === 'from' &&
      value.arguments.length === 1 &&
      ts.isArrayLiteralExpression(input) &&
      input.elements.every((element) => ts.isNumericLiteral(element))
    );
  }
  if (!isNodeBuffer(receiver, context.checker)) return false;
  if (name.text === 'alloc') return true;
  const source = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
  return (
    name.text === 'from' &&
    Boolean(source) &&
    (ts.isStringLiteralLike(source) ||
      (ts.isArrayLiteralExpression(source) && source.elements.every((element) => ts.isNumericLiteral(element))))
  );
}

function isRfc3394DefaultIv(node: Expression, context: SecurityRuleContext) {
  const value = resolveConstant(node, context.checker);
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  const { expression: receiver, name } = value.expression;
  if (!isNodeBuffer(receiver, context.checker)) return false;
  if (name.text === 'alloc') {
    const size = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
    const fill = value.arguments[1] && ts.skipOuterExpressions(value.arguments[1]);
    return (
      Boolean(size && ts.isNumericLiteral(size) && Number(size.text) === 8) &&
      Boolean(fill && ts.isNumericLiteral(fill) && Number(fill.text) === 0xa6)
    );
  }
  if (name.text !== 'from') return false;
  const source = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
  const encoding = value.arguments[1] && ts.skipOuterExpressions(value.arguments[1]);
  if (
    source &&
    ts.isStringLiteralLike(source) &&
    encoding &&
    ts.isStringLiteralLike(encoding) &&
    encoding.text.toLowerCase() === 'hex'
  ) {
    return source.text.toLowerCase() === 'a6a6a6a6a6a6a6a6';
  }
  if (!source || !ts.isArrayLiteralExpression(source)) return false;
  return (
    source.elements.length === 8 &&
    source.elements.every((element) => ts.isNumericLiteral(element) && Number(element.text) === 0xa6)
  );
}

// Size checks and the IV argument of another cipher call only read the buffer.
function isReadOnlyIvUse(reference: Node) {
  let use = reference;
  while (ts.isOuterExpression(use.parent)) use = use.parent;
  const call = use.parent;
  if (ts.isPropertyAccessExpression(call) && call.expression === use)
    return call.name.text === 'length' || call.name.text === 'byteLength';
  if (!ts.isCallExpression(call) || call.arguments[ivArgumentIndex] !== use) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) ? callee.text : '';
  return cipherFunctions.has(name);
}

// A fixed IV that no `randomFillSync(iv)` or random `Buffer.alloc` fill replaces before the call.
function isFixedNodeIv(iv: Expression, call: CallExpression, context: SecurityRuleContext) {
  const value = resolveConstant(iv, context.checker);
  if (!isStaticInitializationVector(iv, context) || hasRandomFill(value, context)) return false;
  const argument = ts.skipOuterExpressions(iv);
  return ts.isStringLiteralLike(value) || !mayChangeBeforeUse(argument, context, argument, call, isReadOnlyIvUse);
}

function weaknessOf(name: string, call: CallExpression, context: SecurityRuleContext): string | undefined {
  if (name === 'createCipher' || name === 'createDecipher')
    return 'the deprecated `' + name + '` derives its key without a salt and uses no IV';
  const algorithmNode = call.arguments[0] && resolveConstant(call.arguments[0], context.checker);
  const algorithm = algorithmNode && ts.isStringLiteralLike(algorithmNode) ? algorithmNode.text : undefined;
  if (algorithm && brokenCipher.test(algorithm))
    return /-ecb$/i.test(algorithm)
      ? 'ECB mode encrypts equal blocks to equal output'
      : `${algorithm} is a broken or outdated cipher`;
  // Decryption must use the IV stored with the ciphertext, whatever it is.
  if (name === 'createCipheriv' && call.arguments[2] && isFixedNodeIv(call.arguments[2], call, context)) {
    if (algorithm && aesKeyWrapAlgorithm.test(algorithm) && isRfc3394DefaultIv(call.arguments[2], context))
      return undefined;
    return 'a fixed IV makes equal messages encrypt identically';
  }
}

// Only a broken algorithm or ECB on `createCipheriv` with a fresh IV can switch to `aes-256-gcm`
// by name: a decipher must keep reading existing data and a fixed IV would become a reused nonce.
function upgradesToGcm(name: string, call: CallExpression, context: SecurityRuleContext) {
  const algorithm = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (name !== 'createCipheriv' || !algorithm || !ts.isStringLiteralLike(algorithm)) return false;
  const iv = call.arguments[ivArgumentIndex] && ts.skipOuterExpressions(call.arguments[ivArgumentIndex]);
  if (!iv || !ts.isCallExpression(iv) || !brokenCipher.test(algorithm.text)) return false;
  return libraryFunction(iv, context, ['crypto']) === 'randomBytes';
}

function literalBuffer(input: Expression | undefined, method: 'alloc' | 'from', checker: CheckerAdapter) {
  if (!input) return false;
  const value = resolveConstant(input, checker);
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  if (value.expression.name.text !== method || !isNodeBuffer(value.expression.expression, checker)) return false;
  return method === 'alloc'
    ? value.arguments.length > 0 && value.arguments.every(ts.isNumericLiteral)
    : value.arguments.length === 1 && ts.isStringLiteralLike(value.arguments[0]);
}

function isVectorRead(reference: Node, context: SecurityRuleContext) {
  const call = reference.parent;
  if (!ts.isCallExpression(call)) return false;
  const method = libraryFunction(call, context, ['assert', 'assert/strict', 'crypto', 'zlib']);
  return (
    method === 'deepEqual' ||
    method === 'deepStrictEqual' ||
    method === 'sign' ||
    method === 'verify' ||
    method === 'deflateSync'
  );
}

// Keep the warning actionable if the cipher escapes or processes any nonliteral input.
function vectorMessage(cipher: Identifier, context: SecurityRuleContext) {
  const { checker, sourceFile } = context;
  let message: Expression | undefined;
  for (const reference of referencesOf(cipher, sourceFile, checker)) {
    const access = reference.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== reference) return;
    const use = access.parent;
    if (!ts.isCallExpression(use) || use.expression !== access) return;
    if (access.name.text === 'final' || access.name.text === 'getAuthTag') continue;
    const input = use.arguments[0];
    if (message || access.name.text !== 'update' || !literalBuffer(input, 'from', checker)) return;
    if (mayChangeBeforeUse(input, context, input, use, (reference) => isVectorRead(reference, context))) return;
    message = resolveConstant(input, checker);
  }
  return message;
}

function testVectorReason(call: CallExpression, context: SecurityRuleContext) {
  const declaration = call.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || statement.modifiers || !ts.isSourceFile(statement.parent)) return;
  const { checker, sourceFile } = context;
  const [algorithm, key, iv] = call.arguments;
  if (!algorithm || !ts.isStringLiteralLike(algorithm) || !/^aes-(128|192|256)-gcm$/i.test(algorithm.text)) return;
  if (!literalBuffer(key, 'alloc', checker) || !literalBuffer(iv, 'alloc', checker)) return;
  if (mayChangeBeforeUse(key, context, key, call)) return;
  const message = vectorMessage(declaration.name, context);
  if (!message) return;
  for (const candidate of sourceFile.statements) {
    if (candidate.pos < statement.end || !ts.isExpressionStatement(candidate)) continue;
    const assertion = candidate.expression;
    if (!ts.isCallExpression(assertion) || assertion.arguments.length < 2) continue;
    if (resolveConstant(assertion.arguments[1], checker) !== message) continue;
    const method = libraryFunction(assertion, context, ['assert', 'assert/strict']);
    if (method === 'deepEqual' || method === 'deepStrictEqual')
      return 'This looks like a fixed cipher test vector. Keep it separate from application data.';
  }
}

function checkCipher(call: CallExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, ['crypto'])) return;
  const name = libraryFunction(call, context, ['crypto']);
  if (!name || !cipherFunctions.has(name)) return;
  const reason = weaknessOf(name, call, context);
  if (reason)
    context.report(
      call,
      'insecure-cipher',
      `This cipher setup is weak (${reason}). Use \`aes-256-gcm\` with a random 12-byte IV per message.`,
      name === 'createCipheriv' ? testVectorReason(call, context) : undefined,
      upgradesToGcm(name, call, context) ? { upgradesToGcm: true } : undefined,
    );
}

export { checkCipher, isStaticInitializationVector };

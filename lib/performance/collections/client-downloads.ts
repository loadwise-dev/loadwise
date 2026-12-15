// whole-payload-in-memory for downloads through HTTP clients whose bodies are not typed as a fetch
// `Response`: axios and got with a buffer `responseType`, got's `.buffer()`, undici `request` bodies and ky.
import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { referencesOf } from '../../security/auth-crypto/shared.js';
import { describeCall, isDefaultAxios, unchangedOptionsLiteral } from '../request/http-timeouts.js';
import { describeTimeoutCall } from '../request/http-client-timeouts.js';
import { isKyCall } from '../request/ky-calls.js';
import type {
  BindingElement,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Node,
  PropertyAccessExpression,
} from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

export interface ClientDownload {
  /** Every expression that holds the whole body; each must only be written out. */
  values: Node[];
  anchor: Node;
  /** A text body counts only when it goes to a file or stream, as for fetch. */
  textOnly: boolean;
  message: string;
}

const bodyReads = new Set(['arrayBuffer', 'blob', 'bytes', 'text']);
// Response fields that carry no payload; any other field (got's `rawBody`, for one) may hold it again.
const metadataFields = new Set(['status', 'statusText', 'statusCode', 'statusMessage', 'headers', 'url']);
const webStreamAdvice =
  '`await pipeline(Readable.fromWeb(response.body), createWriteStream(path))` (`node:stream`, `node:stream/promises`).';

function bufferedMessage(read: string, advice: string): string {
  return `\`${read}\` buffers the whole download in memory only to write it out again. Stream it: ${advice}`;
}

// The call an expression awaits, directly or through a `const`: `await got(url)` or `res` from `const res = await got(url)`.
function awaitedCall(expression: Expression, context: PerformanceRuleContext): CallExpression | undefined {
  let value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) value = constInitializer(value, context.checker) ?? value;
  if (ts.isAwaitExpression(value)) value = unwrapExpression(value.expression);
  return ts.isCallExpression(value) ? value : undefined;
}

function resolver(context: PerformanceRuleContext) {
  return (identifier: Node) => resolveImportedBinding(identifier, context.checker);
}

function isUndiciRequest(call: CallExpression, context: PerformanceRuleContext): boolean {
  if (describeTimeoutCall(call, resolver(context))?.library !== 'undici') return false;
  const callee = unwrapExpression(call.expression);
  if (!ts.isIdentifier(callee)) return staticMemberName(callee) === 'request';
  return resolveImportedBinding(callee, context.checker)?.exported === 'request';
}

// undici `request` bodies: `(await request(url)).body.text()`, `res.body` or a destructured `body`.
function isUndiciBody(receiver: Expression, context: PerformanceRuleContext): boolean {
  const value = unwrapExpression(receiver);
  if (ts.isPropertyAccessExpression(value)) {
    const response = value.name.text === 'body' && awaitedCall(value.expression, context);
    return !!response && isUndiciRequest(response, context);
  }
  if (!ts.isIdentifier(value)) return false;
  const declaration = context.checker.getSymbolAtLocation(value)?.declarations?.[0];
  if (!declaration || !ts.isBindingElement(declaration) || declaration.initializer) return false;
  if ((declaration.propertyName ?? declaration.name).getText() !== 'body') return false;
  const variable = declaration.parent.parent;
  if (!ts.isVariableDeclaration(variable) || !(variable.parent.flags & ts.NodeFlags.Const)) return false;
  const response = variable.initializer && awaitedCall(variable.initializer, context);
  return !!response && isUndiciRequest(response, context);
}

// `ky(url).arrayBuffer()`, `ky(url)['arrayBuffer']()`, `got(url).buffer()` and undici `body.arrayBuffer()`.
function bodyReadDownload(
  call: CallExpression,
  access: PropertyAccessExpression | ElementAccessExpression,
  context: PerformanceRuleContext,
) {
  const read = staticMemberName(access);
  if (read === undefined || call.arguments.length) return;
  const download = (advice: string): ClientDownload => ({
    values: [call],
    anchor: ts.isPropertyAccessExpression(access) ? access.name : access.argumentExpression,
    textOnly: read === 'text',
    message: bufferedMessage(`${read}()`, advice),
  });
  if (read === 'buffer' || read === 'text') {
    const request = unwrapExpression(access.expression);
    if (ts.isCallExpression(request) && describeTimeoutCall(request, resolver(context))?.library === 'got')
      return download('`await pipeline(got.stream(url), createWriteStream(path))` (`node:stream/promises`).');
  }
  if (!bodyReads.has(read)) return;
  const response = awaitedCall(access.expression, context);
  if (response && isKyCall(response, context.checker)) return download(webStreamAdvice);
  if (isUndiciBody(access.expression, context))
    return download(
      '`await pipeline(body, createWriteStream(path))` (`node:stream/promises`); the body is already a Node stream.',
    );
}

// The expressions that read the body field of an awaited response: `(await call).data`, `res.data`
// or a destructured `data`. Undefined when the response is used in a way the rule cannot follow.
function bodyFieldReads(response: Node, field: string, context: PerformanceRuleContext): Node[] | undefined {
  while (ts.isParenthesizedExpression(response.parent)) response = response.parent;
  const holder = response.parent;
  if (ts.isPropertyAccessExpression(holder) && holder.name.text === field) return [holder];
  if (!ts.isVariableDeclaration(holder) || !(holder.parent.flags & ts.NodeFlags.Const)) return;
  const scope = holder.getSourceFile();
  if (ts.isIdentifier(holder.name)) {
    const reads: Node[] = [];
    for (const use of referencesOf(holder.name, scope, context.checker)) {
      if (!ts.isPropertyAccessExpression(use.parent) || use.parent.expression !== use) return;
      const name = use.parent.name.text;
      if (name === field) reads.push(use.parent);
      else if (!metadataFields.has(name)) return;
    }
    return reads;
  }
  if (!ts.isObjectBindingPattern(holder.name)) return;
  const fieldName = (candidate: BindingElement) =>
    candidate.dotDotDotToken ? undefined : (candidate.propertyName ?? candidate.name).getText();
  const elements = holder.name.elements;
  if (elements.some((candidate) => fieldName(candidate) !== field && !metadataFields.has(fieldName(candidate) ?? '')))
    return;
  const element = elements.find((candidate) => fieldName(candidate) === field);
  if (!element || !ts.isIdentifier(element.name)) return;
  return referencesOf(element.name, scope, context.checker);
}

// `responseType: 'arraybuffer'` (axios) or `'buffer'` (got), in options written inline or held in a `const`
// whose `responseType` the file never writes.
function bufferResponseType(options: Expression | undefined, expected: string, context: PerformanceRuleContext) {
  let value = options && unwrapExpression(options);
  if (value && ts.isIdentifier(value)) value = unchangedOptionsLiteral(value, ['responseType'], context.checker);
  if (!value || !ts.isObjectLiteralExpression(value)) return;
  const property = effectiveProperty(value, 'responseType', { guardSpreadGetters: true });
  if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) return;
  const type = unwrapExpression(property.initializer);
  return ts.isStringLiteralLike(type) && type.text === expected ? property : undefined;
}

// `await axios.get(url, { responseType: 'arraybuffer' })` and `await got(url, { responseType: 'buffer' })`.
function responseTypeDownload(call: CallExpression, context: PerformanceRuleContext): ClientDownload | undefined {
  // Only awaited responses can reach bodyFieldReads. Avoid resolving imports for unrelated calls.
  let awaited: Node = call;
  while (ts.isParenthesizedExpression(awaited.parent)) awaited = awaited.parent;
  if (!ts.isAwaitExpression(awaited.parent)) return;
  const described = describeCall(call, (receiver) => isDefaultAxios(receiver, context));
  const axios = described?.library === 'axios' ? described : undefined;
  const got = axios ? undefined : describeTimeoutCall(call, resolver(context));
  const client = axios ?? (got?.library === 'got' ? got : undefined);
  if (!client) return;
  const [expected, field, advice] = axios
    ? [
        'arraybuffer',
        'data',
        "request `responseType: 'stream'` and `await pipeline(response.data, createWriteStream(path))`.",
      ]
    : ['buffer', 'body', '`await pipeline(got.stream(url), createWriteStream(path))` (`node:stream/promises`).'];
  const property = bufferResponseType(call.arguments[client.optionsIndex], expected, context);
  const values = property && bodyFieldReads(awaited.parent, field, context);
  if (!property || !values?.length) return;
  return { values, anchor: property, textOnly: false, message: bufferedMessage(property.getText(), advice) };
}

export function clientDownload(call: CallExpression, context: PerformanceRuleContext): ClientDownload | undefined {
  const callee = unwrapExpression(call.expression);
  return (
    (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)
      ? bodyReadDownload(call, callee, context)
      : undefined) ?? responseTypeDownload(call, context)
  );
}

// Whole files or bodies held in memory only to be written out again.
import { ts } from '../engine/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { enclosingRequestHandler } from '../request/request-handlers.js';
import { frameworkHandlerKind } from '../request/framework-request-handlers.js';
import { destructuredRequestBindings } from '../request/request-input-frameworks.js';
import { valueSymbol } from '../request/phase5-ast.js';
import { hasFunctionBody } from '../analysis/function-kinds.js';
import { clientDownload, type ClientDownload } from './client-downloads.js';
import type {
  ArrayBindingPattern,
  ArrayLiteralExpression,
  BindingName,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectBindingPattern,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyName,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

const PAYLOAD_RULE_ID = 'whole-payload-in-memory';
const REQUEST_SCOPED_NAMES = /^(?:res|response|reply|next|h)$/;

const FS_MODULE = /^(?:node:)?fs(?:\/promises)?$/;
const FS_READS = new Set(['readFile', 'readFileSync']);
const WHOLE_BODY_READS = new Set(['arrayBuffer', 'blob', 'text']);
const WRITE_SINKS = new Set(['writeFile', 'writeFileSync', 'appendFile', 'appendFileSync', 'write', 'end', 'send']);
const BYTE_WRAPPERS = new Set(['from']);

function identifierReferences(scope: Node, name: string, declaration?: Node): Identifier[] {
  const references: Identifier[] = [];
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && node.text === name && node !== declaration) references.push(node);
    ts.forEachChild(node, visit);
  })(scope);
  return references;
}

function importedModule(identifier: Identifier, checker: CheckerAdapter): string | undefined {
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!declaration) return;
  const statement = ts.findAncestor(declaration, ts.isImportDeclaration);
  if (statement && ts.isStringLiteral(statement.moduleSpecifier)) return statement.moduleSpecifier.text;
  const variable = ts.isVariableDeclaration(declaration) ? unwrap(declaration.initializer) : undefined;
  if (variable && ts.isCallExpression(variable) && variable.expression.getText() === 'require') {
    const [specifier] = variable.arguments;
    return specifier && ts.isStringLiteralLike(specifier) ? specifier.text : undefined;
  }
}

function isFsRead(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = call.expression;
  if (ts.isIdentifier(callee)) {
    const declaration = checker.getSymbolAtLocation(callee)?.declarations?.[0];
    const imported = declaration && ts.isImportSpecifier(declaration) && (declaration.propertyName ?? declaration.name);
    return !!imported && FS_READS.has(imported.text) && FS_MODULE.test(importedModule(callee, checker) ?? '');
  }
  if (!ts.isPropertyAccessExpression(callee) || !FS_READS.has(callee.name.text)) return false;
  let root: Node = unwrap(callee.expression);
  while (ts.isPropertyAccessExpression(root) && root.name.text === 'promises') root = unwrap(root.expression);
  return ts.isIdentifier(root) && FS_MODULE.test(importedModule(root, checker) ?? '');
}

function isPropertyNameIdentifier(node: Identifier): boolean {
  const parent = node.parent;
  return (
    (ts.isPropertyAccessExpression(parent) && parent.name === node) ||
    (ts.isPropertyAssignment(parent) && parent.name === node) ||
    (ts.isBindingElement(parent) && parent.propertyName === node) ||
    (ts.isPropertyDeclaration(parent) && parent.name === node) ||
    (ts.isPropertySignature(parent) && parent.name === node) ||
    (ts.isMethodDeclaration(parent) && parent.name === node)
  );
}

function mentionsAnySymbol(node: Node, symbols: ReadonlySet<SymbolAdapter>, checker: CheckerAdapter): boolean {
  let mentioned = false;
  (function visit(child: Node): void {
    if (mentioned) return;
    if (ts.isIdentifier(child)) {
      if (!isPropertyNameIdentifier(child)) {
        const symbol = valueSymbol(child, checker);
        if (symbol && symbols.has(symbol)) mentioned = true;
      }
      return;
    }
    ts.forEachChild(child, visit);
  })(node);
  return mentioned;
}

// Koa's context exposes the request input under these members. `ctx.state`, `ctx.app` and the
// response are server-side, so a path read through them is not chosen by the request.
const KOA_REQUEST_FIELDS = new Set([
  'query',
  'params',
  'request',
  'headers',
  'cookies',
  'url',
  'path',
  'querystring',
  'originalUrl',
  'href',
  'host',
  'hostname',
  'ip',
  'ips',
  'protocol',
  'secure',
  'method',
]);

type Mentions = (node: Node, symbols: ReadonlySet<SymbolAdapter>) => boolean;

// Whether a read of the context identifier touches a request member; reading the context whole
// stays conservative.
function isKoaRequestField(identifier: Identifier): boolean {
  const access = identifier.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== identifier) return true;
  return KOA_REQUEST_FIELDS.has(access.name.text);
}

// A Koa handler's request-derived symbols only count when the context is read through a request
// member, so `ctx.state.filePath` is not treated as a request-chosen path.
function koaMentions(handler: FunctionWithBody, checker: CheckerAdapter): Mentions | undefined {
  if (frameworkHandlerKind(handler) !== 'koa') return;
  const parameter = handler.parameters[0];
  const context =
    parameter && ts.isIdentifier(parameter.name) ? checker.getSymbolAtLocation(parameter.name) : undefined;
  if (!context) return;
  return (node, symbols) => {
    let mentioned = false;
    (function visit(child: Node): void {
      if (mentioned) return;
      if (ts.isIdentifier(child)) {
        if (!isPropertyNameIdentifier(child)) {
          const symbol = valueSymbol(child, checker);
          if (symbol && symbols.has(symbol) && (symbol !== context || isKoaRequestField(child))) mentioned = true;
        }
        return;
      }
      ts.forEachChild(child, visit);
    })(node);
    return mentioned;
  };
}

function requestMentions(handler: FunctionWithBody, checker: CheckerAdapter): Mentions {
  return koaMentions(handler, checker) ?? ((node, symbols) => mentionsAnySymbol(node, symbols, checker));
}

function propertyKeyName(node: PropertyName): string | undefined {
  if (ts.isIdentifier(node) || ts.isStringLiteralLike(node) || ts.isNumericLiteral(node)) return node.text;
  return undefined;
}

function objectPropertyExpression(
  object: ObjectLiteralExpression,
  keyName: string,
  symbols: ReadonlySet<SymbolAdapter>,
  checker: CheckerAdapter,
  mentions: Mentions,
): Expression | 'unknown' | undefined {
  for (let i = object.properties.length - 1; i >= 0; i -= 1) {
    const prop = object.properties[i];
    if (ts.isPropertyAssignment(prop)) {
      const propKey = propertyKeyName(prop.name);
      if (propKey === keyName) return prop.initializer;
      if (propKey === undefined && mentions(prop, symbols)) return 'unknown';
    } else if (ts.isShorthandPropertyAssignment(prop)) {
      if (prop.name.text === keyName) return prop.name;
    } else if (ts.isSpreadAssignment(prop)) {
      if (mentions(prop.expression, symbols)) return 'unknown';
    }
  }
  return undefined;
}

function addAllBindingSymbols(name: BindingName, symbols: Set<SymbolAdapter>, checker: CheckerAdapter): void {
  if (ts.isIdentifier(name)) {
    const symbol = checker.getSymbolAtLocation(name);
    if (symbol) symbols.add(symbol);
    return;
  }
  for (const element of name.elements) {
    if (!ts.isOmittedExpression(element)) addAllBindingSymbols(element.name, symbols, checker);
  }
}

function addObjectBindingSymbols(
  name: ObjectBindingPattern,
  value: ObjectLiteralExpression,
  symbols: Set<SymbolAdapter>,
  checker: CheckerAdapter,
  mentions: Mentions,
): void {
  const anyMentioned = mentions(value, symbols);
  for (const element of name.elements) {
    if (element.dotDotDotToken) {
      if (anyMentioned) addAllBindingSymbols(element.name, symbols, checker);
      continue;
    }
    const keyNode = element.propertyName ?? element.name;
    const keyName =
      ts.isObjectBindingPattern(keyNode) || ts.isArrayBindingPattern(keyNode) ? undefined : propertyKeyName(keyNode);
    if (keyName === undefined) {
      if (anyMentioned) addAllBindingSymbols(element.name, symbols, checker);
      continue;
    }
    const selected = objectPropertyExpression(value, keyName, symbols, checker, mentions);
    if (selected === 'unknown') {
      addAllBindingSymbols(element.name, symbols, checker);
    } else if (selected) {
      addBindingSymbols(element.name, selected, symbols, checker, mentions);
    } else if (element.initializer && mentions(element.initializer, symbols)) {
      addAllBindingSymbols(element.name, symbols, checker);
    }
  }
}

function addArrayBindingSymbols(
  name: ArrayBindingPattern,
  value: ArrayLiteralExpression,
  symbols: Set<SymbolAdapter>,
  checker: CheckerAdapter,
  mentions: Mentions,
): void {
  const anyMentioned = mentions(value, symbols);
  let spreadSeen = false;
  for (let i = 0; i < name.elements.length; i += 1) {
    const literalEl = value.elements[i];
    if (literalEl && ts.isSpreadElement(literalEl)) spreadSeen = true;
    const element = name.elements[i];
    if (ts.isOmittedExpression(element)) continue;
    if (element.dotDotDotToken) {
      const rest = spreadSeen ? value.elements : value.elements.slice(i);
      if (rest.some((el) => mentions(el, symbols))) {
        addAllBindingSymbols(element.name, symbols, checker);
      }
      continue;
    }
    if (spreadSeen) {
      if (anyMentioned) addAllBindingSymbols(element.name, symbols, checker);
      continue;
    }
    if (literalEl) {
      addBindingSymbols(element.name, literalEl, symbols, checker, mentions);
    } else if (element.initializer && mentions(element.initializer, symbols)) {
      addAllBindingSymbols(element.name, symbols, checker);
    }
  }
}

function addBindingSymbols(
  name: BindingName,
  initializer: Expression,
  symbols: Set<SymbolAdapter>,
  checker: CheckerAdapter,
  mentions: Mentions,
): void {
  if (ts.isIdentifier(name)) {
    if (mentions(initializer, symbols)) {
      const symbol = checker.getSymbolAtLocation(name);
      if (symbol) symbols.add(symbol);
    }
    return;
  }
  const value = unwrap(initializer);
  if (ts.isObjectBindingPattern(name) && ts.isObjectLiteralExpression(value)) {
    addObjectBindingSymbols(name, value, symbols, checker, mentions);
    return;
  }
  if (ts.isArrayBindingPattern(name) && ts.isArrayLiteralExpression(value)) {
    addArrayBindingSymbols(name, value, symbols, checker, mentions);
    return;
  }
  if (mentions(initializer, symbols)) addAllBindingSymbols(name, symbols, checker);
}

// Handler parameters (minus the response objects) and locals computed from them.
function requestDerivedSymbols(
  handler: FunctionWithBody,
  checker: CheckerAdapter,
  mentions: Mentions,
): Set<SymbolAdapter> {
  const symbols = new Set<SymbolAdapter>();
  for (const [index, parameter] of handler.parameters.entries()) {
    // Only a later parameter can be a response object; the first one carries the request or event,
    // whatever it is named.
    if (!ts.isIdentifier(parameter.name) || (index > 0 && REQUEST_SCOPED_NAMES.test(parameter.name.text))) continue;
    const symbol = checker.getSymbolAtLocation(parameter.name);
    if (symbol) symbols.add(symbol);
  }
  for (const binding of destructuredRequestBindings(handler)) {
    const symbol = checker.getSymbolAtLocation(binding);
    if (symbol) symbols.add(symbol);
  }
  (function visit(node: Node): void {
    if (ts.isVariableDeclaration(node) && node.initializer && mentions(node.initializer, symbols)) {
      addBindingSymbols(node.name, node.initializer, symbols, checker, mentions);
    }
    ts.forEachChild(node, visit);
  })(handler.body);
  return symbols;
}

const SMALL_TEXT_FILE_PATTERN = /['"]\.(?:ya?ml|json|toml|ini|tf|md)['"]|['"]Dockerfile['"]/;

function isParsedOrTransformedRead(call: CallExpression): boolean {
  const parent = skipByteWrappers(call).parent;
  if (ts.isCallExpression(parent)) {
    const calleeText = parent.expression.getText();
    if (/^(?:JSON\.parse|yaml\.load|toml\.parse|ini\.parse)$/i.test(calleeText)) return true;
  }
  const sourceFile = call.getSourceFile();
  const handler = enclosingRequestHandler(call);
  if (!handler || !hasFunctionBody(handler)) return false;
  const text = call.getText(sourceFile);
  return SMALL_TEXT_FILE_PATTERN.test(text);
}

function checkRequestFileRead(call: CallExpression, context: PerformanceRuleContext): void {
  const [path] = call.arguments;
  const handler = path && enclosingRequestHandler(call);
  if (
    !path ||
    !handler ||
    !hasFunctionBody(handler) ||
    !isFsRead(call, context.checker) ||
    ts.isStringLiteralLike(unwrap(path)) ||
    isParsedOrTransformedRead(call)
  )
    return;
  const mentions = requestMentions(handler, context.checker);
  if (!mentions(path, requestDerivedSymbols(handler, context.checker, mentions))) return;
  const handlerText = handler.body.getText();
  if (/\.endsWith\(\s*['"]\.(?:ya?ml|tf|json|md)['"]/.test(handlerText) && /\.split\(/.test(handlerText)) return;
  context.report(
    ts.isPropertyAccessExpression(call.expression) ? call.expression.name : call.expression,
    PAYLOAD_RULE_ID,
    'This reads a whole file chosen by the request into memory, so concurrent requests for large files hold every byte at once. Stream it instead: `await pipeline(createReadStream(path), response)` (`node:stream/promises`), and cap the size with `stat` when the file must be buffered.',
  );
}

// `Buffer.from(x)` or `new Uint8Array(x)` only change how the same bytes are viewed.
function skipByteWrappers(node: Node): Node {
  let current = node;
  for (let parent: Node | undefined = current.parent; parent; current = parent, parent = parent.parent) {
    if (ts.isOuterExpression(parent) || ts.isAwaitExpression(parent)) continue;
    const isWrapperCall =
      ts.isCallExpression(parent) &&
      parent.arguments[0] === current &&
      ts.isPropertyAccessExpression(parent.expression) &&
      BYTE_WRAPPERS.has(parent.expression.name.text);
    const isViewConstruction = ts.isNewExpression(parent) && parent.arguments?.[0] === current;
    if (!isWrapperCall && !isViewConstruction) break;
  }
  return current;
}

const FILE_OR_STREAM_SINKS = new Set(['writeFile', 'writeFileSync', 'appendFile', 'appendFileSync', 'write']);

function isWriteSink(call: CallExpression, argument: Node, fileOrStreamOnly = false): boolean {
  const callee = call.expression;
  const name = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) ? callee.text : '';
  const sinks = fileOrStreamOnly ? FILE_OR_STREAM_SINKS : WRITE_SINKS;
  return sinks.has(name) && call.arguments.some((candidate) => candidate === argument);
}

// True when the value is only handed to a write call, directly or through a local that is never
// used otherwise.
function isOnlyWrittenOut(value: Node, scope: Node, fileOrStreamOnly = false): boolean {
  const outer = skipByteWrappers(value);
  const parent = outer.parent;
  if (ts.isCallExpression(parent)) return isWriteSink(parent, outer, fileOrStreamOnly);
  if (!ts.isVariableDeclaration(parent) || parent.initializer !== outer || !ts.isIdentifier(parent.name)) return false;
  const uses = identifierReferences(scope, parent.name.text, parent.name);
  return (
    uses.length > 0 &&
    uses.every((use) => {
      const useOuter = skipByteWrappers(use);
      return ts.isCallExpression(useOuter.parent) && isWriteSink(useOuter.parent, useOuter, fileOrStreamOnly);
    })
  );
}

function isFetchResponse(receiver: Expression, checker: CheckerAdapter): boolean {
  return checker.getTypeAtLocation(receiver).getSymbol()?.name === 'Response';
}

function checkDownloadedBody(call: CallExpression, context: PerformanceRuleContext): void {
  const download = clientDownload(call, context) ?? fetchDownload(call, context.checker);
  const scope = download && ts.findAncestor(call, hasFunctionBody)?.body;
  if (!download || !scope || !download.values.every((value) => isOnlyWrittenOut(value, scope, download.textOnly)))
    return;
  context.report(download.anchor, PAYLOAD_RULE_ID, download.message);
}

function fetchDownload(call: CallExpression, checker: CheckerAdapter): ClientDownload | undefined {
  const access = call.expression;
  if (
    !ts.isPropertyAccessExpression(access) ||
    !WHOLE_BODY_READS.has(access.name.text) ||
    call.arguments.length ||
    !isFetchResponse(access.expression, checker)
  ) {
    return;
  }
  return {
    values: [call],
    anchor: access.name,
    textOnly: access.name.text === 'text',
    message: `\`${access.name.text}()\` buffers the whole download in memory only to write it out again. Stream it: \`await pipeline(Readable.fromWeb(response.body), createWriteStream(path))\` (\`node:stream\`, \`node:stream/promises\`).`,
  };
}

function pushesFromStream(pushCall: CallExpression): boolean {
  for (let node: Node | undefined = pushCall.parent; node; node = node.parent) {
    if (ts.isForOfStatement(node) && node.awaitModifier) return true;
    const isDataListener =
      ts.isFunctionLike(node) &&
      ts.isCallExpression(node.parent) &&
      ts.isPropertyAccessExpression(node.parent.expression) &&
      node.parent.expression.name.text === 'on' &&
      ts.isStringLiteralLike(node.parent.arguments[0]) &&
      node.parent.arguments[0].text === 'data';
    if (isDataListener) return true;
  }
  return false;
}

function accumulatesStream(chunks: Identifier, scope: Node): boolean {
  return identifierReferences(scope, chunks.text).some((use) => {
    const access = use.parent;
    const call = access.parent;
    return (
      ts.isPropertyAccessExpression(access) &&
      access.name.text === 'push' &&
      ts.isCallExpression(call) &&
      pushesFromStream(call)
    );
  });
}

function isBufferConcat(access: Node): boolean {
  return (
    ts.isPropertyAccessExpression(access) && access.name.text === 'concat' && access.expression.getText() === 'Buffer'
  );
}

function checkBufferedStream(
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
): void {
  const [chunks] = call.arguments;
  const chunkList = chunks && unwrap(chunks);
  if (!isBufferConcat(access) || !chunkList || !ts.isIdentifier(chunkList)) return;
  const scope = ts.findAncestor(call, hasFunctionBody)?.body;
  if (!scope || !accumulatesStream(chunkList, scope) || !isOnlyWrittenOut(call, scope)) return;
  context.report(
    access.name,
    PAYLOAD_RULE_ID,
    'The stream is collected into one Buffer only to be written out again, so memory use equals the payload size. Connect the streams instead: `await pipeline(source, destination)` (`node:stream/promises`).',
  );
}

/** Reports `whole-payload-in-memory` findings on call expressions. */
function checkWholePayload(node: CallExpression, context: PerformanceRuleContext): void {
  if (ts.isPropertyAccessExpression(node.expression)) checkBufferedStream(node, node.expression, context);
  checkDownloadedBody(node, context);
  checkRequestFileRead(node, context);
}

export { checkWholePayload, identifierReferences };

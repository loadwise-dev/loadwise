import { ts } from '../../shared/analysis/compiler.js';
import { typeFromPackage } from '../analysis/package-types.js';
import {
  effectiveProperty,
  importedMember,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { identifiersByName, isGlobalMethodCall, valueSymbol } from './phase5-ast.js';
import type {
  Block,
  CallExpression,
  FunctionLikeDeclaration,
  Identifier,
  Node,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const MAPPING_METHODS = new Set(['map', 'flatMap']);
const OUTPUT_METHODS = new Set(['push', 'write']);
// `redis.set(key, line)`, `queue.add(name, line)` or `storage.setItem(key, line)`: a store or queue keeps
// each item's own string.
const STORE_METHODS = new Set([
  'set',
  'setItem',
  'hset',
  'add',
  'publish',
  'send',
  'emit',
  'lpush',
  'rpush',
  'xadd',
  'put',
]);
// What a project `write()` or `push()` helper may hand its line to: a stream, array, file or response.
const HELPER_OUTPUT_CALLS = new Set([
  ...OUTPUT_METHODS,
  'appendFile',
  'appendFileSync',
  'end',
  'enqueue',
  'send',
  'writeFile',
  'writeFileSync',
  'writeSync',
]);

// The whole string expression that `node` is concatenated or interpolated into.
function enclosingText(node: Node): Node {
  let value = node;
  for (let parent = value.parent; ; value = parent, parent = parent.parent) {
    if (ts.isParenthesizedExpression(parent) || ts.isTemplateSpan(parent) || ts.isTemplateExpression(parent)) continue;
    if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.PlusToken) continue;
    return value;
  }
}

const consoleOutputMethods = new Set(['debug', 'error', 'info', 'log', 'warn']);
const loggerOutputMethods = new Set(['debug', 'error', 'info', 'log', 'warn', 'fatal', 'trace']);
const loggerReceiverPattern = /^(?:logger|log)$/i;

function isConsoleOutput(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    consoleOutputMethods.has(callee.name.text) &&
    isGlobalMethodCall(call, 'console', callee.name.text, checker)
  );
}

function isLoggerOutput(callee: Node): boolean {
  if (!ts.isPropertyAccessExpression(callee) || !loggerOutputMethods.has(callee.name.text)) return false;
  const receiver = unwrapExpression(callee.expression);
  const name = ts.isIdentifier(receiver)
    ? receiver.text
    : ts.isPropertyAccessExpression(receiver)
      ? receiver.name.text
      : undefined;
  return name !== undefined && (loggerReceiverPattern.test(name) || name.endsWith('Logger'));
}

// The call that receives `value` as an argument, and its callee.
function receivingCall(value: Node, allowWrappedCallee: boolean): { call: CallExpression; callee: Node } | undefined {
  const call = value.parent;
  if (!ts.isCallExpression(call) || !call.arguments.some((argument) => argument === value)) return undefined;
  return { call, callee: allowWrappedCallee ? unwrapExpression(call.expression) : call.expression };
}

// `stream.write(line)`, `chunks.push(line)`, `redis.set(key, line)` or `console.log(line)`.
function isMethodOutput(call: CallExpression, callee: Node, checker: CheckerAdapter): boolean {
  return (
    ts.isPropertyAccessExpression(callee) &&
    (OUTPUT_METHODS.has(callee.name.text) || STORE_METHODS.has(callee.name.text) || isConsoleOutput(call, checker))
  );
}

// A function this file or project declares, such as `function write(line) {}` or `const push = (row) => {}`.
function projectHelper(callee: Identifier, checker: CheckerAdapter): FunctionLikeDeclaration | undefined {
  let symbol = checker.getSymbolAtLocation(callee);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  // An overloaded function lists its body-less signatures before the implementation.
  const declaration = symbol?.declarations?.find((candidate) => !ts.isFunctionDeclaration(candidate) || candidate.body);
  if (!declaration || declaration.getSourceFile().isDeclarationFile) return undefined;
  if (ts.isFunctionDeclaration(declaration)) return declaration;
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return undefined;
  const initializer = unwrapExpression(declaration.initializer);
  return ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer) ? initializer : undefined;
}

// `fs.appendFileSync(file, line)`, `appendFileSync(file, line)` or `console.log(line)` inside a helper.
function isHelperOutput(call: CallExpression, callee: Node, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(callee)) return HELPER_OUTPUT_CALLS.has(callee.text);
  return (
    ts.isPropertyAccessExpression(callee) &&
    (HELPER_OUTPUT_CALLS.has(callee.name.text) || isConsoleOutput(call, checker))
  );
}

// The helper hands its first parameter straight to a stream, array, file, response or console call.
function forwardsToOutput(helper: FunctionLikeDeclaration, checker: CheckerAdapter): boolean {
  // A `this: Type` parameter only types the receiver; the line is the first real parameter.
  const parameter = helper.parameters.find(({ name }) => !ts.isIdentifier(name) || name.text !== 'this')?.name;
  if (!parameter || !ts.isIdentifier(parameter) || !helper.body) return false;
  const symbol = checker.getSymbolAtLocation(parameter);
  // An explicit stack keeps operator chains thousands deep off the call stack.
  const pending: Node[] = [helper.body];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (ts.isIdentifier(node) && node.text === parameter.text && valueSymbol(node, checker) === symbol) {
      const receiver = receivingCall(outermostTypeWrapper(enclosingText(outermostTypeWrapper(node))), true);
      if (receiver && isHelperOutput(receiver.call, receiver.callee, checker)) return true;
      continue;
    }
    ts.forEachChild(node, (child) => {
      pending.push(child);
    });
  }
  return false;
}

// A bare `write(line)` is a sink when it is injected, such as a stream writer passed in by the caller, or
// comes from a library. A project helper counts only when it forwards the line to a real output method,
// because one that collects or compares its argument leaves the repeated serialization in the loop.
function isBareOutput(callee: Identifier, checker: CheckerAdapter): boolean {
  if (!OUTPUT_METHODS.has(callee.text)) return false;
  const helper = projectHelper(callee, checker);
  return !helper || forwardsToOutput(helper, checker);
}

function isOutputArgument(value: Node, checker: CheckerAdapter, allowWrappedCallee = false): boolean {
  const receiver = receivingCall(value, allowWrappedCallee);
  if (!receiver) return false;
  if (ts.isIdentifier(receiver.callee)) return isBareOutput(receiver.callee, checker);
  return isMethodOutput(receiver.call, receiver.callee, checker);
}

const queryParameterMethods = new Set(['query', 'execute']);
const graphqlClientPackages = ['@urql/core', 'urql'];
const graphqlClientTypes = ['Client'];
const maxGraphqlWrapperHops = 2;
const maxGraphqlWrapperSpan = 4096;

// `manager.query(sql, [row.line, JSON.stringify(outcome)])`: the value is one bound parameter of this
// row's statement, so it cannot be serialized once for the whole loop.
function outermostTypeWrapper(node: Node): Node {
  let outer = node;
  while (
    ts.isParenthesizedExpression(outer.parent) ||
    ts.isAsExpression(outer.parent) ||
    ts.isSatisfiesExpression(outer.parent) ||
    ts.isTypeAssertionExpression(outer.parent) ||
    ts.isNonNullExpression(outer.parent)
  )
    outer = outer.parent;
  return outer;
}

function isQueryParameter(value: Node): boolean {
  const parameters = outermostTypeWrapper(value).parent;
  if (!ts.isArrayLiteralExpression(parameters)) return false;
  const argument = outermostTypeWrapper(parameters);
  const query = argument.parent;
  return (
    ts.isCallExpression(query) &&
    query.arguments.some((candidate) => candidate === argument) &&
    ts.isPropertyAccessExpression(query.expression) &&
    queryParameterMethods.has(query.expression.name.text)
  );
}

// A `const` whose only use is being pushed or written. Any other use makes the string reusable.
function isSavedForOutput(
  declaration: VariableDeclaration,
  checker: CheckerAdapter,
  allowWrappedCallee = false,
): boolean {
  const { name, parent: list } = declaration;
  if (!ts.isIdentifier(name) || (list.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return false;
  const statement = list.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const symbol = checker.getSymbolAtLocation(name);
  if (!symbol) return false;
  // The name alone also matches shadowing bindings, so each candidate is resolved.
  const references = (identifiersByName(statement.parent).get(name.text) ?? []).filter(
    (candidate) => candidate !== name && valueSymbol(candidate, checker) === symbol,
  );
  return references.length === 1 && isOutputArgument(enclosingText(references[0]), checker, allowWrappedCallee);
}

// Follow a serialized field through its enclosing value, such as a record built for each item.
function enclosingOutputValue(node: Node): Node {
  let value = enclosingText(node);
  for (let parent = value.parent; parent; value = parent, parent = parent.parent) {
    if (
      ts.isParenthesizedExpression(parent) ||
      ts.isPropertyAssignment(parent) ||
      ts.isObjectLiteralExpression(parent) ||
      ts.isArrayLiteralExpression(parent) ||
      ts.isAsExpression(parent) ||
      ts.isSatisfiesExpression(parent) ||
      ts.isTypeAssertionExpression(parent) ||
      ts.isNonNullExpression(parent) ||
      (ts.isConditionalExpression(parent) && (parent.whenTrue === value || parent.whenFalse === value))
    ) {
      continue;
    }
    return value;
  }
  return value;
}

function isFetchBody(value: Node, checker: CheckerAdapter): boolean {
  const body = outermostTypeWrapper(value);
  const property = body.parent;
  if (
    !ts.isPropertyAssignment(property) ||
    property.initializer !== body ||
    !ts.isObjectLiteralExpression(property.parent)
  )
    return false;
  const options = outermostTypeWrapper(property.parent);
  const send = options.parent;
  return (
    ts.isCallExpression(send) &&
    send.arguments[1] === options &&
    isUnshadowedGlobal(unwrapExpression(send.expression), 'fetch', checker) &&
    effectiveProperty(property.parent, 'body', { guardSpreadGetters: true }) === property
  );
}

function isGraphqlClient(receiver: Node, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(receiver);
  const type = checker.getTypeAtLocation(value);
  if (typeFromPackage(type, graphqlClientPackages, graphqlClientTypes)) return true;
  // A source-only workspace can still resolve both imports when the package types are absent.
  if (!(type.flags & ts.TypeFlags.Any) || !ts.isPropertyAccessExpression(value) || value.name.text !== 'value')
    return false;
  const ref = unwrapExpression(value.expression);
  if (!ts.isIdentifier(ref)) return false;
  const declaration = valueSymbol(ref, checker)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  const initializer = declaration.initializer && unwrapExpression(declaration.initializer);
  if (!initializer || !ts.isCallExpression(initializer)) return false;
  const factory = resolveImportedBinding(unwrapExpression(initializer.expression), checker);
  const clientType = initializer.typeArguments?.[0];
  if (factory?.module !== 'vue' || factory.exported !== 'ref' || !clientType || !ts.isTypeReferenceNode(clientType))
    return false;
  const client = resolveImportedBinding(clientType.typeName, checker);
  return client?.exported === 'Client' && graphqlClientPackages.includes(client.module);
}

// Only follow properties that survive in the output object. A later duplicate or spread can replace a field.
function enclosingGraphqlValue(node: Node): Node {
  let value = outermostTypeWrapper(node);
  while (true) {
    const property = value.parent;
    if (
      !(
        (ts.isPropertyAssignment(property) && property.initializer === value) ||
        (ts.isShorthandPropertyAssignment(property) && property.name === value)
      ) ||
      !ts.isObjectLiteralExpression(property.parent)
    )
      return value;
    const name = staticPropertyName(property.name);
    if (name === undefined || effectiveProperty(property.parent, name, { guardSpreadGetters: true }) !== property)
      return value;
    value = outermostTypeWrapper(property.parent);
  }
}

interface GraphqlOutputPath {
  readonly hops: number;
  readonly inField: boolean;
  readonly invokedTask: boolean;
  readonly helper?: FunctionLikeDeclaration;
}

const initialGraphqlOutputPath: GraphqlOutputPath = { hops: 0, inField: false, invokedTask: false };

function returnedFrom(value: Node, helper: FunctionLikeDeclaration | undefined): boolean {
  return (
    !!helper &&
    (helper.body === value ||
      (ts.isReturnStatement(value.parent) &&
        value.parent.expression === value &&
        ts.findAncestor(value.parent, ts.isFunctionLike) === helper))
  );
}

function taskStage(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node)) return false;
  const binding = importedMember(node.expression, checker);
  return (
    binding?.module === 'fp-ts/TaskEither' && (binding.exported === 'chainEitherK' || binding.exported === 'match')
  );
}

function taskIsInvoked(value: Node, state: GraphqlOutputPath, checker: CheckerAdapter): boolean {
  let result = outermostTypeWrapper(value);
  const pipe = result.parent;
  if (ts.isCallExpression(pipe) && pipe.arguments[0] === result) {
    const binding = importedMember(pipe.expression, checker);
    if (
      binding?.module === 'fp-ts/function' &&
      binding.exported === 'pipe' &&
      pipe.arguments.slice(1).every((stage) => taskStage(stage, checker))
    )
      result = outermostTypeWrapper(pipe);
  }
  return (
    (ts.isCallExpression(result.parent) && result.parent.expression === result) ||
    (state.invokedTask && returnedFrom(result, state.helper))
  );
}

function helperReferenceRuns(reference: Node, state: GraphqlOutputPath, checker: CheckerAdapter): boolean {
  const callback = ts.findAncestor(reference, ts.isFunctionLike);
  if (callback === state.helper) return true;
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return false;
  const value = outermostTypeWrapper(callback);
  if (ts.findAncestor(value.parent, ts.isFunctionLike) !== state.helper) return false;
  if (taskIsInvoked(value, state, checker)) return true;
  const wrapper = value.parent;
  if (!ts.isCallExpression(wrapper) || wrapper.arguments[0] !== value) return false;
  const binding = importedMember(wrapper.expression, checker);
  return (
    binding?.module === 'fp-ts/TaskEither' && binding.exported === 'tryCatch' && taskIsInvoked(wrapper, state, checker)
  );
}

function isConsumedGraphqlResult(call: CallExpression): boolean {
  const result = outermostTypeWrapper(call);
  const method = result.parent;
  return (
    ts.isPropertyAccessExpression(method) &&
    method.expression === result &&
    ['toPromise', 'subscribe'].includes(method.name.text) &&
    ts.isCallExpression(method.parent) &&
    method.parent.expression === method
  );
}

function isGraphqlVariablesOutput(
  value: Node,
  checker: CheckerAdapter,
  state: GraphqlOutputPath = initialGraphqlOutputPath,
): boolean {
  const field = outermostTypeWrapper(value);
  const input = enclosingGraphqlValue(value);
  const inField = state.inField || input !== field;
  const receiver = receivingCall(input, true);
  if (!receiver) return false;
  const { call, callee } = receiver;
  const argumentIndex = call.arguments.findIndex((argument) => argument === input);
  if (call.arguments.slice(0, argumentIndex).some(ts.isSpreadElement)) return false;
  if (ts.isPropertyAccessExpression(callee))
    return (
      argumentIndex === 1 &&
      inField &&
      ['mutation', 'query'].includes(callee.name.text) &&
      isGraphqlClient(callee.expression, checker) &&
      isConsumedGraphqlResult(call)
    );
  if (state.hops === maxGraphqlWrapperHops || !ts.isIdentifier(callee)) return false;
  const helper = projectHelper(callee, checker);
  if (!helper?.body || helper.body.end - helper.body.pos > maxGraphqlWrapperSpan) return false;
  const parameter = helper.parameters.filter(({ name }) => !ts.isIdentifier(name) || name.text !== 'this')[
    argumentIndex
  ];
  if (!parameter || parameter.dotDotDotToken || !ts.isIdentifier(parameter.name)) return false;
  const binding = valueSymbol(parameter.name, checker);
  if (!binding) return false;
  const references = (identifiersByName(helper.body).get(parameter.name.text) ?? []).filter(
    (reference) => valueSymbol(reference, checker) === binding,
  );
  if (references.length !== 1) return false;
  const next = { hops: state.hops + 1, inField, helper, invokedTask: taskIsInvoked(call, state, checker) };
  return helperReferenceRuns(references[0], next, checker) && isGraphqlVariablesOutput(references[0], checker, next);
}

function consoleDiagnosticCall(call: CallExpression, checker: CheckerAdapter): CallExpression | undefined {
  const argument = enclosingOutputValue(call);
  const diagnostic = argument.parent;
  if (!ts.isCallExpression(diagnostic) || !diagnostic.arguments.some((candidate) => candidate === argument)) return;
  if (isConsoleOutput(diagnostic, checker) || isLoggerOutput(unwrapExpression(diagnostic.expression)))
    return diagnostic;
}

function isRecordOutputRead(reference: Identifier, checker: CheckerAdapter): boolean {
  const output = enclosingOutputValue(reference);
  if (isOutputArgument(output, checker, true)) return true;
  const parent = output.parent;
  return (
    ts.isBinaryExpression(parent) &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    parent.right === output &&
    ts.isElementAccessExpression(parent.left)
  );
}

function isSavedForRecordOutput(call: CallExpression, loop: Node, checker: CheckerAdapter): boolean {
  let assigned: Node = enclosingText(call);
  while (
    ts.isParenthesizedExpression(assigned.parent) ||
    (ts.isConditionalExpression(assigned.parent) &&
      (assigned.parent.whenTrue === assigned || assigned.parent.whenFalse === assigned))
  ) {
    assigned = assigned.parent;
  }
  const assignment = assigned.parent;
  if (
    !ts.isBinaryExpression(assignment) ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    assignment.right !== assigned ||
    !ts.isIdentifier(assignment.left)
  )
    return false;
  const symbol = valueSymbol(assignment.left, checker);
  const declaration = symbol?.valueDeclaration;
  if (
    !symbol ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.getSourceFile() !== loop.getSourceFile() ||
    declaration.pos < loop.pos ||
    declaration.end > loop.end
  )
    return false;
  const scope = ts.isBlock(loop)
    ? loop
    : (ts.findAncestor(declaration, (node): node is Block | SourceFile => ts.isBlock(node) || ts.isSourceFile(node)) ??
      loop.getSourceFile());
  const references = (identifiersByName(scope).get(assignment.left.text) ?? []).filter(
    (candidate) => candidate !== declaration.name && valueSymbol(candidate, checker) === symbol,
  );
  let hasRead = false;
  for (const reference of references) {
    const parent = reference.parent;
    if (
      ts.isBinaryExpression(parent) &&
      parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      parent.left === reference
    )
      continue;
    if (!isRecordOutputRead(reference, checker)) return false;
    hasRead = true;
  }
  return hasRead;
}

// Serialization that forms each item's output cannot move out of the loop.
function isPerItemOutput(
  call: CallExpression,
  loop: Node,
  checker: CheckerAdapter,
  isDirectItemValue: () => boolean,
): boolean {
  const value = enclosingText(call);
  if (isQueryParameter(value) || isOutputArgument(value, checker) || isSavedForRecordOutput(call, loop, checker))
    return true;
  const direct = value.parent;
  if (ts.isVariableDeclaration(direct) && direct.initializer === value && isSavedForOutput(direct, checker))
    return true;
  const output = enclosingOutputValue(call);
  const parent = output.parent;
  const isAdditionalOutput =
    isFetchBody(value, checker) ||
    isOutputArgument(output, checker, true) ||
    (ts.isVariableDeclaration(parent) && parent.initializer === output && isSavedForOutput(parent, checker, true));
  if (isDirectItemValue() && (isAdditionalOutput || isGraphqlVariablesOutput(value, checker))) return true;
  if (!ts.isCallExpression(loop) || !ts.isPropertyAccessExpression(loop.expression)) return false;
  if (!MAPPING_METHODS.has(loop.expression.name.text)) return false;
  const callback = loop.arguments[0];
  if (
    ts.isArrowFunction(callback) &&
    !ts.isBlock(callback.body) &&
    ts.isExpression(output) &&
    unwrapExpression(callback.body) === unwrapExpression(output)
  ) {
    return true;
  }
  return ts.isReturnStatement(parent) && ts.findAncestor(parent, ts.isFunctionLike) === callback;
}

export { consoleDiagnosticCall, enclosingText, isPerItemOutput };

// next-client-fetched-page-content: a public Next.js page renders state that it fills from a
// `fetch` inside useEffect, so the server HTML that crawlers and link previews read lacks that content.
import { ts } from '../../../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  staticPropertyName,
  symbolOf,
  unwrapExpression,
} from '../../../shared/analysis/ast-semantics.js';
import { hasUseClientDirective } from '../../../shared/analysis/execution-context.js';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../../shared/types.js';
import type {
  ArrayBindingPattern,
  AwaitExpression,
  Block,
  CallExpression,
  Expression,
  FunctionExpression,
  ArrowFunction,
  Identifier,
  Node,
  ObjectLiteralElementLike,
  ParameterDeclaration,
  SourceFile,
} from 'typescript';
import { REACT_MODULES, effectCallback, importedName, walkAll } from '../frontend-helpers.js';
import { defaultExportedComponent, isPrivateRoute, nextRoute } from './next-routes.js';

const RULE_ID = 'next-client-fetched-page-content';
const PAGES_DATA_FUNCTIONS = new Set(['getServerSideProps', 'getStaticProps', 'getInitialProps']);
const PROMISE_CHAIN_METHODS = new Set(['then', 'catch', 'finally']);
// Words in a state name such as `hmacSession` or `csrfToken`: per-visitor credentials, not page content.
const CREDENTIAL_WORDS = new Set([
  'auth',
  'credential',
  'credentials',
  'csrf',
  'hmac',
  'jwt',
  'nonce',
  'secret',
  'session',
  'signature',
  'token',
]);
const CLIENT_FETCH_REASON =
  'Google renders JavaScript later, but other crawlers and link previews read only the server HTML; leave it when this content does not need to be indexed.';

// `[items, setItems]`: the state and setter names when both are plain identifiers.
function stateSetterNames(pattern: ArrayBindingPattern): { state: string; setter: string } | undefined {
  const [state, setter] = pattern.elements;
  if (!state || !setter || !ts.isBindingElement(state) || !ts.isBindingElement(setter)) return undefined;
  if (!ts.isIdentifier(state.name) || !ts.isIdentifier(setter.name)) return undefined;
  return { state: state.name.text, setter: setter.name.text };
}

function isCredentialName(name: string): boolean {
  return name.split(/(?=[A-Z])|[_\d]+/).some((word) => CREDENTIAL_WORDS.has(word.toLowerCase()));
}

// `const [items, setItems] = useState(...)` at the top of the component: setter name to state name.
function stateSetters(body: Block, checker: CheckerAdapter): Map<string, string> {
  const setters = new Map<string, string>();
  for (const statement of body.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      const initializer = unwrapExpression(declaration.initializer);
      if (!initializer || !ts.isCallExpression(initializer)) continue;
      if (importedName(initializer.expression, checker, REACT_MODULES) !== 'useState') continue;
      if (!ts.isArrayBindingPattern(declaration.name)) continue;
      const names = stateSetterNames(declaration.name);
      if (names && !isCredentialName(names.state)) setters.set(names.setter, names.state);
    }
  }
  return setters;
}

function usesPagesDataFunction(sourceFile: SourceFile): boolean {
  let found = false;
  walkAll(sourceFile, (node) => {
    if ((ts.isFunctionDeclaration(node) || ts.isVariableDeclaration(node)) && node.name && ts.isIdentifier(node.name))
      found ||= PAGES_DATA_FUNCTIONS.has(node.name.text);
    else if (ts.isPropertyAccessExpression(node)) found ||= node.name.text === 'getInitialProps';
  });
  return found;
}

function renderedInJsx(component: Node, name: string): boolean {
  let found = false;
  walkAll(component, (node) => {
    if (!found && ts.isJsxExpression(node))
      walkAll(node, (inner) => {
        found ||= ts.isIdentifier(inner) && inner.text === name;
      });
  });
  return found;
}

// A literal value, or a sign applied to one. `-1` is a literal, but `+response.total` derives its value from the
// response and therefore fills rendered content.
function isLiteralValue(expression: Node): boolean {
  const value = unwrapExpression(expression);
  return (
    ts.isLiteralExpression(value) ||
    ts.isNoSubstitutionTemplateLiteral(value) ||
    (ts.isPrefixUnaryExpression(value) && isLiteralValue(value.operand)) ||
    [ts.SyntaxKind.TrueKeyword, ts.SyntaxKind.FalseKeyword, ts.SyntaxKind.NullKeyword].includes(value.kind) ||
    (ts.isIdentifier(value) && value.text === 'undefined')
  );
}

// A `method` other than a literal GET makes the request a write (tracking, a form post), not page content. Options
// built elsewhere (a variable, a call, a spread) may set one, as may a shorthand `{ method }` or a computed key, so
// only a literal whose method is absent or a literal GET counts as a GET.
function emptyRequestBody(property: ObjectLiteralElementLike, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAssignment(property)) return false;
  const value = unwrapExpression(property.initializer);
  return value.kind === ts.SyntaxKind.NullKeyword || isUnshadowedGlobal(value, 'undefined', checker);
}

// A `fetch(new Request(url, { method: 'POST' }))` carries its method on the Request, so the fetch arguments and the
// Request arguments are read alike. A Request built elsewhere stays unknown.
function isGetRequest(args: readonly Expression[], checker: CheckerAdapter): boolean {
  const options = unwrapExpression(args[1]);
  if (!options) {
    const input = unwrapExpression(args[0]);
    return input && ts.isNewExpression(input) && input.arguments ? isGetRequest([...input.arguments], checker) : true;
  }
  if (!ts.isObjectLiteralExpression(options)) return false;
  const methodUnknown = options.properties.some(
    (property) =>
      ts.isSpreadAssignment(property) ||
      (!ts.isPropertyAssignment(property) &&
        property.name !== undefined &&
        staticPropertyName(property.name) === 'method') ||
      (property.name !== undefined && staticPropertyName(property.name) === undefined),
  );
  if (methodUnknown) return false;
  const body = options.properties.findLast((property) => property.name && staticPropertyName(property.name) === 'body');
  if (body && !emptyRequestBody(body, checker)) return false;
  const method = options.properties.findLast(
    (property) => ts.isPropertyAssignment(property) && staticPropertyName(property.name) === 'method',
  );
  if (!method || !ts.isPropertyAssignment(method)) return true;
  const value = unwrapExpression(method.initializer);
  return ts.isStringLiteralLike(value) && value.text.toUpperCase() === 'GET';
}

// The value a callback hands to the next step: the last returned expression, or an expression body.
function returnedValue(callback: ArrowFunction | FunctionExpression): Expression | undefined {
  const body = callback.body;
  return ts.isBlock(body) ? body.statements.findLast(ts.isReturnStatement)?.expression : body;
}

// A promise-chain callback that drops the response ends the chain even when a later receiver derives from it:
// `fetch(url).then((r) => r.json().then(() => cachedItems))` stores `cachedItems`, not the response.
function chainedCallbackPreserves(
  call: CallExpression,
  parameter: ParameterDeclaration,
  checker: CheckerAdapter,
): boolean {
  const callback = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return true;
  const [inner] = callback.parameters;
  if (inner && ts.isIdentifier(inner.name)) return preservesResponse(callback, inner, checker);
  const returned = returnedValue(callback);
  return returned !== undefined && isResponseChain(returned, parameter, checker);
}

function isResponseChain(
  value: Expression,
  parameter: ParameterDeclaration,
  checker: CheckerAdapter,
  visited = new Set<Node>(),
): boolean {
  let current: Expression | undefined = unwrapExpression(value);
  while (current) {
    if (ts.isAwaitExpression(current)) {
      current = unwrapExpression(current.expression);
      continue;
    }
    if (ts.isCallExpression(current)) {
      const callee: Expression | undefined = unwrapExpression(current.expression);
      if (!callee || !ts.isPropertyAccessExpression(callee)) return false;
      if (visited.has(current)) return false;
      visited.add(current);
      if (PROMISE_CHAIN_METHODS.has(callee.name.text) && !chainedCallbackPreserves(current, parameter, checker))
        return false;
      current = unwrapExpression(callee.expression);
      continue;
    }
    if (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) {
      current = unwrapExpression(current.expression);
      continue;
    }
    if (ts.isIdentifier(current)) {
      const symbol = checker.getSymbolAtLocation(current);
      if (symbol?.valueDeclaration === parameter) return true;
      if (visited.has(current)) return false;
      visited.add(current);
      const initializer = constInitializer(current, checker);
      if (initializer && initializer.end <= current.pos && enclosingFunction(initializer) === parameter.parent) {
        return isResponseChain(initializer, parameter, checker, visited);
      }
    }
    return false;
  }
  return false;
}

function preservesResponse(
  callback: ArrowFunction | FunctionExpression,
  parameter: ParameterDeclaration,
  checker: CheckerAdapter,
): boolean {
  const returned = returnedValue(callback);
  return returned !== undefined && isResponseChain(returned, parameter, checker);
}

// A `.then` parameter is response-backed only while the preceding callbacks return response-backed values. A `.then`
// whose callback is a reference rather than a function, such as `.then(setItems)`, hands that value on whole.
function chainedResponseParameters(fetchCall: CallExpression, checker: CheckerAdapter) {
  const parameters: ParameterDeclaration[] = [];
  let handoff: CallExpression | undefined;
  let current: Node = fetchCall;
  for (;;) {
    const access = current.parent;
    const call = access?.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== current) break;
    if (!PROMISE_CHAIN_METHODS.has(access.name.text) || !ts.isCallExpression(call) || call.expression !== access) break;
    current = call;
    if (access.name.text !== 'then') continue;
    const callback = unwrapExpression(call.arguments[0]);
    if (!callback) break;
    if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) {
      handoff = call;
      break;
    }
    const parameter = callback.parameters[0];
    if (!parameter || !ts.isIdentifier(parameter.name)) break;
    parameters.push(parameter);
    if (!preservesResponse(callback, parameter, checker)) break;
  }
  return { parameters, handoff };
}

function preservesChainedResponse(parent: Node, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(parent) || parent.name.text !== 'then') return true;
  const call = parent.parent;
  if (!ts.isCallExpression(call)) return false;
  const callback = unwrapExpression(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return false;
  const parameter = callback.parameters[0];
  return Boolean(parameter && ts.isIdentifier(parameter.name) && preservesResponse(callback, parameter, checker));
}

// The `await` this fetch is read through, such as `await fetch(url)` or `(await fetch(url)).json()`.
function awaitOf(fetchCall: CallExpression, checker: CheckerAdapter): AwaitExpression | undefined {
  let current: Node = fetchCall;
  for (let parent = current.parent; parent && !ts.isBlock(parent) && !ts.isFunctionLike(parent);) {
    if (ts.isAwaitExpression(parent) && parent.expression === current) return parent;
    if (
      ts.isParenthesizedExpression(parent) ||
      ts.isAsExpression(parent) ||
      ts.isNonNullExpression(parent) ||
      ts.isSatisfiesExpression(parent) ||
      ts.isTypeAssertionExpression(parent)
    ) {
      current = parent;
      parent = parent.parent;
      continue;
    }
    if (
      ts.isPropertyAccessExpression(parent) &&
      parent.expression === current &&
      PROMISE_CHAIN_METHODS.has(parent.name.text) &&
      ts.isCallExpression(parent.parent) &&
      parent.parent.expression === parent
    ) {
      if (!preservesChainedResponse(parent, checker)) break;
      current = parent.parent;
      parent = current.parent;
      continue;
    }
    break;
  }
}

function enclosingFunction(node: Node): Node | undefined {
  for (let current = node.parent; current; current = current.parent) if (ts.isFunctionLike(current)) return current;
}

// A `catch` block or `.catch(...)` callback stores an error message, not the content the request returns.
function inErrorHandler(node: Node, boundary: Node): boolean {
  let child = node;
  for (let current = node.parent; current && current !== boundary; current = current.parent) {
    if (ts.isCatchClause(current)) return true;
    if (
      ts.isCallExpression(current) &&
      current.arguments.some((argument) => argument === child) &&
      ts.isPropertyAccessExpression(current.expression) &&
      current.expression.name.text === 'catch'
    )
      return true;
    child = current;
  }
  return false;
}

// Follow the stored value and preceding local const initializers back to this await. Skip deferred callbacks and
// consts belonging to other functions.
function readsResponse(
  value: Expression,
  scope: Node | undefined,
  source: Node,
  matches: (node: Node) => boolean,
  checker: CheckerAdapter,
): boolean {
  const visited = new Set<Node>();
  const pending: Node[] = [value];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (matches(node)) return true;
    if (visited.has(node) || ts.isFunctionLike(node) || node.end < source.end) continue;
    visited.add(node);
    const initializer = ts.isIdentifier(node) ? constInitializer(node, checker) : undefined;
    if (initializer && initializer.end <= node.pos && enclosingFunction(initializer) === scope)
      pending.push(initializer);
    // A test can depend on the response while neither selected value contains it. A logical left operand is a test
    // too: `response && cached` stores `cached`, while `response || cached` can store the response itself.
    if (ts.isConditionalExpression(node)) pending.push(node.whenTrue, node.whenFalse);
    else if (ts.isBinaryExpression(node)) {
      const operator = node.operatorToken.kind;
      if (operator === ts.SyntaxKind.CommaToken || operator === ts.SyntaxKind.AmpersandAmpersandToken)
        pending.push(node.right);
      else if (operator === ts.SyntaxKind.BarBarToken || operator === ts.SyntaxKind.QuestionQuestionToken)
        pending.push(node.left, node.right);
      else
        ts.forEachChild(node, (child) => {
          pending.push(child);
        });
    } else
      ts.forEachChild(node, (child) => {
        pending.push(child);
      });
  }
  return false;
}

function readsResponseParameter(value: Expression, parameter: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const matches = (node: Node): boolean => {
    if (!ts.isIdentifier(node)) return false;
    const symbol = ts.isShorthandPropertyAssignment(node.parent)
      ? checker.getShorthandAssignmentValueSymbol(node.parent)
      : checker.getSymbolAtLocation(node);
    return symbol?.valueDeclaration === parameter;
  };
  return readsResponse(value, parameter.parent, parameter, matches, checker);
}

interface RenderedWrite {
  node: Node;
  state: string;
  value: Expression;
}

// The response must reach the stored value through an await, a promise-chain parameter or a `.then(setter)` handoff.
function runsAfterResponse(
  { node: setterCall, value }: RenderedWrite,
  { parameters, handoff }: ReturnType<typeof chainedResponseParameters>,
  awaited: AwaitExpression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (setterCall === handoff) return true;
  const scope = enclosingFunction(setterCall);
  if (parameters.some((parameter) => parameter.parent === scope && readsResponseParameter(value, parameter, checker)))
    return true;
  return (
    awaited !== undefined &&
    scope === enclosingFunction(awaited) &&
    readsResponse(value, scope, awaited, (node) => node === awaited, checker)
  );
}

// A write that stores `value` into component state: a React setter call, a Svelte `let` assignment, a Vue ref's `.value`.
type StateWrite = (node: Node) => { state: string; value: Expression } | undefined;

// The fetch a mount callback reaches whose response fills rendered state.
type ClientFetch = NonNullable<ReturnType<typeof contentFetch>>;

// Both framework reactivity checks use the receiver and added value of a single array push.
function componentWrite(node: Node) {
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return { target: unwrapExpression(node.left), value: node.right, append: false };
  if (!ts.isCallExpression(node) || node.arguments.length !== 1) return;
  const method = unwrapExpression(node.expression);
  if (!ts.isPropertyAccessExpression(method) || method.name.text !== 'push') return;
  const [argument] = node.arguments;
  return {
    target: unwrapExpression(method.expression),
    value: ts.isSpreadElement(argument) ? argument.expression : argument,
    append: true,
  };
}

function localFunctionName(node: Node): Node | undefined {
  if (ts.isFunctionDeclaration(node)) return node.name;
  if ((ts.isArrowFunction(node) || ts.isFunctionExpression(node)) && ts.isVariableDeclaration(node.parent))
    return node.parent.name;
}

function insideUnreferencedFunction(
  node: Node,
  boundary: Node,
  references: ReadonlySet<SymbolAdapter>,
  checker: CheckerAdapter,
): boolean {
  for (let scope = enclosingFunction(node); scope && scope !== boundary; scope = enclosingFunction(scope)) {
    const name = localFunctionName(scope);
    const symbol = name && checker.getSymbolAtLocation(name);
    if (symbol && !references.has(symbol)) return true;
  }
  return false;
}

function isCallee(node: Identifier): boolean {
  let current: Node = node;
  while (
    current.parent &&
    (ts.isParenthesizedExpression(current.parent) ||
      ts.isAsExpression(current.parent) ||
      ts.isNonNullExpression(current.parent) ||
      ts.isSatisfiesExpression(current.parent) ||
      ts.isTypeAssertionExpression(current.parent))
  ) {
    current = current.parent;
  }
  return Boolean(current.parent && ts.isCallExpression(current.parent) && current.parent.expression === current);
}

// The first GET fetch inside an effect or mount callback whose response is stored into rendered component state. A
// fetch that fills only state the component never renders, such as a config it logs, does not hide a later one.
function contentFetch(
  effectBody: Block | Expression,
  stateWrite: StateWrite,
  isFetch: (callee: Expression) => boolean,
  isRendered: (state: string) => boolean,
  checker: CheckerAdapter,
) {
  const fetchCalls: CallExpression[] = [];
  const writes: RenderedWrite[] = [];
  const calledFunctions = new Set<SymbolAdapter>();
  walkAll(effectBody, (node) => {
    if (
      ts.isIdentifier(node) &&
      !(
        (ts.isFunctionDeclaration(node.parent) || ts.isVariableDeclaration(node.parent)) &&
        node.parent.name === node
      ) &&
      isCallee(node)
    ) {
      const symbol = symbolOf(node, checker);
      if (symbol) calledFunctions.add(symbol);
    }
    if (ts.isCallExpression(node) && isFetch(unwrapExpression(node.expression))) {
      if (isGetRequest(node.arguments, checker)) fetchCalls.push(node);
      return;
    }
    const write = stateWrite(node);
    // `setLoading(false)` or `setError(null)` flags progress; the content is a value the request produced.
    if (write && !isLiteralValue(write.value) && !inErrorHandler(node, effectBody)) writes.push({ node, ...write });
  });
  for (const fetchCall of fetchCalls) {
    if (insideUnreferencedFunction(fetchCall, effectBody.parent, calledFunctions, checker)) continue;
    const chain = chainedResponseParameters(fetchCall, checker);
    const awaited = awaitOf(fetchCall, checker);
    const filledStates = new Set(
      writes.filter((write) => runsAfterResponse(write, chain, awaited, checker)).map(({ state }) => state),
    );
    if ([...filledStates].some(isRendered)) return { fetchCall };
  }
}

function checkClientFetchedContent(sourceFile: SourceFile, { checker, report }: PerformanceRuleContext): void {
  const route = nextRoute(sourceFile);
  if (!route || isPrivateRoute(route)) return;
  if (route.router === 'app' ? !hasUseClientDirective(sourceFile) : usesPagesDataFunction(sourceFile)) return;
  const component = defaultExportedComponent(sourceFile);
  if (!component?.body || !ts.isBlock(component.body)) return;
  const setters = stateSetters(component.body, checker);
  if (!setters.size) return;
  const setterCall: StateWrite = (node) => {
    if (!ts.isCallExpression(node) || !node.arguments.length) return;
    const callee = unwrapExpression(node.expression);
    const state = ts.isIdentifier(callee) ? setters.get(callee.text) : undefined;
    if (state) return { state, value: node.arguments[0] };
    // `promise.then(setItems)` stores whatever the promise resolves to.
    if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'then') return;
    const callback = unwrapExpression(node.arguments[0]);
    const handedState = ts.isIdentifier(callback) ? setters.get(callback.text) : undefined;
    return handedState ? { state: handedState, value: callee.expression } : undefined;
  };
  const isFetch = (callee: Expression) => isUnshadowedGlobal(callee, 'fetch', checker);
  const isRendered = (state: string) => renderedInJsx(component, state);
  walkAll(component.body, (node) => {
    if (!ts.isCallExpression(node)) return;
    const effect = effectCallback(node, checker);
    const found = effect && contentFetch(effect.body, setterCall, isFetch, isRendered, checker);
    if (!found) return;
    report(
      found.fetchCall,
      RULE_ID,
      'This page fetches the content it renders inside useEffect, so the server HTML that crawlers and link previews read has none of it. Fetch it on the server instead: in an async Server Component (move the interactive part into a client child), or with getStaticProps/getServerSideProps in the Pages Router.',
      CLIENT_FETCH_REASON,
    );
  });
}

export {
  CLIENT_FETCH_REASON,
  checkClientFetchedContent,
  componentWrite,
  contentFetch,
  isCredentialName,
  isGetRequest,
  isLiteralValue,
};
export type { ClientFetch, StateWrite };

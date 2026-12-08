// next-client-fetched-page-content: a public Next.js page renders state that it fills from a
// `fetch` inside useEffect, so the server HTML that crawlers and link previews read lacks that content.
import { ts } from '../../engine/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  staticPropertyName,
  unwrapExpression,
} from '../../../shared/analysis/ast-semantics.js';
import { hasUseClientDirective } from '../../../shared/analysis/execution-context.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type {
  ArrayBindingPattern,
  AwaitExpression,
  Block,
  CallExpression,
  Expression,
  Node,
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

function isLiteralValue(expression: Node): boolean {
  const value = unwrapExpression(expression);
  return (
    ts.isLiteralExpression(value) ||
    ts.isNoSubstitutionTemplateLiteral(value) ||
    ts.isPrefixUnaryExpression(value) ||
    [ts.SyntaxKind.TrueKeyword, ts.SyntaxKind.FalseKeyword, ts.SyntaxKind.NullKeyword].includes(value.kind) ||
    (ts.isIdentifier(value) && value.text === 'undefined')
  );
}

// A `method` other than a literal GET makes the request a write (tracking, a form post), not page content. Options
// built elsewhere (a variable, a call, a spread) may set one, as may a shorthand `{ method }` or a computed key, so
// only a literal whose method is absent or a literal GET counts as a GET.
function isGetRequest(fetchCall: CallExpression): boolean {
  const options = unwrapExpression(fetchCall.arguments[1]);
  if (!options) return true;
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
  const method = options.properties.findLast(
    (property) => ts.isPropertyAssignment(property) && staticPropertyName(property.name) === 'method',
  );
  if (!method || !ts.isPropertyAssignment(method)) return true;
  const value = unwrapExpression(method.initializer);
  return ts.isStringLiteralLike(value) && value.text.toUpperCase() === 'GET';
}

// The callbacks of `fetch(url).then(...).catch(...)`, which run only once the response arrives.
function chainedCallbacks(fetchCall: CallExpression): Node[] {
  const callbacks: Node[] = [];
  let current: Node = fetchCall;
  for (;;) {
    const access = current.parent;
    const call = access?.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== current) break;
    if (!PROMISE_CHAIN_METHODS.has(access.name.text) || !ts.isCallExpression(call) || call.expression !== access) break;
    callbacks.push(...call.arguments);
    current = call;
  }
  return callbacks;
}

// The `await` this fetch is read through, such as `await fetch(url)` or `(await fetch(url)).json()`.
function awaitOf(fetchCall: CallExpression): AwaitExpression | undefined {
  for (let node: Node = fetchCall.parent; node && !ts.isBlock(node) && !ts.isFunctionLike(node); node = node.parent)
    if (ts.isAwaitExpression(node)) return node;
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
function readsAwaited(value: Expression, awaited: AwaitExpression, checker: CheckerAdapter): boolean {
  const scope = enclosingFunction(awaited);
  const visited = new Set<Node>();
  const pending: Node[] = [value];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (node === awaited) return true;
    if (visited.has(node) || ts.isFunctionLike(node) || node.end < awaited.end) continue;
    visited.add(node);
    const initializer = ts.isIdentifier(node) ? constInitializer(node, checker) : undefined;
    if (initializer && initializer.end <= node.pos && enclosingFunction(initializer) === scope)
      pending.push(initializer);
    ts.forEachChild(node, (child) => {
      pending.push(child);
    });
  }
  return false;
}

interface RenderedWrite {
  node: Node;
  state: string;
  value: Expression;
}

// Promise-chain callbacks run with the response. An await also needs to supply the written value.
function runsAfterResponse(
  { node: setterCall, value }: RenderedWrite,
  fetchCall: CallExpression,
  checker: CheckerAdapter,
): boolean {
  const inside = (container: Node) => setterCall.pos >= container.pos && setterCall.end <= container.end;
  if (chainedCallbacks(fetchCall).some(inside)) return true;
  const awaited = awaitOf(fetchCall);
  return (
    awaited !== undefined &&
    enclosingFunction(setterCall) === enclosingFunction(awaited) &&
    readsAwaited(value, awaited, checker)
  );
}

// A write that stores `value` into component state: a React setter call, a Svelte `let` assignment, a Vue ref's `.value`.
type StateWrite = (node: Node) => { state: string; value: Expression } | undefined;

// The GET fetch inside an effect or mount callback whose response is stored into rendered component state.
function contentFetch(
  effectBody: Block,
  stateWrite: StateWrite,
  isFetch: (callee: Expression) => boolean,
  checker: CheckerAdapter,
) {
  const fetchCalls: CallExpression[] = [];
  const writes: RenderedWrite[] = [];
  walkAll(effectBody, (node) => {
    if (ts.isCallExpression(node) && isFetch(unwrapExpression(node.expression))) {
      if (isGetRequest(node)) fetchCalls.push(node);
      return;
    }
    const write = stateWrite(node);
    // `setLoading(false)` or `setError(null)` flags progress; the content is a value the request produced.
    if (write && !isLiteralValue(write.value) && !inErrorHandler(node, effectBody)) writes.push({ node, ...write });
  });
  for (const fetchCall of fetchCalls) {
    const filledStates = new Set(
      writes.filter((write) => runsAfterResponse(write, fetchCall, checker)).map(({ state }) => state),
    );
    if (filledStates.size) return { fetchCall, filledStates };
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
    return state ? { state, value: node.arguments[0] } : undefined;
  };
  const isFetch = (callee: Expression) => isUnshadowedGlobal(callee, 'fetch', checker);
  walkAll(component.body, (node) => {
    if (!ts.isCallExpression(node)) return;
    const effect = effectCallback(node, checker);
    const found = effect && contentFetch(effect.body, setterCall, isFetch, checker);
    if (!found || ![...found.filledStates].some((state) => renderedInJsx(component, state))) return;
    report(
      found.fetchCall,
      RULE_ID,
      'This page fetches the content it renders inside useEffect, so the server HTML that crawlers and link previews read has none of it. Fetch it on the server instead: in an async Server Component (move the interactive part into a client child), or with getStaticProps/getServerSideProps in the Pages Router.',
      CLIENT_FETCH_REASON,
    );
  });
}

export { CLIENT_FETCH_REASON, checkClientFetchedContent, contentFetch, isCredentialName, isLiteralValue };

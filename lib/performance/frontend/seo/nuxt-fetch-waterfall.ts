// nuxt-fetch-waterfall: a Nuxt component's `<script setup>` awaits one `useFetch`/`useAsyncData` and only then starts
// another whose arguments do not depend on the first, so server rendering pays both round trips in a row.
import { ts } from '../../engine/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  staticPropertyName,
  unwrapExpression,
} from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type { CallExpression, Expression, Node, ObjectLiteralElementLike, SourceFile, Statement } from 'typescript';
import { isGetRequest } from './client-fetched-content.js';
import { packageDependsOn, packageRootOf, scriptComponent } from './component-pages.js';
import { isNuxtGlobal } from './nuxt-globals.js';
import { nuxtPage, nuxtSsrDisabled } from './nuxt-routes.js';

const RULE_ID = 'nuxt-fetch-waterfall';
const DATA_COMPOSABLES = ['useFetch', 'useAsyncData'];
const BLOCKING_DEFAULTS = new Map([
  ['lazy', false],
  ['server', true],
  ['immediate', true],
]);

// The awaited expression of `const x = await …`, `const { data } = await …` or `await …;`.
function awaitedExpression(statement: Statement): Expression | undefined {
  let expression: Expression | undefined;
  if (ts.isExpressionStatement(statement)) expression = statement.expression;
  else if (ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1)
    expression = statement.declarationList.declarations[0].initializer;
  const awaited = unwrapExpression(expression);
  return awaited && ts.isAwaitExpression(awaited) ? unwrapExpression(awaited.expression) : undefined;
}

function keepsBlockingDefault(property: ObjectLiteralElementLike): boolean {
  if (ts.isSpreadAssignment(property) || !property.name) return false;
  const name = staticPropertyName(property.name);
  if (name === undefined) return false;
  const defaultValue = BLOCKING_DEFAULTS.get(name);
  if (defaultValue === undefined) return true;
  if (!ts.isPropertyAssignment(property)) return false;
  const defaultKind = defaultValue ? ts.SyntaxKind.TrueKeyword : ts.SyntaxKind.FalseKeyword;
  return unwrapExpression(property.initializer).kind === defaultKind;
}

// Every options object uses the defaults for the keys that determine request timing.
function blocksOnServer(call: CallExpression): boolean {
  return call.arguments.every((argument) => {
    const value = unwrapExpression(argument);
    if (!ts.isObjectLiteralExpression(value)) return true;
    return value.properties.every(keepsBlockingDefault);
  });
}

// useAsyncData can wrap writes or an arbitrary side effect. Only a directly returned GET is
// suitable for the concurrency advice.
function asyncDataReads(call: CallExpression, checker: CheckerAdapter): boolean {
  const handler = call.arguments
    .slice(0, 2)
    .map((argument) => unwrapExpression(argument))
    .find((argument) => argument && (ts.isArrowFunction(argument) || ts.isFunctionExpression(argument)));
  if (!handler) return false;
  let result: Expression | undefined;
  if (ts.isBlock(handler.body)) {
    const [statement] = handler.body.statements;
    if (handler.body.statements.length !== 1 || !ts.isReturnStatement(statement)) return false;
    result = unwrapExpression(statement.expression);
  } else result = unwrapExpression(handler.body);
  if (result && ts.isAwaitExpression(result)) result = unwrapExpression(result.expression);
  if (!result || !ts.isCallExpression(result)) return false;
  const callee = unwrapExpression(result.expression);
  return (
    (isUnshadowedGlobal(callee, 'fetch', checker) || isNuxtGlobal(callee, checker, '$fetch')) &&
    isGetRequest(result, checker)
  );
}

function dataCall(expression: Expression | undefined, checker: CheckerAdapter): CallExpression | undefined {
  if (!expression || !ts.isCallExpression(expression)) return;
  const composable = DATA_COMPOSABLES.find((name) => isNuxtGlobal(expression.expression, checker, name));
  if (!composable) return;
  const isRead = composable === 'useFetch' ? isGetRequest(expression, checker) : asyncDataReads(expression, checker);
  if (!isRead) return;
  // After the URL or key, only a handler function or an options literal: options built elsewhere (a variable, a
  // factory call) may set `lazy` or `server`.
  const optionsAreLiteral = expression.arguments.slice(1).every((argument) => {
    const value = unwrapExpression(argument);
    return ts.isObjectLiteralExpression(value) || ts.isArrowFunction(value) || ts.isFunctionExpression(value);
  });
  return optionsAreLiteral && blocksOnServer(expression) ? expression : undefined;
}

// True when the call reads what the earlier response produced, directly or through a local const that derives from
// it, including inside a URL factory such as `useFetch(() => `/api/${post.value.id}`)`. A local declared in between
// that does not come from the response — a constant locale or query value — leaves the two requests independent.
function readsEarlierResponse(call: CallExpression, previous: Statement, checker: CheckerAdapter): boolean {
  const matches = (node: Node): boolean =>
    ts.isIdentifier(node) &&
    (checker.getSymbolAtLocation(node)?.declarations ?? []).some(
      (declaration: Node) =>
        declaration.getSourceFile() === call.getSourceFile() &&
        declaration.pos >= previous.pos &&
        declaration.end <= previous.end,
    );
  const visited = new Set<Node>();
  const derives = (node: Node): boolean => {
    if (matches(node)) return true;
    if (visited.has(node)) return false;
    visited.add(node);
    const initializer = ts.isIdentifier(node) ? constInitializer(node, checker) : undefined;
    if (initializer && initializer.end <= node.pos) return derives(initializer);
    let found = false;
    ts.forEachChild(node, (child) => {
      if (!found) found = derives(child);
    });
    return found;
  };
  return call.arguments.some(derives);
}

function checkNuxtFetchWaterfall(sourceFile: SourceFile, { checker, report }: PerformanceRuleContext): void {
  const component = scriptComponent(sourceFile, '.vue');
  if (!component || !packageDependsOn(component.component, 'nuxt')) return;
  const page = nuxtPage(sourceFile);
  const root = page?.root ?? packageRootOf(component.component);
  if (root && nuxtSsrDisabled(root, page?.segments)) return;
  let previous: Statement | undefined;
  for (const statement of sourceFile.statements) {
    const awaited = awaitedExpression(statement);
    if (!awaited) {
      // A declaration is covered by the dependency check below; any other statement may write what the next request
      // reads (`authorId = post.value.authorId`).
      if (!ts.isVariableStatement(statement)) previous = undefined;
      continue;
    }
    const call = dataCall(awaited, checker);
    if (call && previous && !readsEarlierResponse(call, previous, checker))
      report(
        call,
        RULE_ID,
        'This component waits for one `useFetch`/`useAsyncData` before starting another that does not depend on it, so server rendering pays both round trips in a row. If both operations are independent reads, start them concurrently with `Promise.all([useFetch(urlA), useFetch(urlB)])` (or `useRequestFetch()` inside `useAsyncData`) so SSR still forwards request headers.',
        'Keep writes sequential when ordering matters. Check abort and error-handling requirements before starting reads concurrently.',
      );
    // Any other awaited step in between may be what the next request needs.
    previous = call ? statement : undefined;
  }
}

export { checkNuxtFetchWaterfall };

// nuxt-fetch-waterfall: a Nuxt component's `<script setup>` awaits one `useFetch`/`useAsyncData` and only then starts
// another whose arguments do not depend on the first, so server rendering pays both round trips in a row.
import path from 'node:path';
import { ts } from '../../../shared/analysis/compiler.js';
import { componentOfScript } from '../../../shared/analysis/component-scripts.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  staticPropertyName,
  unwrapExpression,
} from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../../shared/types.js';
import type { CallExpression, Expression, Node, ObjectLiteralElementLike, SourceFile, Statement } from 'typescript';
import { isGetRequest } from './client-fetched-content.js';
import { packageDependsOn, packageRootOf, readTextOutcome, scriptComponent } from './component-pages.js';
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
    isGetRequest(result.arguments, checker)
  );
}

function dataCall(expression: Expression | undefined, checker: CheckerAdapter): CallExpression | undefined {
  if (!expression || !ts.isCallExpression(expression)) return;
  const composable = DATA_COMPOSABLES.find((name) => isNuxtGlobal(expression.expression, checker, name));
  if (!composable) return;
  const isRead =
    composable === 'useFetch' ? isGetRequest(expression.arguments, checker) : asyncDataReads(expression, checker);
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
    if (initializer && initializer.getSourceFile() === node.getSourceFile() && initializer.end <= node.pos)
      return derives(initializer);
    let found = false;
    ts.forEachChild(node, (child) => {
      if (!found) found = derives(child);
    });
    return found;
  };
  return call.arguments.some(derives);
}

const CLIENT_ONLY_COMPONENT = /(?:^|[\\/])components[\\/].*\.client\.vue$/i;

// The extents of a component's `<script setup>` blocks in its own text, whose offsets match the virtual script.
// Only setup code runs per render; a plain `<script>` is module scope and has no server-rendering waterfall.
function setupRanges(component: string): Array<[number, number]> {
  const outcome = readTextOutcome(component);
  if (outcome.status !== 'ok') return [];
  const ranges: Array<[number, number]> = [];
  const opening = /<script\b[^>]*>/gi;
  for (let tag = opening.exec(outcome.text); tag; tag = opening.exec(outcome.text)) {
    if (!/\bsetup\b/i.test(tag[0])) continue;
    const closing = outcome.text.toLowerCase().indexOf('</script', opening.lastIndex);
    ranges.push([opening.lastIndex, closing === -1 ? outcome.text.length : closing]);
  }
  return ranges;
}

// Nuxt registers a `.client.vue` component under the components directory as client-only and renders a placeholder on
// the server, but a direct import of the file bypasses that wrapper, so only an unimported component is excluded.
function autoImportedClientOnly(component: string, program: ProgramAdapter): boolean {
  if (!CLIENT_ONLY_COMPONENT.test(component)) return false;
  const name = path.basename(component);
  const sources = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  return !sources.some((source) => source.text.includes(name) && componentOfScript(source.fileName) !== component);
}

// A declaration's initializer can write a variable the next request reads, such as `(authorId = post.value.authorId)`.
function writesInInitializer(statement: Statement): boolean {
  if (!ts.isVariableStatement(statement)) return false;
  let found = false;
  const visit = (node: Node): void => {
    if (found) return;
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    )
      found = true;
    else if (
      (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
      (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
    )
      found = true;
    else ts.forEachChild(node, visit);
  };
  for (const declaration of statement.declarationList.declarations)
    if (declaration.initializer) visit(declaration.initializer);
  return found;
}

function checkNuxtFetchWaterfall(sourceFile: SourceFile, { checker, program, report }: PerformanceRuleContext): void {
  const component = scriptComponent(sourceFile, '.vue');
  if (!component || !packageDependsOn(component.component, 'nuxt')) return;
  if (autoImportedClientOnly(component.component, program)) return;
  const setup = setupRanges(component.component);
  if (!setup.length) return;
  const inSetup = (statement: Statement): boolean => {
    const position = statement.getStart(sourceFile);
    return setup.some(([start, end]) => position >= start && position < end);
  };
  const page = nuxtPage(sourceFile);
  const root = page?.root ?? packageRootOf(component.component);
  if (root && nuxtSsrDisabled(root, page?.segments)) return;
  let previous: Statement | undefined;
  for (const statement of sourceFile.statements) {
    if (!inSetup(statement)) continue;
    const awaited = awaitedExpression(statement);
    if (!awaited) {
      // A declaration is covered by the dependency check below unless its initializer writes what the next request
      // reads; any other statement may write it too.
      if (!ts.isVariableStatement(statement) || writesInInitializer(statement)) previous = undefined;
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

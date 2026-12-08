// nuxt-fetch-waterfall: a Nuxt component's `<script setup>` awaits one `useFetch`/`useAsyncData` and only then starts
// another whose arguments do not depend on the first, so server rendering pays both round trips in a row.
import { ts } from '../../engine/compiler.js';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type { CallExpression, Expression, Node, SourceFile, Statement } from 'typescript';
import { packageDependsOn, scriptComponent } from './component-pages.js';
import { isNuxtGlobal } from './nuxt-globals.js';

const RULE_ID = 'nuxt-fetch-waterfall';
const DATA_COMPOSABLES = ['useFetch', 'useAsyncData'];
// Options under which the awaited call does not wait for the request on the server.
const NON_BLOCKING_OPTIONS = new Set(['lazy', 'server', 'immediate']);

// The awaited expression of `const x = await …`, `const { data } = await …` or `await …;`.
function awaitedExpression(statement: Statement): Expression | undefined {
  let expression: Expression | undefined;
  if (ts.isExpressionStatement(statement)) expression = statement.expression;
  else if (ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1)
    expression = statement.declarationList.declarations[0].initializer;
  const awaited = unwrapExpression(expression);
  return awaited && ts.isAwaitExpression(awaited) ? unwrapExpression(awaited.expression) : undefined;
}

// Every options object is a literal without the keys that make the call non-blocking.
function blocksOnServer(call: CallExpression): boolean {
  return call.arguments.every((argument) => {
    const value = unwrapExpression(argument);
    if (!ts.isObjectLiteralExpression(value)) return true;
    return value.properties.every(
      (property) =>
        !ts.isSpreadAssignment(property) &&
        // A quoted key (`'lazy': true`) or a computed one may name a non-blocking option too.
        !(property.name && NON_BLOCKING_OPTIONS.has(staticPropertyName(property.name) ?? 'lazy')),
    );
  });
}

function dataCall(expression: Expression | undefined, checker: CheckerAdapter): CallExpression | undefined {
  if (!expression || !ts.isCallExpression(expression)) return;
  const isComposable = DATA_COMPOSABLES.some((name) => isNuxtGlobal(expression.expression, checker, name));
  // After the URL or key, only a handler function or an options literal: options built elsewhere (a variable, a
  // factory call) may set `lazy` or `server`.
  const optionsAreLiteral = expression.arguments.slice(1).every((argument) => {
    const value = unwrapExpression(argument);
    return ts.isObjectLiteralExpression(value) || ts.isArrowFunction(value) || ts.isFunctionExpression(value);
  });
  return isComposable && optionsAreLiteral && blocksOnServer(expression) ? expression : undefined;
}

// True when the call reads a name declared between `from` and `to`, such as the earlier call's result.
function readsDeclarationsIn(call: CallExpression, from: number, to: number, checker: CheckerAdapter): boolean {
  let reads = false;
  const visit = (node: Node): void => {
    if (reads) return;
    if (ts.isIdentifier(node))
      reads = (checker.getSymbolAtLocation(node)?.declarations ?? []).some(
        (declaration: Node) =>
          declaration.getSourceFile() === call.getSourceFile() && declaration.pos >= from && declaration.end <= to,
      );
    ts.forEachChild(node, visit);
  };
  call.arguments.forEach(visit);
  return reads;
}

function checkNuxtFetchWaterfall(sourceFile: SourceFile, { checker, report }: PerformanceRuleContext): void {
  const component = scriptComponent(sourceFile, '.vue');
  if (!component || !packageDependsOn(component.component, 'nuxt')) return;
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
    if (call && previous && !readsDeclarationsIn(call, previous.pos, statement.pos, checker))
      report(
        call,
        RULE_ID,
        "This component waits for one `useFetch`/`useAsyncData` before starting another that does not depend on it, so server rendering pays both round trips in a row. Fetch both in one call, for example `useAsyncData('key', () => Promise.all([$fetch(urlA), $fetch(urlB)]))`.",
        'Check ordering, abort and error-handling requirements before starting the requests concurrently.',
      );
    // Any other awaited step in between may be what the next request needs.
    previous = call ? statement : undefined;
  }
}

export { checkNuxtFetchWaterfall };

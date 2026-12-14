import path from 'node:path';
import { ts } from '../shared/analysis/compiler.js';
import { staticPropertyName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { isPublicRoute, SVELTEKIT_PAGE_SERVER } from './route-action-predicates.js';
import { actionFunction, forwardedExport, resolveRouteValue, routeExports } from './route-action-values.js';
import { hasUnguardedWrite } from './route-action-auth.js';
import type { Node, ObjectLiteralExpression, SourceFile, SpreadAssignment } from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../shared/types.js';
import type { ActionFunction } from './route-action-values.js';

const RULE_ID = 'server-action-missing-auth';
const REMIX_ONLY_MODULE = /^@remix-run\/.+/;
const REACT_ROUTER_MODULE = /^(?:react-router|@react-router\/.+)$/;
const REMIX_ROUTE_PATH = /(?:^|[/\\])app[/\\]routes[/\\]/;
const SVELTEKIT_HOOKS = /^hooks\.server\.[cm]?[jt]s$/;
// Middleware exported by a React Router route runs before its action.
const ROUTE_MIDDLEWARE_EXPORTS = new Set(['middleware', 'unstable_middleware']);
const MESSAGE =
  'Route action updates or deletes data without an authentication or session check. A parent loader does not protect an action: check the session (for example `requireUser(request)` or `locals.user`) in the action itself.';
const MIDDLEWARE_REASON =
  'The route exports middleware that may authenticate requests before the action runs; check that it covers the write.';
const HOOKS_REASON =
  'A SvelteKit `hooks.server` file may reject unauthenticated requests before this action runs; check that it covers this route.';
const BUDGET_REASON =
  'Route action analysis reached its traversal budget before resolving all helpers or exports; verify that skipped paths are authenticated.';
const UNRESOLVED_SPREAD_REASON =
  'SvelteKit `actions` includes an unresolved object spread that may define unauthenticated action handlers; verify that spread actions check authentication.';

const hooksAuthByProgram = new WeakMap<ProgramAdapter, boolean>();

function importsModule(sourceFile: SourceFile, pattern: RegExp): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      pattern.test(statement.moduleSpecifier.text),
  );
}

function report(action: ActionFunction, anchor: Node, context: SecurityRuleContext, reason?: string): void {
  const result = hasUnguardedWrite(action, context.checker);
  if (!result.unguarded && !result.budgetExhausted) return;
  context.report(
    action.getSourceFile() === context.sourceFile ? action : anchor,
    RULE_ID,
    MESSAGE,
    reason ?? (result.budgetExhausted ? BUDGET_REASON : undefined),
  );
}

function checkRemixAction(sourceFile: SourceFile, exports: Map<string, Node>, context: SecurityRuleContext): void {
  const isRemixRoute =
    importsModule(sourceFile, REMIX_ONLY_MODULE) ||
    importsModule(sourceFile, REACT_ROUTER_MODULE) ||
    importsModule(sourceFile, /^\.\/\+types\//) ||
    REMIX_ROUTE_PATH.test(sourceFile.fileName);
  if (!isRemixRoute) return;
  let budgetExhausted = false;
  const noteBudget = () => {
    budgetExhausted = true;
  };
  const published = exports.get('action');
  const forwarded = published
    ? undefined
    : forwardedExport(sourceFile, 'action', context.checker, undefined, noteBudget);
  const value = published ?? forwarded?.value;
  if (!value) {
    if (budgetExhausted) context.report(sourceFile, RULE_ID, MESSAGE, BUDGET_REASON);
    return;
  }
  const action = resolveRouteValue(value, context.checker, true, noteBudget);
  if (!actionFunction(action)) {
    if (budgetExhausted) context.report(forwarded?.anchor ?? value, RULE_ID, MESSAGE, BUDGET_REASON);
    return;
  }
  const isReactRouterRoute =
    importsModule(sourceFile, REACT_ROUTER_MODULE) ||
    importsModule(sourceFile, /^\.\/\+types\//) ||
    (REMIX_ROUTE_PATH.test(sourceFile.fileName) &&
      !importsModule(sourceFile, REMIX_ONLY_MODULE) &&
      !importsModule(action.getSourceFile(), REMIX_ONLY_MODULE));
  const reason =
    isReactRouterRoute &&
    [...ROUTE_MIDDLEWARE_EXPORTS].some(
      (name) => exports.has(name) || forwardedExport(sourceFile, name, context.checker) !== undefined,
    )
      ? MIDDLEWARE_REASON
      : undefined;
  report(action, forwarded?.anchor ?? value, context, reason);
}

// The TypeScript 7 program lists its project sources only through getToolingSourceFiles.
function sourceFilesOf(program: ProgramAdapter): readonly SourceFile[] {
  return program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
}

// Any `hooks.server` file that reads a session or redirects may gate every route.
function hooksMayGateRoutes(program: ProgramAdapter): boolean {
  let gated = hooksAuthByProgram.get(program);
  if (gated === undefined) {
    gated = sourceFilesOf(program).some(
      (file) => SVELTEKIT_HOOKS.test(path.basename(file.fileName)) && /auth|session|user|redirect/i.test(file.text),
    );
    hooksAuthByProgram.set(program, gated);
  }
  return gated;
}

const MAX_SPREAD_DEPTH = 16;
const MAX_SPREAD_VISITS = 512;

interface CollectedActions {
  named: Map<string, Node>;
  uncertainNamed: Set<string>;
  anonymous: Set<Node>;
  uncertainAnonymous: Set<Node>;
  unresolvedSpreads: Set<Node>;
  truncated: boolean;
}

function collectSvelteKitActions(
  root: ObjectLiteralExpression,
  checker: CheckerAdapter,
  noteBudget: () => void,
): CollectedActions {
  const active = new Set<ObjectLiteralExpression>();
  const cache = new Map<ObjectLiteralExpression, CollectedActions>();
  const truncatedCache = new Map<ObjectLiteralExpression, Map<number, CollectedActions>>();
  let visits = 0;

  function mergeSpread(property: SpreadAssignment, collected: CollectedActions, depth: number): void {
    const target = resolveRouteValue(property.expression, checker, true, noteBudget);
    if (!ts.isObjectLiteralExpression(target)) {
      collected.unresolvedSpreads.add(property);
      return;
    }
    const nested = collect(target, depth + 1);
    if (nested.truncated) {
      for (const key of collected.named.keys()) collected.uncertainNamed.add(key);
      for (const node of collected.anonymous) collected.uncertainAnonymous.add(node);
      collected.truncated = true;
    }
    for (const [key, value] of nested.named) {
      collected.named.set(key, value);
      if (nested.uncertainNamed.has(key)) collected.uncertainNamed.add(key);
      else collected.uncertainNamed.delete(key);
    }
    for (const node of nested.anonymous) {
      collected.anonymous.add(node);
      if (nested.uncertainAnonymous.has(node)) collected.uncertainAnonymous.add(node);
      else collected.uncertainAnonymous.delete(node);
    }
    for (const node of nested.unresolvedSpreads)
      collected.unresolvedSpreads.add(node.getSourceFile() === property.getSourceFile() ? node : property);
  }

  function collect(object: ObjectLiteralExpression, depth: number): CollectedActions {
    const cached = cache.get(object) ?? truncatedCache.get(object)?.get(depth);
    if (cached) return cached;
    const collected: CollectedActions = {
      named: new Map(),
      uncertainNamed: new Set(),
      anonymous: new Set(),
      uncertainAnonymous: new Set(),
      unresolvedSpreads: new Set(),
      truncated: false,
    };
    if (active.has(object)) return collected;
    if (depth >= MAX_SPREAD_DEPTH || visits >= MAX_SPREAD_VISITS) {
      noteBudget();
      collected.truncated = true;
      return collected;
    }
    visits += 1;
    active.add(object);
    try {
      for (const property of object.properties) {
        if (ts.isSpreadAssignment(property)) {
          mergeSpread(property, collected, depth);
          continue;
        }
        const written = ts.isPropertyAssignment(property)
          ? unwrapExpression(property.initializer)
          : ts.isShorthandPropertyAssignment(property)
            ? property.name
            : property;
        const name =
          ts.isPropertyAssignment(property) ||
          ts.isShorthandPropertyAssignment(property) ||
          ts.isMethodDeclaration(property)
            ? staticPropertyName(property.name)
            : undefined;
        if (name !== undefined) {
          collected.named.set(name, written);
          collected.uncertainNamed.delete(name);
        } else {
          collected.anonymous.add(written);
        }
      }
    } finally {
      active.delete(object);
    }
    if (!collected.truncated) {
      cache.set(object, collected);
    } else {
      let byDepth = truncatedCache.get(object);
      if (!byDepth) {
        byDepth = new Map();
        truncatedCache.set(object, byDepth);
      }
      byDepth.set(depth, collected);
    }
    return collected;
  }

  return collect(root, 0);
}

function checkSvelteKitActions(sourceFile: SourceFile, exports: Map<string, Node>, context: SecurityRuleContext): void {
  if (!SVELTEKIT_PAGE_SERVER.test(path.basename(sourceFile.fileName))) return;
  let budgetExhausted = false;
  const noteBudget = () => {
    budgetExhausted = true;
  };
  const published = exports.get('actions');
  const forwarded = published
    ? undefined
    : forwardedExport(sourceFile, 'actions', context.checker, undefined, noteBudget);
  const value = published ?? forwarded?.value;
  if (!value) {
    if (budgetExhausted) context.report(sourceFile, RULE_ID, MESSAGE, BUDGET_REASON);
    return;
  }
  const anchor = forwarded?.anchor ?? value;
  const actions = resolveRouteValue(value, context.checker, true, noteBudget);
  if (!ts.isObjectLiteralExpression(actions)) {
    if (budgetExhausted) context.report(anchor, RULE_ID, MESSAGE, BUDGET_REASON);
    return;
  }
  const reason = hooksMayGateRoutes(context.program) ? HOOKS_REASON : undefined;
  const collected = collectSvelteKitActions(actions, context.checker, noteBudget);
  reportCollectedActions(collected, anchor, context, reason);
  if (budgetExhausted) context.report(anchor, RULE_ID, MESSAGE, reason ?? BUDGET_REASON);
}

function reportCollectedActions(
  collected: CollectedActions,
  anchor: Node,
  context: SecurityRuleContext,
  reason?: string,
) {
  const entries: Array<[Node, boolean]> = [
    ...[...collected.named.entries()].map(([name, written]): [Node, boolean] => [
      written,
      collected.uncertainNamed.has(name),
    ]),
    ...[...collected.anonymous].map((written): [Node, boolean] => [written, collected.uncertainAnonymous.has(written)]),
  ];
  for (const [written, uncertain] of entries) {
    const entryReason = reason ?? (uncertain ? BUDGET_REASON : undefined);
    let entryBudgetExhausted = false;
    const action = resolveRouteValue(written, context.checker, true, () => {
      entryBudgetExhausted = true;
    });
    if (actionFunction(action)) report(action, anchor, context, entryReason);
    else if (entryBudgetExhausted) {
      context.report(anchor, RULE_ID, MESSAGE, entryReason ?? BUDGET_REASON);
    }
  }
  for (const spread of collected.unresolvedSpreads) {
    const site = spread.getSourceFile() === context.sourceFile ? spread : anchor;
    context.report(site, RULE_ID, MESSAGE, reason ?? UNRESOLVED_SPREAD_REASON);
  }
}

function checkRouteActions(sourceFile: SourceFile, context: SecurityRuleContext): void {
  if (!/\baction|\bexport\s*\*/.test(sourceFile.text) || isPublicRoute(sourceFile.fileName)) return;
  const exports = routeExports(sourceFile);
  checkRemixAction(sourceFile, exports, context);
  checkSvelteKitActions(sourceFile, exports, context);
}

export { checkRouteActions };

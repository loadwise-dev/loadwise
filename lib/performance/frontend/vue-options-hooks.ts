// Vue Options API hooks for vue-watch-missing-cleanup: which `mounted` and teardown hooks are in effect after spreads,
// what each teardown runs, and whether it may release a resource that `mounted` started.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, symbolOf } from '../../shared/analysis/ast-semantics.js';
import { propertyName } from '../schema/ts-helpers.js';
import { calleeName, walkAll } from './frontend-helpers.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import { aliasTarget, mayExit } from './effect-cleanup.js';
import { isTimerGlobal } from './lifecycle-frameworks.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  SpreadAssignment,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const VUE_OPTIONS_TEARDOWN_HOOKS = new Set(['beforeUnmount', 'unmounted', 'beforeDestroy', 'destroyed']);

function optionsHookBody(property: ObjectLiteralElementLike): Node | undefined {
  if (ts.isMethodDeclaration(property)) return property.body;
  if (!ts.isPropertyAssignment(property)) return;
  const value = ts.skipOuterExpressions(property.initializer);
  return ts.isArrowFunction(value) || ts.isFunctionExpression(value) ? value.body : undefined;
}

// A computed key may name any hook, so it leaves the options unknown.
function addOption(effective: Map<string, ObjectLiteralElementLike>, property: ObjectLiteralElementLike): boolean {
  const name = propertyName(property);
  if (name !== undefined) effective.set(name, property);
  return name !== undefined;
}

// Each spread object's answer, so a file with many components spreading the same object is walked once per object.
const onlySpreadBySymbol = new WeakMap<object, boolean>();

// True when the file uses the object `name` holds only by spreading it, so no write can add or remove a hook first.
function onlySpread(name: Identifier, checker: CheckerAdapter): boolean {
  const symbol = symbolOf(name, checker);
  if (!symbol) return false;
  const known = onlySpreadBySymbol.get(symbol);
  if (known !== undefined) return known;
  let other = false;
  walkAll(name.getSourceFile(), (node: Node) => {
    if (other || !ts.isIdentifier(node) || node.text !== name.text || symbolOf(node, checker) !== symbol) return;
    const parent = node.parent;
    other = !ts.isSpreadAssignment(parent) && !(ts.isVariableDeclaration(parent) && parent.name === node);
  });
  onlySpreadBySymbol.set(symbol, !other);
  return !other;
}

// The properties a spread adds: those of a local `const` object literal the file only spreads. Any other spread may
// supply or replace any hook, so its properties are unknown.
function spreadProperties(
  spread: SpreadAssignment,
  checker: CheckerAdapter,
): readonly ObjectLiteralElementLike[] | undefined {
  const expression = ts.skipOuterExpressions(spread.expression);
  if (ts.isIdentifier(expression) && !onlySpread(expression, checker)) return;
  const source = ts.isIdentifier(expression) ? constInitializer(expression, checker) : expression;
  if (!source || !ts.isObjectLiteralExpression(source) || source.properties.some(ts.isSpreadAssignment)) return;
  return source.properties;
}

// The option properties in effect, later keys replacing earlier ones, or undefined when a spread or computed key
// leaves them unknown.
function effectiveOptions(
  options: ObjectLiteralExpression,
  checker: CheckerAdapter,
): Map<string, ObjectLiteralElementLike> | undefined {
  const effective = new Map<string, ObjectLiteralElementLike>();
  for (const property of options.properties) {
    const added = ts.isSpreadAssignment(property) ? spreadProperties(property, checker) : [property];
    if (!added?.every((item) => addOption(effective, item))) return;
  }
  return effective;
}

// The body of a teardown hook, or 'unknown' when it is a value whose function cannot be read here, such as an imported
// `beforeUnmount: cleanup` or a factory call.
function teardownBody(property: ObjectLiteralElementLike, checker: CheckerAdapter): Node | 'unknown' {
  const inline = optionsHookBody(property);
  if (inline) return inline;
  const reference = ts.isShorthandPropertyAssignment(property)
    ? property.name
    : ts.isPropertyAssignment(property)
      ? ts.skipOuterExpressions(property.initializer)
      : undefined;
  return reference ? cleanupBody(reference, checker) : 'unknown';
}

export function cleanupBody(reference: Expression, checker: CheckerAdapter): Node | 'unknown' {
  if (ts.isArrowFunction(reference) || ts.isFunctionExpression(reference)) return reference.body;
  if (!ts.isIdentifier(reference)) return 'unknown';
  const declaration = symbolOf(reference, checker)?.declarations?.[0];
  if (!declaration || declaration.getSourceFile() !== reference.getSourceFile()) return 'unknown';
  if (ts.isFunctionDeclaration(declaration) && declaration.body) return declaration.body;
  const initializer = constInitializer(reference, checker);
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer.body
    : 'unknown';
}

const VUE_RELEASE_METHODS = new Set(['clearInterval', 'removeEventListener', 'close', 'disconnect', 'unsubscribe']);

export function vueReleaseName(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const name = calleeName(call);
  // Browser timeouts and intervals share an ID pool. The handle still has to match.
  return name === 'clearTimeout' && isTimerGlobal(call.expression, checker) ? 'clearInterval' : name;
}

// A directly called local closure shares the hook's bindings. Parameterized helpers need
// argument substitution, so leave those calls opaque.
function invokedBody(call: CallExpression, checker: CheckerAdapter) {
  const callee = aliasTarget(call.expression, checker);
  if (!callee) return;
  const target = ts.isIdentifier(callee)
    ? (constInitializer(callee, checker) ?? symbolOf(callee, checker)?.valueDeclaration)
    : callee;
  if (!target || !(ts.isFunctionDeclaration(target) || ts.isArrowFunction(target) || ts.isFunctionExpression(target)))
    return;
  if (
    target.parameters.length ||
    target.asteriskToken ||
    isAsyncFunction(target) ||
    target.getSourceFile() !== call.getSourceFile()
  )
    return;
  return target.body;
}

function conditionalBlock(call: CallExpression) {
  const statement = call.parent;
  if (!ts.isExpressionStatement(statement)) return;
  const branch = ts.isBlock(statement.parent) ? statement.parent : statement;
  const condition = branch.parent;
  if (ts.isIfStatement(condition) && !mayExit(branch) && ts.isBlock(condition.parent)) return condition.parent;
}

function canRepeat(first: CallExpression, next: CallExpression): boolean {
  if (!ts.isExpressionStatement(first.parent) || !ts.isExpressionStatement(next.parent)) return false;
  const left = first.parent.parent;
  const right = next.parent.parent;
  return (ts.isBlock(left) && left === right) || conditionalBlock(first) === right || conditionalBlock(next) === left;
}

export function walkVueExecution(root: Node, checker: CheckerAdapter, visit: (node: Node) => void): void {
  // Expand distinct calls in a straight-line block, but do not turn alternative
  // branches into repeated acquisitions or recursively expand the same call site.
  const expanded = new Set<CallExpression>();
  const firstCall = new Map<Node, CallExpression>();
  function walk(node: Node): boolean | void {
    if (node !== root && ts.isFunctionLike(node)) return;
    if (ts.isIfStatement(node)) {
      const test = ts.skipOuterExpressions(node.expression);
      if (test.kind === ts.SyntaxKind.TrueKeyword) return walk(node.thenStatement);
      if (test.kind === ts.SyntaxKind.FalseKeyword) {
        return node.elseStatement && walk(node.elseStatement);
      }
      walk(node.expression);
      const thenExits = walk(node.thenStatement);
      const elseExits = node.elseStatement && walk(node.elseStatement);
      return thenExits && elseExits;
    }
    if (ts.isBlock(node) || ts.isSourceFile(node)) {
      for (const statement of node.statements) {
        if (walk(statement)) return true;
      }
      return;
    }
    if (ts.isCallExpression(node)) {
      const body = invokedBody(node, checker);
      if (body) {
        for (const argument of node.arguments) walk(argument);
        const first = firstCall.get(body);
        if (expanded.has(node) || body === root) return;
        if (first && !canRepeat(first, node)) return;
        expanded.add(node);
        firstCall.set(body, node);
        walk(body);
        return;
      }
    }
    visit(node);
    ts.forEachChild(node, (child) => {
      walk(child);
    });
    return ts.isReturnStatement(node) || ts.isThrowStatement(node);
  }
  walk(root);
}

// A teardown may release the resource when it calls that release or any helper whose effect is not known
// (`this.stopPolling()`); one that only releases other kinds of resource, or calls nothing, leaves it running.
function teardownMayRelease(
  teardown: Node | 'unknown',
  checker: CheckerAdapter,
  release: string,
  matches: (call: CallExpression) => boolean,
): boolean {
  if (teardown === 'unknown') return true;
  let mayRelease = false;
  walkVueExecution(teardown, checker, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const name = vueReleaseName(node, checker);
    mayRelease ||= name === release ? matches(node) : name === undefined || !VUE_RELEASE_METHODS.has(name);
  });
  return mayRelease;
}

// The bodies of the teardown hooks in effect.
function teardownBodies(
  effective: Map<string, ObjectLiteralElementLike>,
  checker: CheckerAdapter,
): (Node | 'unknown')[] {
  return [...VUE_OPTIONS_TEARDOWN_HOOKS].flatMap((hook) => {
    const property = effective.get(hook);
    return property ? [teardownBody(property, checker)] : [];
  });
}

export { effectiveOptions, optionsHookBody, teardownBodies, teardownMayRelease };

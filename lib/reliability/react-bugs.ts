// React and Next.js bugs that break an app at runtime without a build error: an effect that re-renders forever, an
// async effect callback, state mutated in place, list items without a key, and server-only environment variables read
// in a client component. Hooks are recognised by their import from react, never by name alone.
import { ts } from '../shared/analysis/compiler.js';
import { walkSkippingFunctions } from '../performance/frontend/frontend-helpers.js';
import {
  isUnshadowedGlobal,
  literalKey,
  memberAccess,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { nextPublishedEnvKeys } from '../shared/analysis/next-env-config.js';
import { reactEffectCall, stableEffectCallback } from './react-effect-bindings.js';
import { checkStateMutations } from './react-state.js';
import { checkSignalEffects } from './signal-effects.js';
import { checkSignalMutations } from './signal-mutation.js';
import { stateSetterCalledBy, type StateSetter } from './react-state-setter.js';
import { walkNodes } from './walk.js';
import { findingAt, isIgnoredSource, withoutParentheses } from './source-helpers.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Node,
  ParameterDeclaration,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

type FunctionWithBody = ArrowFunction | FunctionExpression | (FunctionDeclaration & { body: Block });
type ServerBranch = 'whenTrue' | 'whenFalse';

const jsxImportSourcePragma = /@jsxImportSource\s+(\S+)/;
// Calls that always hand back a new array, so a setter given one gets a new value on every render.
const freshArrayMethods = new Set(['map', 'filter', 'slice', 'concat', 'flat', 'flatMap', 'toSorted', 'toReversed']);
// JSX runtimes where list items are not reconciled by `key`.
const keylessJsxModules = /^(?:solid-js|@solidjs\/|vue|@vue\/|@builder\.io\/qwik|@stencil\/core)/;
const clientDirective = 'use client';
// Next.js inlines these into the browser bundle.
const browserSafeEnvironmentName = /^(?:NEXT_PUBLIC_|NODE_ENV$|NEXT_RUNTIME$)/;
const serverGlobals = new Set(['window', 'document']);

function hasBlockBody(declaration: FunctionDeclaration): declaration is FunctionDeclaration & { body: Block } {
  return declaration.body !== undefined;
}

// An inline function, or a function declared elsewhere in the file and passed by name.
function functionBodyOf(node: Expression | undefined, checker: CheckerAdapter): FunctionWithBody | undefined {
  const target = node && withoutParentheses(node);
  if (!target) return;
  if (ts.isArrowFunction(target) || ts.isFunctionExpression(target)) return target;
  if (!ts.isIdentifier(target)) return;
  const declarations = checker.getSymbolAtLocation(target)?.declarations;
  // An overloaded function has body-less signatures before its implementation.
  const implementation = declarations?.find(
    (candidate) => ts.isFunctionDeclaration(candidate) && hasBlockBody(candidate),
  );
  if (implementation && ts.isFunctionDeclaration(implementation) && hasBlockBody(implementation)) return implementation;
  const declaration = declarations?.[0];
  if (declaration && ts.isFunctionDeclaration(declaration)) return;
  const initializer =
    declaration && ts.isVariableDeclaration(declaration) && declaration.initializer
      ? withoutParentheses(declaration.initializer)
      : undefined;
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

// --- react-async-effect-callback ---

function isAsync(callback: FunctionWithBody): boolean {
  return Boolean(callback.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword));
}

function checkAsyncEffects(
  effects: CallExpression[],
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
  findings: Finding[],
) {
  for (const effect of effects) {
    const callback = functionBodyOf(stableEffectCallback(effect, checker), checker);
    if (!callback || !isAsync(callback)) continue;
    findings.push(
      findingAt(
        sourceFile,
        file,
        // A callback declared in another file has offsets that mean nothing here, so point at the effect call.
        callback.getSourceFile() === sourceFile ? callback : effect,
        'react-async-effect-callback',
        'An async effect callback returns a promise, which React treats as the cleanup function: React warns, the effect never cleans up, and a rejection goes unhandled. Declare an async function inside the effect and call it.',
      ),
    );
  }
}

// --- react-effect-sets-state-every-render ---

// A bare `return` hands back undefined, which is `undefined` here so it counts as a result that never changes the value.
function updaterResults(updater: FunctionWithBody): (Expression | undefined)[] {
  if (!ts.isBlock(updater.body)) return [withoutParentheses(updater.body)];
  const results: (Expression | undefined)[] = [];
  walkSkippingFunctions(updater.body, (node: Node) => {
    if (ts.isReturnStatement(node)) results.push(node.expression && withoutParentheses(node.expression));
  });
  // Running off the end returns undefined too.
  if (!alwaysExits(updater.body)) results.push(undefined);
  return results;
}

function alwaysExits(statement: Node): boolean {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  if (ts.isBlock(statement)) return statement.statements.some(alwaysExits);
  return (
    ts.isIfStatement(statement) &&
    statement.elseStatement !== undefined &&
    alwaysExits(statement.thenStatement) &&
    alwaysExits(statement.elseStatement)
  );
}

// `prev => prev`, `prev || true`, `prev + 0`, and `prev + ''` settle on a value React bails out on; `prev + 1`, `!prev`, and `[...prev, x]` never do.
function changesValue(
  result: Expression,
  previousParameter: ParameterDeclaration,
  initialValue: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (ts.isArrayLiteralExpression(result) || ts.isObjectLiteralExpression(result)) return true;
  if (ts.isPrefixUnaryExpression(result) && result.operator === ts.SyntaxKind.ExclamationToken) {
    // Only negating the updater parameter flips the prior state on every run.
    const operand = withoutParentheses(result.operand);
    return (
      ts.isIdentifier(operand) &&
      checker.getSymbolAtLocation(operand)?.declarations?.includes(previousParameter) === true
    );
  }
  return shiftsState(result, checker.getSymbolAtLocation(previousParameter.name), initialValue, checker);
}

const nonfiniteNumberConstants = new Set(['NaN', 'POSITIVE_INFINITY', 'NEGATIVE_INFINITY']);

// Numeric updates to NaN and infinities settle immediately. Subtraction also coerces nonnumeric strings to NaN.
function settlesOnNonfinite(initial: Expression | undefined, operator: number, checker: CheckerAdapter): boolean {
  if (!initial) return true;
  let value = unwrapExpression(initial);
  if (ts.isStringLiteralLike(value))
    return operator === ts.SyntaxKind.MinusToken && !Number.isFinite(Number(value.text));
  if (
    ts.isPrefixUnaryExpression(value) &&
    (value.operator === ts.SyntaxKind.MinusToken || value.operator === ts.SyntaxKind.PlusToken)
  )
    value = unwrapExpression(value.operand);
  if (ts.isNumericLiteral(value)) return !Number.isFinite(Number(value.text));
  const member = memberAccess(value);
  if (member && nonfiniteNumberConstants.has(member.name))
    return isUnshadowedGlobal(unwrapExpression(member.receiver), 'Number', checker);
  return (
    ts.isVoidExpression(value) ||
    isUnshadowedGlobal(value, 'undefined', checker) ||
    isUnshadowedGlobal(value, 'NaN', checker) ||
    isUnshadowedGlobal(value, 'Infinity', checker)
  );
}

function literalNumber(expression: Expression): number | bigint | undefined {
  const value = unwrapExpression(expression);
  const operand = ts.isPrefixUnaryExpression(value) ? unwrapExpression(value.operand) : value;
  if (ts.isBigIntLiteral(operand)) {
    const digits = literalKey(value);
    return digits === undefined ? undefined : BigInt(digits);
  }
  if (ts.isNumericLiteral(value)) return Number(value.text);
  if (!ts.isPrefixUnaryExpression(value) || !ts.isNumericLiteral(value.operand)) return;
  if (value.operator === ts.SyntaxKind.MinusToken) return -Number(value.operand.text);
  if (value.operator === ts.SyntaxKind.PlusToken) return Number(value.operand.text);
}

// A reflected update is a loop only if the two values actually alternate after rounding.
function alternates(initial: number | undefined, constant: number): boolean {
  if (initial === undefined) return false;
  const next = constant - initial;
  const again = constant - next;
  return Number.isFinite(next) && !Object.is(next, again) && Object.is(constant - again, next);
}

function shiftsState(
  value: Expression,
  stateSymbol: object | undefined,
  initialValue: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!stateSymbol || !ts.isBinaryExpression(value)) return false;
  const kind = value.operatorToken.kind;
  if (kind !== ts.SyntaxKind.PlusToken && kind !== ts.SyntaxKind.MinusToken) return false;
  const isState = (operand: Expression) =>
    ts.isIdentifier(operand) && checker.getSymbolAtLocation(operand) === stateSymbol;
  const left = unwrapExpression(value.left);
  const right = unwrapExpression(value.right);
  const stateFirst = isState(left);
  if (!stateFirst && !isState(right)) return false;
  const step = stateFirst ? right : left;
  if (ts.isStringLiteralLike(step)) return kind === ts.SyntaxKind.PlusToken && step.text.length > 0;
  const amount = literalNumber(step);
  if (amount === undefined) return false;
  const initial = initialValue && literalNumber(initialValue);
  const reflected = !stateFirst && kind === ts.SyntaxKind.MinusToken;
  // BigInt arithmetic is exact. Mixing a number with a bigint throws instead of scheduling another render.
  if (typeof amount === 'bigint')
    return typeof initial === 'bigint' && (reflected ? amount - initial !== initial : amount !== 0n);
  if (typeof initial === 'bigint' || !Number.isFinite(amount) || settlesOnNonfinite(initialValue, kind, checker))
    return false;
  if (reflected) return alternates(initial, amount);
  if (initial === undefined) return amount !== 0;
  const next = kind === ts.SyntaxKind.PlusToken ? initial + amount : initial - amount;
  return amount !== 0 && Number.isFinite(next) && !Object.is(initial, next);
}

function returnsOrThrows(statement: Node): boolean {
  let exits = false;
  walkSkippingFunctions(statement, (node: Node) => {
    if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) exits = true;
  });
  return exits;
}

// A setter given the value it already holds bails out of the re-render, so only arguments that are a new object,
// array or computed number each time keep the loop going.
function isFreshValue(
  argument: Expression,
  { stateSymbol, initialValue }: StateSetter,
  checker: CheckerAdapter,
): boolean {
  const value = unwrapExpression(argument);
  if (ts.isObjectLiteralExpression(value) || ts.isArrayLiteralExpression(value) || ts.isNewExpression(value))
    return true;
  if (shiftsState(value, stateSymbol, initialValue, checker)) return true;
  if (ts.isCallExpression(value)) {
    // `Date.now()` can repeat within one millisecond, so the clock is not a guaranteed change.
    const callee = withoutParentheses(value.expression);
    if (!ts.isPropertyAccessExpression(callee)) return false;
    return freshArrayMethods.has(callee.name.text);
  }
  const updater = functionBodyOf(value, checker);
  if (!updater) return false;
  const results = updaterResults(updater);
  const previousParameter = updater.parameters[0];
  if (!previousParameter)
    return (
      results.length > 0 &&
      results.every(
        (result) =>
          !!result &&
          (ts.isObjectLiteralExpression(result) || ts.isArrayLiteralExpression(result) || ts.isNewExpression(result)),
      )
    );
  return (
    results.length > 0 &&
    results.every((result) => result !== undefined && changesValue(result, previousParameter, initialValue, checker))
  );
}

function freshSetterCall(expression: Expression, checker: CheckerAdapter): CallExpression | undefined {
  const call = withoutParentheses(expression);
  if (!ts.isCallExpression(call)) return;
  const setter = stateSetterCalledBy(call, checker);
  if (!setter) return;
  return call.arguments[0] && isFreshValue(call.arguments[0], setter, checker) ? call : undefined;
}

function unconditionalSetterCall(body: Node, checker: CheckerAdapter): CallExpression | undefined {
  if (!ts.isBlock(body)) return ts.isExpression(body) ? freshSetterCall(body, checker) : undefined;
  for (const statement of body.statements) {
    // `return setItems([])` still runs the setter before it leaves.
    if (ts.isReturnStatement(statement)) return statement.expression && freshSetterCall(statement.expression, checker);
    // A guard before the call (an early return, a thrown error) makes the update conditional.
    if (returnsOrThrows(statement) && !ts.isExpressionStatement(statement)) return;
    if (!ts.isExpressionStatement(statement)) continue;
    const call = freshSetterCall(statement.expression, checker);
    if (call) return call;
  }
}

// React treats an explicit `undefined` like an omitted dependency array.
function hasNoDependencies(effect: CallExpression, checker: CheckerAdapter): boolean {
  if (effect.arguments.length === 1) return true;
  const dependencies = effect.arguments[1] && withoutParentheses(effect.arguments[1]);
  return (
    effect.arguments.length === 2 &&
    dependencies !== undefined &&
    ts.isIdentifier(dependencies) &&
    dependencies.text === 'undefined' &&
    // A local `const undefined = []` is an ordinary binding, not the global value.
    !checker.getSymbolAtLocation(dependencies)?.declarations?.length
  );
}

function checkEffectLoops(
  effects: CallExpression[],
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
  findings: Finding[],
) {
  for (const effect of effects) {
    if (!hasNoDependencies(effect, checker)) continue;
    const callback = functionBodyOf(stableEffectCallback(effect, checker), checker);
    const setterCall = callback && unconditionalSetterCall(callback.body, checker);
    if (!setterCall) continue;
    findings.push(
      findingAt(
        sourceFile,
        file,
        setterCall.getSourceFile() === sourceFile ? setterCall : effect,
        'react-effect-sets-state-every-render',
        'This effect has no dependency array and sets state to a new value on every run, so each render schedules another render without end. Add a dependency array or move the update into an event handler.',
      ),
    );
  }
}

// --- react-list-missing-key ---

function jsxAttributes(element: Expression) {
  if (ts.isJsxSelfClosingElement(element)) return element.attributes.properties;
  return ts.isJsxElement(element) ? element.openingElement.attributes.properties : undefined;
}

function hasKeyOrSpread(element: Expression): boolean {
  const attributes = jsxAttributes(element);
  return Boolean(
    attributes?.some(
      (attribute) =>
        ts.isJsxSpreadAttribute(attribute) || (ts.isIdentifier(attribute.name) && attribute.name.text === 'key'),
    ),
  );
}

function renderedRoots(expression: Expression): Expression[] {
  const value = withoutParentheses(expression);
  if (ts.isConditionalExpression(value)) return [...renderedRoots(value.whenTrue), ...renderedRoots(value.whenFalse)];
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken)
    return renderedRoots(value.right);
  return [value];
}

function returnedFrom(callback: FunctionWithBody): Expression[] {
  if (!ts.isBlock(callback.body)) return renderedRoots(callback.body);
  const returned: Expression[] = [];
  walkSkippingFunctions(callback.body, (node: Node) => {
    if (ts.isReturnStatement(node) && node.expression) returned.push(...renderedRoots(node.expression));
  });
  return returned;
}

function isJsxItem(expression: Expression): boolean {
  return ts.isJsxElement(expression) || ts.isJsxSelfClosingElement(expression) || ts.isJsxFragment(expression);
}

function isReactChildrenHelper(receiver: Expression): boolean {
  const target = withoutParentheses(receiver);
  const name = ts.isPropertyAccessExpression(target) ? target.name : target;
  return ts.isIdentifier(name) && name.text === 'Children';
}

// Known non-array receivers (immutable collections, observables) are left alone; an unresolved type is trusted.
function mayBeArray(receiver: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getNonNullableType(checker.getTypeAtLocation(receiver));
  if (type.flags & ts.TypeFlags.Any) return true;
  const members = type.isUnion() && type.types ? type.types : [type];
  return members.every((member) => checker.isArrayType(member) || checker.isTupleType?.(member));
}

function checkListKeys(sourceFile: SourceFile, file: string, checker: CheckerAdapter, findings: Finding[]) {
  walkNodes(sourceFile, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const callee = withoutParentheses(node.expression);
    if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'map') return;
    if (isReactChildrenHelper(callee.expression) || !mayBeArray(callee.expression, checker)) return;
    const callback = functionBodyOf(node.arguments[0], checker);
    if (!callback) return;
    for (const item of returnedFrom(callback)) {
      if (!isJsxItem(item) || hasKeyOrSpread(item)) continue;
      findings.push(
        findingAt(
          sourceFile,
          file,
          // A callback declared in another file has offsets that mean nothing here, so point at the `.map` call.
          item.getSourceFile() === sourceFile ? item : node,
          'react-list-missing-key',
          ts.isJsxFragment(item)
            ? 'This list item is a `<>...</>` fragment, which cannot take a key, so React cannot tell the items apart when the list changes. Use `<Fragment key={...}>` instead.'
            : 'This list item has no `key` prop, so React cannot tell the items apart and can reuse the wrong state or DOM when the list changes. Add a stable `key` from the item.',
        ),
      );
    }
  });
}

// A `@jsxImportSource` pragma wins over the project setting, and either can name a runtime without keys.
function usesKeylessJsx(sourceFile: SourceFile, projectJsxImportSource: string | undefined): boolean {
  const runtime = jsxImportSourcePragma.exec(sourceFile.text)?.[1] ?? projectJsxImportSource;
  return Boolean(runtime && keylessJsxModules.test(runtime)) || importsKeylessJsx(sourceFile);
}

function importsKeylessJsx(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      keylessJsxModules.test(statement.moduleSpecifier.text),
  );
}

// --- next-server-env-in-client ---

function isClientComponent(sourceFile: SourceFile): boolean {
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isStringLiteral(statement.expression)) return false;
    if (statement.expression.text === clientDirective) return true;
  }
  return false;
}

// A parameter or variable named `process` is not Node's global; the global is declared only in declaration files.
function isLocalBinding(identifier: Expression, checker: CheckerAdapter): boolean {
  const declarations = checker.getSymbolAtLocation(identifier)?.declarations;
  return Boolean(declarations?.some((declaration) => !declaration.getSourceFile().isDeclarationFile));
}

function isProcessEnv(expression: Expression, checker: CheckerAdapter): boolean {
  const target = withoutParentheses(expression);
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return false;
  if (staticMemberName(target) !== 'env') return false;
  const owner = withoutParentheses(target.expression);
  return ts.isIdentifier(owner) && owner.text === 'process' && !isLocalBinding(owner, checker);
}

interface EnvironmentRead {
  // Undefined for a computed key, which Next.js cannot inline whatever the name.
  name: string | undefined;
  at: Node;
}

function environmentReadsIn(node: Node, checker: CheckerAdapter): EnvironmentRead[] {
  if (
    node.parent &&
    ts.isBinaryExpression(node.parent) &&
    node.parent.left === node &&
    node.parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  )
    return [];
  if (ts.isPropertyAccessExpression(node) && isProcessEnv(node.expression, checker))
    return [{ name: node.name.text, at: node }];
  if (ts.isElementAccessExpression(node) && isProcessEnv(node.expression, checker)) {
    const key = withoutParentheses(node.argumentExpression);
    return [{ name: ts.isStringLiteralLike(key) ? key.text : undefined, at: node }];
  }
  // `const { API_SECRET } = process.env` reads each listed name.
  if (ts.isVariableDeclaration(node) && ts.isObjectBindingPattern(node.name) && node.initializer) {
    if (!isProcessEnv(node.initializer, checker)) return [];
    return node.name.elements
      .filter((element) => !element.dotDotDotToken)
      .map((element) => {
        const key = element.propertyName ?? element.name;
        const isNamed = ts.isIdentifier(key) || ts.isStringLiteralLike(key);
        return { name: isNamed ? key.text : undefined, at: element };
      });
  }
  return [];
}

function isServerTypeofCheck(operand: Expression, checker: CheckerAdapter): boolean {
  const target = unwrapExpression(operand);
  const subject = ts.isTypeOfExpression(target) ? unwrapExpression(target.expression) : undefined;
  // A parameter or variable named `window` is not the browser global, so a typeof check on it says nothing.
  return (
    subject !== undefined &&
    ts.isIdentifier(subject) &&
    serverGlobals.has(subject.text) &&
    !isLocalBinding(subject, checker)
  );
}

function isUndefinedLiteral(operand: Expression): boolean {
  const target = unwrapExpression(operand);
  return ts.isStringLiteralLike(target) && target.text === 'undefined';
}

function flipped(branch: ServerBranch | undefined): ServerBranch | undefined {
  if (!branch) return;
  return branch === 'whenTrue' ? 'whenFalse' : 'whenTrue';
}

// Which branch of `condition` only runs on the server (`typeof window === 'undefined'` is true there, `!==` is false).
function serverBranchOf(
  condition: Expression,
  checker: CheckerAdapter,
  isWithinAssertion = false,
): ServerBranch | undefined {
  const target = unwrapExpression(condition);
  // The `isServer` name alone is weak evidence, so an asserted flag does not get the benefit of it.
  const isAsserted = isWithinAssertion || target !== withoutParentheses(condition);
  if (ts.isPrefixUnaryExpression(target) && target.operator === ts.SyntaxKind.ExclamationToken)
    return flipped(serverBranchOf(target.operand, checker, isAsserted));
  if (ts.isBinaryExpression(target)) {
    const kind = target.operatorToken.kind;
    const isEquals = kind === ts.SyntaxKind.EqualsEqualsEqualsToken || kind === ts.SyntaxKind.EqualsEqualsToken;
    const isNotEquals =
      kind === ts.SyntaxKind.ExclamationEqualsEqualsToken || kind === ts.SyntaxKind.ExclamationEqualsToken;
    const comparesTypeof =
      (isServerTypeofCheck(target.left, checker) && isUndefinedLiteral(target.right)) ||
      (isServerTypeofCheck(target.right, checker) && isUndefinedLiteral(target.left));
    if (!comparesTypeof) return;
    if (isEquals) return 'whenTrue';
    return isNotEquals ? 'whenFalse' : undefined;
  }
  const flag = ts.isPropertyAccessExpression(target) ? target.name : target;
  const isServerFlag = !isAsserted && ts.isIdentifier(flag) && flag.text === 'isServer';
  return isServerFlag || target.getText() === 'import.meta.env.SSR' ? 'whenTrue' : undefined;
}

function branchTaken(ancestor: Node, child: Node): { condition: Expression; branch: ServerBranch } | undefined {
  if (ts.isIfStatement(ancestor)) {
    if (child === ancestor.thenStatement) return { condition: ancestor.expression, branch: 'whenTrue' };
    if (child === ancestor.elseStatement) return { condition: ancestor.expression, branch: 'whenFalse' };
  }
  if (ts.isConditionalExpression(ancestor)) {
    if (child === ancestor.whenTrue) return { condition: ancestor.condition, branch: 'whenTrue' };
    if (child === ancestor.whenFalse) return { condition: ancestor.condition, branch: 'whenFalse' };
  }
  if (ts.isBinaryExpression(ancestor) && child === ancestor.right) {
    if (ancestor.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken)
      return { condition: ancestor.left, branch: 'whenTrue' };
    if (ancestor.operatorToken.kind === ts.SyntaxKind.BarBarToken)
      return { condition: ancestor.left, branch: 'whenFalse' };
  }
}

// Server-only branches legitimately read secrets; the other branch of the same guard runs in the browser.
function isGuardedForServer(node: Node, checker: CheckerAdapter): boolean {
  let child = node;
  for (let ancestor = node.parent; ancestor; ancestor = ancestor.parent) {
    const taken = branchTaken(ancestor, child);
    if (taken && serverBranchOf(taken.condition, checker) === taken.branch) return true;
    child = ancestor;
  }
  return false;
}

function checkClientEnvironment(sourceFile: SourceFile, file: string, checker: CheckerAdapter, findings: Finding[]) {
  if (!isClientComponent(sourceFile) || !sourceFile.text.includes('process')) return;
  let published: ReadonlySet<string> | undefined;
  walkNodes(sourceFile, (node: Node) => {
    for (const read of environmentReadsIn(node, checker)) {
      if (read.name !== undefined && browserSafeEnvironmentName.test(read.name)) continue;
      if (isGuardedForServer(read.at, checker)) continue;
      if (
        read.name !== undefined &&
        ts.isPropertyAccessExpression(read.at) &&
        !read.at.questionDotToken &&
        ts.isPropertyAccessExpression(read.at.expression) &&
        !read.at.expression.questionDotToken &&
        (published ??= nextPublishedEnvKeys(sourceFile.fileName)).has(read.name)
      )
        continue;
      findings.push(
        findingAt(
          sourceFile,
          file,
          read.at,
          'next-server-env-in-client',
          read.name === undefined
            ? "`process.env` is read with a computed key in a 'use client' file, and Next.js inlines only literal NEXT_PUBLIC_ names into the browser bundle, so the value is unavailable there by default. Read it on the server and pass only a non-sensitive derived value to the Client Component, never the raw value."
            : `\`process.env.${read.name}\` is read in a 'use client' file, but Next.js only exposes variables prefixed with NEXT_PUBLIC_ to the browser by default, so it is unavailable there unless the env option in next.config.js publishes it. Read it on the server and pass only a non-sensitive derived value to the Client Component, never the raw value. Rename it with the NEXT_PUBLIC_ prefix only if it is safe to publish.`,
        ),
      );
    }
  });
}

function checkReactBugs(
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
  projectJsxImportSource?: string,
): Finding[] {
  if (isIgnoredSource(sourceFile, file)) return [];
  const findings: Finding[] = [];
  checkClientEnvironment(sourceFile, file, checker, findings);
  findings.push(...checkSignalEffects(sourceFile, file, checker), ...checkSignalMutations(sourceFile, file, checker));
  const isScript = /\.[cm]?js$/.test(file) && sourceFile.text.includes('.map(');
  const mentionsReact = sourceFile.text.includes('react') || /\.[jt]sx$/.test(file) || isScript;
  if (!mentionsReact) return findings;
  const effects: CallExpression[] = [];
  const isReactSource = sourceFile.text.includes('useEffect') || sourceFile.text.includes('useLayoutEffect');
  if (isReactSource)
    walkNodes(sourceFile, (node: Node) => {
      const effect = reactEffectCall(node, checker);
      if (effect) effects.push(effect);
    });
  checkAsyncEffects(effects, sourceFile, file, checker, findings);
  checkEffectLoops(effects, sourceFile, file, checker, findings);
  if (sourceFile.text.includes('useState')) checkStateMutations(sourceFile, file, checker, findings);
  // Plain .js files are parsed with JSX too, so components in them need the same check.
  if (/\.(?:[jt]sx|[cm]?js)$/.test(file) && !usesKeylessJsx(sourceFile, projectJsxImportSource))
    checkListKeys(sourceFile, file, checker, findings);
  return findings;
}

export { checkReactBugs };

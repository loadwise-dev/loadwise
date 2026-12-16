import ts from 'typescript';
import { searchNodes, walkNodes } from '../analysis/walk.js';
import type { WalkStep } from '../types/walk.js';
import { hasModifier } from './modifiers.js';
import { isExcludedSource } from './unowned-source.js';
import { declaresName } from './deprecated-apis.js';
import { checkNodeCallbackApis } from './modern-node-callbacks.js';
import { outermostExpression, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { testPathKindInProject } from '../../shared/analysis/execution-context.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { eslintDisabledLines, isBundledLibrary } from '../analysis/source-exclusions.js';
import type { Expression, Node, SignatureDeclaration, SourceFile } from 'typescript';
import type { Finding } from '../../shared/types.js';
import type { SpecifierResolver } from '../types/module-resolver.js';

const TYPESCRIPT_FILE = /\.[cm]?tsx?$/i;
// `.mjs`, `.cjs`, `.mts` and `.cts` files always get their own scope, so a top-level `var` is not a global.
const OWN_SCOPE_FILE = /\.[cm][jt]s$/i;
const CHAIN_METHODS = new Set(['then', 'catch', 'finally']);
const MAX_THEN_ARGUMENTS = 2;
const PROMISE_NAME = 'Promise';
const ARGUMENTS_NAME = 'arguments';
const NO_VAR_RULES = ['no-var'];
const PREFER_REST_PARAMS_RULES = ['prefer-rest-params'];
// Build output checked into the source tree, such as a Tauri plugin's `dist-js/index.cjs`.
const BUILD_OUTPUT_PATH = /(?:^|\/)dist(?:-[\w-]+)?\//i;
// Formatted source stays well below this; a longer line is minified or obfuscated code.
const MINIFIED_LINE_LENGTH = 300;
const TEST_CHAIN_CONTEXT =
  'This source is a test, where asserting on a request or client chain inside `.then()` is a common style.';
const ONE_STEP_CHAIN_CONTEXT =
  'The chain only maps or probes the settled value in one step, which reads about as clearly as a separate `await`.';
const SETTLED_CHAIN_CONTEXT =
  'The chain turns success and failure into one value for a variable, which `try`/`catch` would need a `let` for.';

interface ModernRule {
  ruleId: string;
  message: string;
}

const thenChainRule: ModernRule = {
  ruleId: 'then-chain-in-async',
  message:
    'This async function awaits or returns a `.then()` chain, mixing two promise styles. Write `const value = await promise;` and handle failures with try/catch, so the function reads top to bottom and one error path covers every step.',
};
const promiseWrapperRule: ModernRule = {
  ruleId: 'redundant-promise-wrapper',
  message:
    '`new Promise` here only forwards another promise to `resolve` and `reject`. Return that promise directly, or `await` it in an async function; the wrapper adds nothing and is easy to break by dropping `reject`.',
};
const varRule: ModernRule = {
  ruleId: 'var-declaration',
  message:
    '`var` is function-scoped and hoisted, so the name leaks out of its block and loop and can be read before it is assigned. Use `const`, or `let` when the variable is reassigned.',
};
const argumentsRule: ModernRule = {
  ruleId: 'arguments-object',
  message:
    'The `arguments` object is array-like, has no type and does not exist in arrow functions. Declare a rest parameter (`function name(...args)`) and use the real array instead.',
};

function findingAt(
  sourceFile: SourceFile,
  file: string,
  node: Node,
  { ruleId, message }: ModernRule,
  contextualReason?: string,
): Finding {
  const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
  return {
    file,
    line: position.line + 1,
    column: position.character + 1,
    ruleId,
    message,
    ...(contextualReason && { contextualReason }),
  };
}

function enclosingFunction(node: Node): SignatureDeclaration | undefined {
  return ts.findAncestor(node.parent, ts.isFunctionLike);
}

function isAsyncFunction(node: Node | undefined): boolean {
  return node !== undefined && hasModifier(node, ts.SyntaxKind.AsyncKeyword);
}

// An explicit stack, since a callback can return an operator chain thousands deep.
function containsAwait(root: Node): boolean {
  return searchNodes(root, (node): WalkStep => {
    if (node === root) return undefined;
    if (ts.isAwaitExpression(node)) return 'stop';
    return ts.isFunctionLike(node) ? 'skip-children' : undefined;
  });
}

// A reference (`.then(parse)`) or a callback that returns or throws one expression: `(res) => res.json()`,
// `() => true`, `async (res) => res.arrayBuffer()` or `(error) => { throw wrap(error); }`.
function isOneStepCallback(argument: Expression | undefined): boolean {
  const callback = unwrapExpression(argument);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return true;
  if (!ts.isBlock(callback.body)) {
    const body = unwrapExpression(callback.body);
    return !containsAwait(ts.isAwaitExpression(body) ? body.expression : body);
  }
  if (isAsyncFunction(callback)) return false;
  const [statement, ...rest] = callback.body.statements;
  return !rest.length && (!statement || ts.isReturnStatement(statement) || ts.isThrowStatement(statement));
}

type ChainShape = 'one-step' | 'settled' | 'multi-step';

interface ChainHandlers {
  thenCount: number;
  oneStepSuccess: boolean;
  oneStepRejection: boolean;
  hasRejection: boolean;
}

// `p.then(f)`, `p.then(f).catch(g)` or `p.catch(g).then(f)`: a chain of promise methods with at least one
// `.then`. A chain of only `.catch` or `.finally` (`await load().catch(() => null)`) is a compact fallback,
// and `await import('./m').then((m) => m.x)` is the idiomatic way to pick one export of a lazy module.
function chainHandlers(expression: Expression | undefined): ChainHandlers | undefined {
  let current = unwrapExpression(expression);
  const handlers: ChainHandlers = { thenCount: 0, oneStepSuccess: true, oneStepRejection: true, hasRejection: false };
  while (
    current &&
    ts.isCallExpression(current) &&
    ts.isPropertyAccessExpression(current.expression) &&
    CHAIN_METHODS.has(current.expression.name.text)
  ) {
    const method = current.expression.name.text;
    const [first, second] = current.arguments;
    if (method === 'then' && current.arguments.length >= 1 && current.arguments.length <= MAX_THEN_ARGUMENTS)
      handlers.thenCount++;
    // `.finally` handlers count with the success path: neither turns a failure into a value.
    const success = method === 'catch' ? undefined : first;
    const rejection = method === 'then' ? second : method === 'catch' ? first : undefined;
    if (!isOneStepCallback(success)) handlers.oneStepSuccess = false;
    if (rejection) handlers.hasRejection = true;
    if (!isOneStepCallback(rejection)) handlers.oneStepRejection = false;
    current = unwrapExpression(current.expression.expression);
  }
  if (current && ts.isCallExpression(current) && current.expression.kind === ts.SyntaxKind.ImportKeyword) return;
  return handlers.thenCount ? handlers : undefined;
}

// `const value = await ...` or `value = await ...`.
function storesValue(node: Node): boolean {
  const outer = outermostExpression(node);
  const parent = outer.parent;
  if (ts.isVariableDeclaration(parent)) return parent.initializer === outer;
  return (
    ts.isBinaryExpression(parent) &&
    parent.right === outer &&
    parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

// A single `.then` whose handlers each map or probe the value in one expression is one step, as in
// `await fetch(url).then((res) => res.json())` or `.then(() => true).catch(() => false)`. Stored with a
// longer failure handler, `const found = await probe().then(() => true, (error) => { ... })` settles both
// outcomes into a `const`. A second `.then` or a longer handler elsewhere is code `await` reads better.
function thenChainShape(node: Node): ChainShape | undefined {
  const handlers = chainHandlers(asyncOperand(node));
  if (!handlers) return;
  if (handlers.thenCount > 1 || !handlers.oneStepSuccess) return 'multi-step';
  if (handlers.oneStepRejection) return 'one-step';
  return ts.isAwaitExpression(node) && handlers.hasRejection && storesValue(node) ? 'settled' : 'multi-step';
}

// The value an async function awaits or returns. Fire-and-forget statements and promise combinator
// arguments are not reached, because neither is the operand of `await` or `return`.
function asyncOperand(node: Node): Expression | undefined {
  if (ts.isAwaitExpression(node)) return isAsyncFunction(enclosingFunction(node)) ? node.expression : undefined;
  if (ts.isReturnStatement(node)) return isAsyncFunction(enclosingFunction(node)) ? node.expression : undefined;
  if (ts.isArrowFunction(node) && isAsyncFunction(node) && !ts.isBlock(node.body)) return node.body;
}

function identifierName(node: Node | undefined): string | undefined {
  const value = node && ts.isParameter(node) ? node.name : unwrapExpression(node);
  return value && ts.isIdentifier(value) ? value.text : undefined;
}

// `source.then(resolve, reject)`, `source.then(resolve).catch(reject)` or `source.then(resolve)`.
function forwardsToExecutor(expression: Expression | undefined, resolve: string, reject: string | undefined): boolean {
  let current = unwrapExpression(expression);
  let forwardsValue = false;
  while (current && ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    const method = current.expression.name.text;
    // `api.get(url).then(resolve, reject)`: the chain ends at the source promise's own call.
    if (method !== 'then' && method !== 'catch') break;
    const [first, second, ...rest] = current.arguments.map(identifierName);
    if (rest.length) return false;
    if (method === 'then') {
      if (first !== resolve || (second !== undefined && second !== reject)) return false;
      forwardsValue = true;
    } else if (reject === undefined || first !== reject || second !== undefined) {
      return false;
    }
    current = unwrapExpression(current.expression.expression);
  }
  return forwardsValue;
}

function executorBodyExpression(executor: ts.ArrowFunction | ts.FunctionExpression): Expression | undefined {
  if (!ts.isBlock(executor.body)) return executor.body;
  const [statement, ...rest] = executor.body.statements;
  if (!statement || rest.length) return;
  if (ts.isExpressionStatement(statement) || ts.isReturnStatement(statement)) return statement.expression;
}

function isRedundantPromiseWrapper(node: Node): boolean {
  if (!ts.isNewExpression(node) || !ts.isIdentifier(node.expression) || node.expression.text !== PROMISE_NAME)
    return false;
  const executor = unwrapExpression(node.arguments?.length === 1 ? node.arguments[0] : undefined);
  if (!executor || (!ts.isArrowFunction(executor) && !ts.isFunctionExpression(executor))) return false;
  // An async executor is the reliability rule async-promise-executor.
  if (isAsyncFunction(executor) || executor.parameters.length < 1 || executor.parameters.length > 2) return false;
  const [resolve, reject] = executor.parameters.map(identifierName);
  if (resolve === undefined || (executor.parameters.length === 2 && reject === undefined)) return false;
  return forwardsToExecutor(executorBodyExpression(executor), resolve, reject);
}

// `declare var x` and the members of `declare global { var x }` describe globals and have no block form.
function isAmbient(node: Node): boolean {
  return ts.findAncestor(node, (ancestor) => hasModifier(ancestor, ts.SyntaxKind.DeclareKeyword)) !== undefined;
}

function isFunctionScopedVar(node: Node): node is ts.VariableDeclarationList {
  return ts.isVariableDeclarationList(node) && !(node.flags & ts.NodeFlags.BlockScoped) && !isAmbient(node);
}

function lineLengthAt(sourceFile: SourceFile, line: number): number {
  const starts = sourceFile.getLineStarts();
  const end = line + 1 < starts.length ? starts[line + 1] : sourceFile.text.length;
  return sourceFile.text.slice(starts[line], end).trimEnd().length;
}

// `foo.arguments`, `{ arguments: 1 }`, `{ arguments: string[] }` and `const { arguments: args } = call`
// name a property, not the object.
function isArgumentsReference(node: Node): node is ts.Identifier {
  if (!ts.isIdentifier(node) || node.text !== ARGUMENTS_NAME) return false;
  const parent = node.parent;
  if (ts.isBindingElement(parent) && parent.propertyName === node) return false;
  const namesParent = 'name' in parent && parent.name === node;
  return !namesParent || ts.isShorthandPropertyAssignment(parent);
}

// The function whose `arguments` a reference reads: arrow functions see through to the one around them.
function argumentsOwner(node: Node): SignatureDeclaration | undefined {
  let owner = enclosingFunction(node);
  while (owner && ts.isArrowFunction(owner)) owner = enclosingFunction(owner);
  return owner;
}

// Beside named parameters, `arguments` is deliberate: `arguments.length` tells an omitted argument from
// `undefined`, and `super(...arguments)` forwards everything. A rest parameter would replace the typed
// signature, so only functions without named parameters are reported. A TypeScript `this` parameter is a type.
function declaresNamedParameter(owner: SignatureDeclaration): boolean {
  return owner.parameters.some(
    (parameter) => !parameter.dotDotDotToken && !(ts.isIdentifier(parameter.name) && parameter.name.text === 'this'),
  );
}

// `dataLayer.push(arguments)` is the gtag and analytics snippet idiom: gtag reads only a real arguments object.
function isQueuedArguments(node: Node): boolean {
  const call = node.parent;
  return (
    ts.isCallExpression(call) &&
    call.arguments.length === 1 &&
    ts.isPropertyAccessExpression(call.expression) &&
    call.expression.name.text === 'push'
  );
}

interface FileScope {
  ownScope: boolean;
  modernFile: boolean;
}

function fileScopeOf(sourceFile: SourceFile, file: string): FileScope {
  const ownScope = ts.isExternalModule(sourceFile) || OWN_SCOPE_FILE.test(file);
  return { ownScope, modernFile: ownScope || TYPESCRIPT_FILE.test(file) };
}

// A top-level `var` in a script file is a global that other scripts may read. A top-level `var` in a test
// is hoisted on purpose, so `vi.mock` and `jest.mock` factories can assign it before the imports run.
// `// eslint-disable-next-line no-var` and a file-wide `/* eslint-disable */` over copied code are kept.
function isReportableVar(
  node: ts.VariableDeclarationList,
  sourceFile: SourceFile,
  { ownScope, isTest, varDisabled }: FileScope & { isTest: boolean; varDisabled: (line: number) => boolean },
): boolean {
  const topLevel = !enclosingFunction(node);
  if ((topLevel && !ownScope) || (topLevel && isTest)) return false;
  const line = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line;
  return !varDisabled(line + 1) && lineLengthAt(sourceFile, line) <= MINIFIED_LINE_LENGTH;
}

// `// eslint-disable-next-line prefer-rest-params` keeps a deliberate use, and minified lines are not edited by hand.
function isReportableArguments(
  node: ts.Identifier,
  sourceFile: SourceFile,
  restParamsDisabled: (line: number) => boolean,
): boolean {
  if (isQueuedArguments(node)) return false;
  const line = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line;
  return !restParamsDisabled(line + 1) && lineLengthAt(sourceFile, line) <= MINIFIED_LINE_LENGTH;
}

function thenChainContext(shape: ChainShape, isTest: boolean): string | undefined {
  if (isTest) return TEST_CHAIN_CONTEXT;
  if (shape === 'one-step') return ONE_STEP_CHAIN_CONTEXT;
  if (shape === 'settled') return SETTLED_CHAIN_CONTEXT;
}

// A bundler may lower an exported const arrow to a var and a trailing export list.
// Require a matching TypeScript source in the scan before treating it as output.
function emittedArrowContext(
  node: ts.VariableDeclarationList,
  source: SourceFile,
  file: string,
  resolve?: SpecifierResolver,
): string | undefined {
  if (!resolve || !file.endsWith('.mjs') || source.statements.length !== 2 || node.declarations.length !== 1) return;
  const [statement, trailing] = source.statements;
  if (node.parent !== statement || !ts.isExportDeclaration(trailing) || trailing.moduleSpecifier) return;
  const { name, initializer } = node.declarations[0];
  if (!ts.isIdentifier(name) || !initializer || !ts.isArrowFunction(initializer)) return;
  const clause = trailing.exportClause;
  if (!clause || !ts.isNamedExports(clause) || clause.elements.length !== 1) return;
  const [entry] = clause.elements;
  if (entry.propertyName || entry.name.text !== name.text) return;
  const sibling = normalizeSlashes(file).replace(/\.mjs$/, '.ts');
  const specifier = './' + sibling.slice(sibling.lastIndexOf('/') + 1);
  if (resolve(specifier, source.fileName) === sibling)
    return 'This module resembles bundled output beside a TypeScript source. Review the source before editing it.';
}

function checkModernSyntax(sourceFile: SourceFile, file: string, resolve?: SpecifierResolver): Finding[] {
  if (isExcludedSource(file, sourceFile) || BUILD_OUTPUT_PATH.test(normalizeSlashes(file))) return [];
  if (isBundledLibrary(sourceFile)) return [];
  const scope = fileScopeOf(sourceFile, file);
  const isTest = Boolean(testPathKindInProject(sourceFile.fileName, () => file));
  const varDisabled = eslintDisabledLines(sourceFile, NO_VAR_RULES);
  const restParamsDisabled = eslintDisabledLines(sourceFile, PREFER_REST_PARAMS_RULES);
  const findings: Finding[] = [];
  const wrappers: Node[] = [];
  const argumentsOwners = new Map<SignatureDeclaration, Node>();
  walkNodes(sourceFile, (node: Node) => {
    const shape = thenChainShape(node);
    if (shape) findings.push(findingAt(sourceFile, file, node, thenChainRule, thenChainContext(shape, isTest)));
    if (isRedundantPromiseWrapper(node)) wrappers.push(node);
    if (!scope.modernFile) return;
    if (isFunctionScopedVar(node) && isReportableVar(node, sourceFile, { ...scope, isTest, varDisabled }))
      findings.push(findingAt(sourceFile, file, node, varRule, emittedArrowContext(node, sourceFile, file, resolve)));
    if (isArgumentsReference(node) && isReportableArguments(node, sourceFile, restParamsDisabled)) {
      const owner = argumentsOwner(node);
      if (owner && !declaresNamedParameter(owner) && !argumentsOwners.has(owner)) argumentsOwners.set(owner, node);
    }
  });
  if (wrappers.length && !declaresName(sourceFile, PROMISE_NAME, []))
    findings.push(...wrappers.map((node) => findingAt(sourceFile, file, node, promiseWrapperRule)));
  if (argumentsOwners.size && !declaresName(sourceFile, ARGUMENTS_NAME, []))
    findings.push(...[...argumentsOwners.values()].map((node) => findingAt(sourceFile, file, node, argumentsRule)));
  findings.push(...checkNodeCallbackApis(sourceFile, file));
  return findings.sort(
    (left, right) => (left.line ?? 0) - (right.line ?? 0) || (left.column ?? 0) - (right.column ?? 0),
  );
}

export { checkModernSyntax };

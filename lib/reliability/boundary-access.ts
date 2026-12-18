import { ts } from '../shared/analysis/compiler.js';
import { classifyExecutionContext } from '../shared/analysis/execution-context.js';
import { createVerifiedManifestAccess } from './manifest-boundary.js';
import { isBehindValidatorMiddleware, ROUTE_VALIDATOR_REASON } from './route-validators.js';
import { walkNodes } from './walk.js';
import { exitsEarly, identifierNamed, isGuarded } from './boundary-guards.js';
import { createValidatedRootLookup, normalized } from './boundary-validation.js';
import {
  constInitializer,
  constInitializerOf,
  isAccess,
  isIgnoredSource,
  MAX_ALIAS_DEPTH,
  withoutParentheses,
} from './source-helpers.js';
import type { AccessExpression } from './source-helpers.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding, TypeAdapter } from '../shared/types.js';

type BoundarySource = 'request input' | 'parsed JSON' | 'response data';

// How far below the untyped value the first read that can throw sits: `req.body.user` is fine,
// `req.body.user.email` is the second level.
const FIRST_RISKY_DEPTH = 2;
// Source text quoted in a message is cut at this many characters.
const MAX_DISPLAY_LENGTH = 60;
const requestMembers = new Set(['body', 'query', 'params']);
const contextMembers = new Set(['query', 'params']);
const requestParameterDecorators = new Set(['Body', 'Query', 'Param']);
// DOM lookups are left out: a missing element is a page-structure matter, not outside input.
const nullableLookupMethods = new Set(['find', 'findLast', 'get']);
// Property names that can start an untyped chain (`req.body`, `ctx.query`, `response.data`).
const untypedRootMembers = new Set([...requestMembers, ...contextMembers, 'data']);
// Tool configuration reads its own project's files.
const configFile = /\.config\.[cm]?[jt]sx?$/;
const mapTypeNames = new Set(['Map', 'ReadonlyMap', 'WeakMap']);

function isRequestInput(node: PropertyAccessExpression): boolean {
  if (!requestMembers.has(node.name.text)) return false;
  const receiver = ts.skipOuterExpressions(node.expression);
  if (identifierNamed(receiver, /^req(?:uest)?$/)) return true;
  // Koa keeps the request one level down: `ctx.request.body`.
  return (
    ts.isPropertyAccessExpression(receiver) &&
    receiver.name.text === 'request' &&
    identifierNamed(receiver.expression, /^(?:ctx|context)$/)
  );
}

function isKoaContextInput(node: PropertyAccessExpression): boolean {
  return (
    contextMembers.has(node.name.text) && identifierNamed(ts.skipOuterExpressions(node.expression), /^(?:ctx|context)$/)
  );
}

function isJsonParse(call: CallExpression): boolean {
  const callee = call.expression;
  return (
    ts.isPropertyAccessExpression(callee) && identifierNamed(callee.expression, 'JSON') && callee.name.text === 'parse'
  );
}

// `await response.json()`: the body of a fetch or Request is untyped until validated.
function isAwaitedJson(node: Expression): boolean {
  if (!ts.isAwaitExpression(node)) return false;
  const call = ts.skipOuterExpressions(node.expression);
  return (
    ts.isCallExpression(call) &&
    call.arguments.length === 0 &&
    ts.isPropertyAccessExpression(call.expression) &&
    call.expression.name.text === 'json'
  );
}

// `ky.get(url).json<Shape>()` names the shape the author expects, like a declared type. `json<any>()` does not.
function declaresBodyType(node: Expression): boolean {
  const call = ts.isAwaitExpression(node) ? ts.skipOuterExpressions(node.expression) : node;
  const [declared] = ts.isCallExpression(call) ? (call.typeArguments ?? []) : [];
  return (
    declared !== undefined &&
    declared.kind !== ts.SyntaxKind.AnyKeyword &&
    declared.kind !== ts.SyntaxKind.UnknownKeyword
  );
}

const axiosImportByFile = new WeakMap<SourceFile, boolean>();

// Cached because every `.data` read in the file asks.
function importsAxios(sourceFile: SourceFile): boolean {
  const cached = axiosImportByFile.get(sourceFile);
  if (cached !== undefined) return cached;
  const imports = /['"]axios['"]/.test(sourceFile.text);
  axiosImportByFile.set(sourceFile, imports);
  return imports;
}

// axios resolves `await axios.get(url)` to a response whose `data` is `any`.
function isAxiosData(node: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  if (node.name.text !== 'data' || !importsAxios(node.getSourceFile())) return false;
  const receiver = ts.skipOuterExpressions(node.expression);
  const awaited = ts.isIdentifier(receiver) ? constInitializer(receiver, checker) : receiver;
  return awaited !== undefined && ts.isAwaitExpression(ts.skipOuterExpressions(awaited));
}

function isImportDeclaration(declaration: Node): boolean {
  return (
    ts.isImportSpecifier(declaration) ||
    ts.isImportClause(declaration) ||
    ts.isNamespaceImport(declaration) ||
    ts.isImportEqualsDeclaration(declaration)
  );
}

// `private client: AxiosInstance`: a declared type that is itself imported.
function isDeclaredWithImportedType(declaration: Node | undefined, checker: CheckerAdapter): boolean {
  if (!declaration || !(ts.isPropertyDeclaration(declaration) || ts.isParameter(declaration))) return false;
  const typeNode = declaration.type;
  if (!typeNode || !ts.isTypeReferenceNode(typeNode)) return false;
  const typeName = ts.isIdentifier(typeNode.typeName) ? typeNode.typeName : typeNode.typeName.right;
  return Boolean(checker.getSymbolAtLocation(typeName)?.declarations?.some(isImportDeclaration));
}

// Whether the value is read from an import, directly or through `const` locals (`const response = await client.get()`).
function derivesFromImport(expression: Node, checker: CheckerAdapter, aliasDepth = 0): boolean {
  const current = ts.isExpression(expression) ? ts.skipOuterExpressions(expression) : expression;
  if (ts.isIdentifier(current)) {
    const symbol = checker.getSymbolAtLocation(current);
    if (symbol?.declarations?.some(isImportDeclaration)) return true;
    if (isDeclaredWithImportedType(symbol?.valueDeclaration, checker)) return true;
    const initializer = constInitializerOf(symbol?.valueDeclaration);
    return (
      aliasDepth < MAX_ALIAS_DEPTH &&
      initializer !== undefined &&
      derivesFromImport(initializer, checker, aliasDepth + 1)
    );
  }
  if (
    ts.isPropertyAccessExpression(current) &&
    isDeclaredWithImportedType(checker.getSymbolAtLocation(current.name)?.valueDeclaration, checker)
  )
    return true;
  if (ts.isAwaitExpression(current) || ts.isCallExpression(current) || isAccess(current))
    return derivesFromImport(current.expression, checker, aliasDepth);
  return false;
}

// A receiver typed `any` that comes from an import is most likely a module that did not resolve, so what it holds is
// unknown rather than known to be untyped outside input.
function hasUnknownReceiver(node: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return (
    Boolean(checker.getTypeAtLocation(node.expression).flags & ts.TypeFlags.Any) &&
    derivesFromImport(node.expression, checker)
  );
}

function rootSource(node: Node, checker: CheckerAdapter): Pick<Boundary, 'source' | 'declaredType'> | undefined {
  if (ts.isCallExpression(node) && isJsonParse(node)) return { source: 'parsed JSON' };
  if (ts.isAwaitExpression(node) && isAwaitedJson(node))
    return { source: 'parsed JSON', ...(declaresBodyType(node) && { declaredType: true }) };
  if (!ts.isPropertyAccessExpression(node) || hasUnknownReceiver(node, checker)) return;
  if (isRequestInput(node) || isKoaContextInput(node)) return { source: 'request input' };
  if (isAxiosData(node, checker)) return { source: 'response data' };
}

function hasRequestDecorator(declaration: Node): boolean {
  if (!ts.isParameter(declaration)) return false;
  return (ts.getDecorators(declaration) ?? []).some((decorator) => {
    const expression = ts.isCallExpression(decorator.expression)
      ? decorator.expression.expression
      : decorator.expression;
    return ts.isIdentifier(expression) && requestParameterDecorators.has(expression.text);
  });
}

interface Boundary {
  depth: number;
  source: BoundarySource;
  // The author named the expected shape (`json<Shape>()`), which the compiler trusts but nothing checks at runtime.
  declaredType?: true;
}

// How many reads below an untyped outside value `expression` sits, following `const` aliases such as
// `const body = req.body`. Optional chaining anywhere on the way means the author already guards.
function boundaryOf(expression: Expression, checker: CheckerAdapter, aliasDepth = 0): Boundary | undefined {
  const current = ts.skipOuterExpressions(expression);
  const root = rootSource(current, checker);
  if (root) return { depth: 0, ...root };
  if (ts.isIdentifier(current)) return aliasBoundary(current, checker, aliasDepth);
  if (!isAccess(current) || current.questionDotToken) return;
  const inner = boundaryOf(current.expression, checker, aliasDepth);
  return inner && { ...inner, depth: inner.depth + 1 };
}

function aliasBoundary(identifier: Node, checker: CheckerAdapter, aliasDepth: number): Boundary | undefined {
  if (aliasDepth >= MAX_ALIAS_DEPTH) return;
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (declaration && hasRequestDecorator(declaration)) return { depth: 0, source: 'request input' };
  const initializer = constInitializerOf(declaration);
  return initializer && boundaryOf(initializer, checker, aliasDepth + 1);
}

function isNullish(type: TypeAdapter): boolean {
  return Boolean(type.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Null));
}

// Without strictNullChecks the compiler drops `undefined` from lookup results, so a result type with
// no undefined in it is one the compiler cannot warn about.
function isUnwarnedResult(type: TypeAdapter): boolean {
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Never)) return false;
  if (isNullish(type)) return false;
  return !(type.isUnion() && type.types?.some(isNullish));
}

function isNullableLookup(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || !nullableLookupMethods.has(callee.name.text)) return false;
  const result = checker.getTypeAtLocation(call);
  if (!isUnwarnedResult(result)) return false;
  const receiverType = checker.getTypeAtLocation(callee.expression);
  if (callee.name.text === 'get')
    return mapTypeNames.has(receiverType.getSymbol()?.name ?? '') && call.arguments.length === 1;
  return call.arguments.length > 0 && checker.isArrayType(receiverType);
}

function lookupCall(expression: Expression, checker: CheckerAdapter): CallExpression | undefined {
  const call = withoutParentheses(expression);
  return ts.isCallExpression(call) && isNullableLookup(call, checker) ? call : undefined;
}

// `arr.find(...).name`, or `const user = arr.find(...); user.name`.
function lookupSubject(access: AccessExpression, checker: CheckerAdapter): Expression | undefined {
  const receiver = withoutParentheses(access.expression);
  if (ts.isCallExpression(receiver)) return lookupCall(receiver, checker) && receiver;
  if (!ts.isIdentifier(receiver)) return;
  const initializer = constInitializer(receiver, checker);
  return initializer && lookupCall(initializer, checker) && receiver;
}

function isUntypedReceiver(access: AccessExpression, checker: CheckerAdapter): boolean {
  return Boolean(checker.getTypeAtLocation(access.expression).flags & ts.TypeFlags.Any);
}

interface RiskyAccess {
  subject: Expression;
  root?: Expression;
  message: string;
  contextualReason?: string;
}

const DECLARED_BODY_TYPE_REASON = 'The response is read with a declared type; confirm it is validated at runtime.';

const boundaryAdvice =
  ' Absent data throws a TypeError here; read it with optional chaining and handle the missing case, or validate the value first.';

function isSyntacticRoot(node: Expression): boolean {
  if (ts.isCallExpression(node)) return isJsonParse(node);
  if (ts.isAwaitExpression(node)) return isAwaitedJson(node);
  return ts.isPropertyAccessExpression(node) && untypedRootMembers.has(node.name.text);
}

// Syntax-only superset of `boundaryOf` reaching depth 2: the chain below the expression ends at an untyped root,
// or at an identifier no more than `maxReads` reads away that may be a `const` alias (only the checker can tell).
function mayReadUntypedInput(expression: Expression, maxReads: number, mayBeAlias: (name: string) => boolean): boolean {
  let current = expression;
  for (let reads = 0; ; reads++) {
    current = ts.skipOuterExpressions(current);
    if (isSyntacticRoot(current)) return true;
    if (ts.isIdentifier(current)) return reads <= maxReads && mayBeAlias(current.text);
    if (!isAccess(current) || current.questionDotToken) return false;
    current = current.expression;
  }
}

function isLookupCallSyntax(expression: Expression): boolean {
  const call = withoutParentheses(expression);
  return (
    ts.isCallExpression(call) &&
    ts.isPropertyAccessExpression(call.expression) &&
    nullableLookupMethods.has(call.expression.name.text)
  );
}

const aliasNamesByFile = new WeakMap<SourceFile, ReadonlySet<string>>();

// Names in the file that may hold an untyped outside value or a lookup result: request-decorated parameters
// and `const` names initialised from a root, a lookup call or another such name (repeated until no more join).
// Only the checker can say which are real, but a read rooted at any other name never needs it.
function aliasCandidateNames(sourceFile: SourceFile): ReadonlySet<string> {
  const cached = aliasNamesByFile.get(sourceFile);
  if (cached) return cached;
  const names = new Set<string>();
  const queue: string[] = [];
  const dependents = new Map<string, string[]>();
  const seed = (name: string) => {
    if (names.has(name)) return;
    names.add(name);
    queue.push(name);
  };
  walkNodes(sourceFile, (node: Node) => {
    if (ts.isParameter(node) && ts.isIdentifier(node.name) && hasRequestDecorator(node)) seed(node.name.text);
    const initializer = constInitializerOf(node);
    if (!initializer || !ts.isVariableDeclaration(node) || !ts.isIdentifier(node.name)) return;
    const name = node.name.text;
    let rootIdentifier: string | undefined;
    const capturesRoot = mayReadUntypedInput(initializer, Infinity, (root) => {
      rootIdentifier = root;
      return false;
    });
    if (isLookupCallSyntax(initializer) || capturesRoot) {
      seed(name);
      return;
    }
    if (rootIdentifier !== undefined) {
      const list = dependents.get(rootIdentifier);
      if (list) list.push(name);
      else dependents.set(rootIdentifier, [name]);
    }
  });
  for (let index = 0; index < queue.length; index++) {
    for (const dependent of dependents.get(queue[index]) ?? []) seed(dependent);
  }
  aliasNamesByFile.set(sourceFile, names);
  return names;
}

// Syntax-only superset of `lookupSubject`: a call to a lookup method, or an identifier that may alias one.
function mayReadLookupResult(access: AccessExpression, sourceFile: SourceFile): boolean {
  const receiver = withoutParentheses(access.expression);
  if (ts.isIdentifier(receiver)) return aliasCandidateNames(sourceFile).has(receiver.text);
  return isLookupCallSyntax(receiver);
}

// Checker calls are the expensive part and most reads are neither, so rule them out by syntax first.
function mayBeRisky(access: AccessExpression, sourceFile: SourceFile): boolean {
  const mayBeAlias = (name: string) => aliasCandidateNames(sourceFile).has(name);
  return mayReadUntypedInput(access, FIRST_RISKY_DEPTH, mayBeAlias) || mayReadLookupResult(access, sourceFile);
}

function riskyAccess(
  access: AccessExpression,
  checker: CheckerAdapter,
  sourceFile: SourceFile,
): RiskyAccess | undefined {
  if (access.questionDotToken || !mayBeRisky(access, sourceFile)) return;
  const boundary = boundaryOf(access, checker);
  if (boundary?.depth === FIRST_RISKY_DEPTH && boundary.declaredType) {
    return {
      subject: access.expression,
      root: chainRoot(access),
      message: `\`${displayText(access)}\` reads two levels into ${boundary.source} that is only declared to have a shape, so a response that differs from it throws a TypeError when \`${displayText(access.expression)}\` is missing.${boundaryAdvice}`,
      contextualReason: DECLARED_BODY_TYPE_REASON,
    };
  }
  if (boundary?.depth === FIRST_RISKY_DEPTH && isUntypedReceiver(access, checker)) {
    return {
      subject: access.expression,
      root: chainRoot(access),
      message: `\`${displayText(access)}\` reads two levels into ${boundary.source} that has no declared type, so the compiler cannot warn when \`${displayText(access.expression)}\` is missing.${boundaryAdvice}`,
    };
  }
  const subject = lookupSubject(access, checker);
  if (!subject) return;
  return {
    subject,
    message: `\`${displayText(subject)}\` can be missing (find, findLast and Map#get return undefined when there is no match), and this file is not checked with strictNullChecks, so the compiler does not warn.${boundaryAdvice}`,
  };
}

// Source text for a one-line message: whitespace runs joined (and dropped before a `.`), long text cut short.
function displayText(node: Node): string {
  const text = node
    .getText()
    .replaceAll(/\s+/g, ' ')
    .replaceAll(/ (?=\??\.)/g, '');
  return text.length > MAX_DISPLAY_LENGTH ? `${text.slice(0, MAX_DISPLAY_LENGTH)}…` : text;
}

// The untyped value a read chain starts from: `req.body` in `req.body.user.email`, or an alias such as `body`.
function chainRoot(access: AccessExpression): Expression {
  let innermostRoot: Expression | undefined;
  let current: Expression = access;
  while (isAccess(current)) {
    if (isSyntacticRoot(current)) innermostRoot = current;
    current = ts.skipOuterExpressions(current.expression);
  }
  return innermostRoot ?? current;
}

function reportPosition(access: AccessExpression): number {
  return ts.isPropertyAccessExpression(access) ? access.name.getStart() : access.argumentExpression.getStart();
}

const TOOLING_REASON =
  'This read runs in a script, tooling or fixture file rather than a request path, where the input shape is usually fixed and a throw only fails the run.';

function toolingReason(sourceFile: SourceFile): string | undefined {
  const { runtime, reasons } = classifyExecutionContext(sourceFile);
  const isToolingPath = runtime === 'cli-tooling' && reasons.some((reason) => reason === 'cli/tooling path');
  return isToolingPath || runtime === 'test-fixture' ? TOOLING_REASON : undefined;
}

function checkBoundaryAccess(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (isIgnoredSource(sourceFile, file) || configFile.test(file)) return [];
  const findings: Finding[] = [];
  const verifiedManifest = sourceFile.text.includes('package.json')
    ? createVerifiedManifestAccess(sourceFile, checker)
    : undefined;
  // One finding per missing value is enough: the same value read again two lines later is the same mistake.
  const reported = new Set<string>();
  const { recordWrite, isValidatedInScope } = createValidatedRootLookup(checker, exitsEarly);
  walkNodes(sourceFile, (node: Node) => {
    recordWrite(node);
    if (!isAccess(node)) return;
    const risky = riskyAccess(node, checker, sourceFile);
    if (!risky || isGuarded(node, risky.subject, sourceFile, checker) || verifiedManifest?.(node)) return;
    const scope = ts.findAncestor(node, ts.isFunctionLike) ?? sourceFile;
    const key = `${scope.pos}:${scope.end}:${normalized(risky.subject.getText(sourceFile))}`;
    if (reported.has(key)) return;
    if (risky.root && isValidatedInScope(risky.root, node, scope)) return;
    reported.add(key);
    const position = sourceFile.getLineAndCharacterOfPosition(reportPosition(node));
    const contextualReason =
      risky.contextualReason ??
      (isBehindValidatorMiddleware(node) ? ROUTE_VALIDATOR_REASON : toolingReason(sourceFile));
    findings.push({
      file,
      line: position.line + 1,
      column: position.character + 1,
      ruleId: 'unguarded-boundary-access',
      message: risky.message,
      ...(contextualReason && { contextualReason }),
    });
  });
  return findings;
}

export { checkBoundaryAccess };

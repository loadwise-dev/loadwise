import { ts } from '../../shared/analysis/compiler.js';
import { hasPriorAxiosTimeout, importsDefaultAxios, isDefaultAxios } from './axios-timeout-defaults.js';
import { isOneOffTaskFile, rootRelativePath, testRelativePath } from './node-fs-context.js';
import { bindingUses, mayWriteLimit } from './http-options-writes.js';
import { runsOnServerInJsxFile } from './server-jsx-code.js';
import { callersOmitSignal } from './fetch-caller-options.js';
import { classifyExecutionContext, hasUseClientDirective } from '../../shared/analysis/execution-context.js';
import { testPathKindInProject } from '../../shared/test-paths.js';
import {
  constInitializer,
  effectiveProperty,
  isEffectivelySet,
  isUnshadowedGlobal,
  staticFalsy,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type {
  CallExpression,
  ClassLikeDeclaration,
  Expression,
  Identifier,
  NewExpression,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyDeclaration,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, RuleContext, TypeAdapter } from '../../shared/types.js';
import type { HttpCallDescription } from '../types/http-call.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

const rule = 'http-call-without-timeout';
const axiosMethods: Record<string, { optionsIndex: number }> = {
  get: { optionsIndex: 1 },
  delete: { optionsIndex: 1 },
  head: { optionsIndex: 1 },
  options: { optionsIndex: 1 },
  request: { optionsIndex: 0 },
  post: { optionsIndex: 2 },
  put: { optionsIndex: 2 },
  patch: { optionsIndex: 2 },
};
const clientExtensions = /\.[jt]sx$/i;
const clientOnlyDirectory = /\/client-only\//;
// Narrower than a CLI path: a command-line client that calls a server can still hang on it.
const toolingPath = /(?:(?:^|\/)(?:scripts?|tools?|tooling)\/)|(?:(?:^|\/)[\w.-]*(?:release|generator)[\w.-]*\/)/;
const sdkPath = /(?:^|\/)(?:[\w.-]+-)?sdk\//;
const loopbackUrl = /^https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\])(?:[:/]|$)/i;
// Fetch options that only the browser acts on; Node's fetch ignores them.
const browserOnlyFetchOptions = new Set(['mode', 'credentials']);
const timerDeadline = /\b(?:setTimeout|AbortSignal\.timeout)\(/;
// React forbids hooks in server components, so a module that imports one renders in the browser.
const reactHooks = new Set([
  'useState',
  'useEffect',
  'useLayoutEffect',
  'useCallback',
  'useRef',
  'useMemo',
  'useReducer',
  'useContext',
  'useTransition',
]);
const browserGlobals = new Set(['window', 'document']);
const clientFiles = new WeakMap<SourceFile, boolean>();
const maxFetchPrototypeDepth = 8;
const maxUrlTypeDepth = 8;

// The signals beside a call that explain why a missing limit may be fine.
interface TimeoutEvidence {
  raced: boolean;
  browserOptions: boolean;
}

// A variable or private field that holds a client, as one of its uses.
type ClientUse = Identifier | PropertyAccessExpression;

// A URL spelled as a string, template or concatenation, as opposed to a config object.
function isUrlSyntax(argument: Expression): boolean {
  const value = unwrapExpression(argument);
  if (ts.isConditionalExpression(value)) return isUrlSyntax(value.whenTrue) && isUrlSyntax(value.whenFalse);
  return (
    ts.isStringLiteralLike(value) ||
    ts.isTemplateExpression(value) ||
    (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
  );
}

// Whether a value of this type may be a URL. `any`, `unknown` and an unconstrained type parameter
// stay reported; the fix builder, which reads syntax only, offers no edit for them.
function mayBeUrlType(type: TypeAdapter, checker: CheckerAdapter, depth = 0): boolean {
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.StringLike)) return true;
  if (depth >= maxUrlTypeDepth) return false;
  const isMemberUrl = (member: TypeAdapter) => mayBeUrlType(member, checker, depth + 1);
  if (type.isUnion()) {
    const members = (type.types ?? []).filter(
      (member) => !(member.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Null)),
    );
    return members.length > 0 && members.every(isMemberUrl);
  }
  if (type.flags & ts.TypeFlags.Intersection) return !!type.types?.some(isMemberUrl);
  if (!(type.flags & ts.TypeFlags.TypeParameter)) return false;
  const declaration = type.getSymbol()?.declarations?.[0];
  if (!declaration || !ts.isTypeParameterDeclaration(declaration) || !declaration.constraint) return true;
  return isMemberUrl(checker.getTypeAtLocation(declaration.constraint));
}

// Syntactic shape of a call this rule cares about: which argument holds the options and which keys
// count as a limit.
function describeCall(
  call: CallExpression,
  isAxiosReceiver: (receiver: Identifier) => boolean = (receiver) => receiver.text === 'axios',
  isUrl: (argument: Expression) => boolean = isUrlSyntax,
): HttpCallDescription | undefined {
  const callee = unwrapExpression(call.expression);
  if (ts.isIdentifier(callee) && callee.text === 'fetch') {
    return { library: 'fetch', receiver: callee, optionsIndex: 1, limitKeys: ['signal'], limitProperty: 'signal' };
  }
  if (ts.isIdentifier(callee) && isAxiosReceiver(callee)) {
    const [first, second] = call.arguments;
    // `axios(config)` and `axios(url, config)`: a lone argument is the config unless it is a URL.
    const isConfig = !!first && (ts.isObjectLiteralExpression(unwrapExpression(first)) || (!second && !isUrl(first)));
    return {
      library: 'axios',
      receiver: callee,
      optionsIndex: isConfig ? 0 : 1,
      limitKeys: ['timeout', 'signal'],
      limitProperty: 'timeout',
    };
  }
  if (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) {
    const method = staticMemberName(callee);
    const receiver = unwrapExpression(callee.expression);
    if (!method || !Object.hasOwn(axiosMethods, method) || !ts.isIdentifier(receiver) || !isAxiosReceiver(receiver)) {
      return;
    }
    return {
      library: 'axios',
      receiver,
      optionsIndex: axiosMethods[method].optionsIndex,
      limitKeys: ['timeout', 'signal'],
      limitProperty: 'timeout',
    };
  }
}

function importsClientModule(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some((statement) => {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) return false;
    const specifier = statement.moduleSpecifier.text;
    if (specifier === 'client-only') return true;
    const bindings = statement.importClause?.namedBindings;
    if (specifier !== 'react' || statement.importClause?.isTypeOnly || !bindings || !ts.isNamedImports(bindings)) {
      return false;
    }
    return bindings.elements.some(
      (element) => !element.isTypeOnly && reactHooks.has((element.propertyName ?? element.name).text),
    );
  });
}

function isImmediatelyInvoked(node: Node): boolean {
  let expression = node;
  while (ts.isParenthesizedExpression(expression.parent)) expression = expression.parent;
  return ts.isCallExpression(expression.parent) && expression.parent.expression === expression;
}

// Unguarded `window.x` or `document.x` while the module loads throws in Node, so the file only runs
// in a browser.
function readsBrowserGlobalOnLoad(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  function visit(node: Node): boolean {
    if (ts.isFunctionLike(node)) {
      const body = 'body' in node ? node.body : undefined;
      return isImmediatelyInvoked(node) && body ? visit(body) : false;
    }
    if (
      ts.isIfStatement(node) ||
      ts.isConditionalExpression(node) ||
      ts.isTryStatement(node) ||
      ts.isTypeOfExpression(node) ||
      (ts.isBinaryExpression(node) &&
        [ts.SyntaxKind.AmpersandAmpersandToken, ts.SyntaxKind.BarBarToken].includes(node.operatorToken.kind))
    )
      return false;
    if (
      ts.isPropertyAccessExpression(node) &&
      ts.isIdentifier(node.expression) &&
      browserGlobals.has(node.expression.text) &&
      isUnshadowedGlobal(node.expression, node.expression.text, checker)
    )
      return true;
    return ts.forEachChild(node, visit) ?? false;
  }
  return sourceFile.statements.some(visit);
}

// Browser code and test files talk to their own servers; a missing timeout there is not a server
// hazard.
function isTestFile(sourceFile: SourceFile): boolean {
  return testPathKindInProject(sourceFile.fileName, testRelativePath) !== undefined;
}

function isClientFile(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  if (isTestFile(sourceFile)) return true;
  const known = clientFiles.get(sourceFile);
  if (known !== undefined) return known;
  const fileName = normalizeSlashes(sourceFile.fileName);
  const isClient =
    clientExtensions.test(fileName) ||
    clientOnlyDirectory.test(fileName) ||
    hasUseClientDirective(sourceFile) ||
    importsClientModule(sourceFile) ||
    readsBrowserGlobalOnLoad(sourceFile, checker);
  clientFiles.set(sourceFile, isClient);
  return isClient;
}

// The global fetch (lib.dom, undici or an ambient declaration), not a function the project named `fetch`.
function isGlobalFetch(callee: Identifier, context: RuleContext): boolean {
  return isUnshadowedGlobal(callee, 'fetch', context.checker);
}

// A project may declare its own global `fetch`, such as a cache lookup by id. No Fetch call takes these as its URL.
function isNonUrlPrimitive(argument: Expression, checker: CheckerAdapter): boolean {
  const nonUrlFlags = ts.TypeFlags.NumberLike | ts.TypeFlags.BigIntLike | ts.TypeFlags.BooleanLike;
  const type = checker.getTypeAtLocation(argument);
  const members = type.isUnion() && type.types ? type.types : [type];
  return members.every((member) => (member.flags & nonUrlFlags) !== 0);
}

function startsRootRelative(text: string): boolean {
  return text.startsWith('/') && !text.startsWith('//');
}

// Node's fetch rejects a URL without an origin, so `fetch('/api/x')` only ever runs in a browser.
// `known` answers each initializer once; one still being resolved is false, which stops a const that
// refers to itself.
function isRootRelativeUrl(
  argument: Expression,
  checker: CheckerAdapter,
  known = new Map<Expression, boolean>(),
): boolean {
  let url: Expression | undefined = unwrapExpression(argument);
  if (ts.isIdentifier(url)) url = constInitializer(url, checker);
  if (!url) return false;
  const answer = known.get(url);
  if (answer !== undefined) return answer;
  known.set(url, false);
  const isRelative = ts.isConditionalExpression(url)
    ? [url.whenTrue, url.whenFalse].every((branch) => isRootRelativeUrl(branch, checker, known))
    : ((ts.isStringLiteral(url) || ts.isNoSubstitutionTemplateLiteral(url)) && startsRootRelative(url.text)) ||
      (ts.isTemplateExpression(url) && startsRootRelative(url.head.text));
  known.set(url, isRelative);
  return isRelative;
}

function isRequestObject(argument: Expression, context: RuleContext): boolean {
  return context.checker.getTypeAtLocation(argument).getSymbol()?.name === 'Request';
}

// True when the options literal is known to lack every limit key: a later spread of anything but a
// literal, or a dynamic computed key, could supply one.
function literalLacksLimit(literal: ObjectLiteralExpression, limitKeys: readonly string[]): boolean {
  return limitKeys.every((key) => effectiveProperty(literal, key) === undefined);
}

function mayInheritFetchSignal(literal: ObjectLiteralExpression, checker: CheckerAdapter, depth = 0): boolean {
  if (effectiveProperty(literal, 'signal') !== undefined) return false;
  for (const property of literal.properties) {
    if (
      !ts.isPropertyAssignment(property) ||
      ts.isComputedPropertyName(property.name) ||
      staticPropertyName(property.name) !== '__proto__'
    )
      continue;

    const prototype = unwrapExpression(property.initializer);
    if (prototype.kind === ts.SyntaxKind.NullKeyword) return false;
    if (depth >= maxFetchPrototypeDepth || !ts.isObjectLiteralExpression(prototype)) return true;
    return (
      isEffectivelySet(prototype, 'signal', checker) !== false || mayInheritFetchSignal(prototype, checker, depth + 1)
    );
  }
  return false;
}

function lacksFetchSignal(literal: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  return isEffectivelySet(literal, 'signal', checker) === false && !mayInheritFetchSignal(literal, checker);
}

// `{ ...options, headers }` where `options` is a parameter of a helper whose every caller passes
// options without a signal: the spread cannot supply one, so the request has no deadline.
function spreadsOmitSignal(literal: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  return literal.properties.every((property) => {
    if (!ts.isSpreadAssignment(property)) {
      const name = staticPropertyName(property.name, checker);
      return name !== undefined && name !== 'signal';
    }
    const spread = unwrapExpression(property.expression);
    // A literal spread is judged by `isEffectivelySet`, which also guards the getters it runs.
    if (ts.isObjectLiteralExpression(spread)) return false;
    return callersOmitSignal(spread, checker, (options) => lacksFetchSignal(options, checker));
  });
}

// A const options object, unless the file may write or delete a limit property.
function unchangedOptionsLiteral(
  identifier: Identifier,
  limitKeys: readonly string[],
  checker: CheckerAdapter,
): ObjectLiteralExpression | undefined {
  const literal = constInitializer(identifier, checker);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  if (literal.getSourceFile() !== identifier.getSourceFile()) return;
  const truthyKeys = limitKeys.filter((key) => {
    const property = effectiveProperty(literal, key);
    return (
      !property ||
      property === 'unknown' ||
      property.parent !== literal ||
      !ts.isPropertyAssignment(property) ||
      !staticFalsy(property.initializer, checker)
    );
  });
  if (!mayWriteLimit(literal, identifier, limitKeys, truthyKeys, checker)) return literal;
}

function hasBrowserOnlyOption(literal: ObjectLiteralExpression): boolean {
  return literal.properties.some((property) => {
    const key = staticPropertyName(property.name);
    return key !== undefined && browserOnlyFetchOptions.has(key);
  });
}

// The array element a call belongs to, looking through `.catch()` / `.then()` chains and `await`.
function raceElement(call: CallExpression): Node {
  let element: Node = call;
  while (
    ts.isParenthesizedExpression(element.parent) ||
    ts.isAwaitExpression(element.parent) ||
    (ts.isPropertyAccessExpression(element.parent) && element.parent.expression === element) ||
    (ts.isCallExpression(element.parent) && element.parent.expression === element)
  )
    element = element.parent;
  return element;
}

function hasTimerDeadline(expression: Expression, checker?: CheckerAdapter): boolean {
  if (timerDeadline.test(expression.getText())) return true;
  if (!checker) return false;
  const unwrapped = unwrapExpression(expression);
  if (!ts.isIdentifier(unwrapped)) return false;
  const initializer = constInitializer(unwrapped, checker);
  return Boolean(initializer && timerDeadline.test(initializer.getText()));
}

// `Promise.race([fetch(url), delay])` stops waiting on its own deadline.
function isRacedAgainstTimer(call: CallExpression, checker?: CheckerAdapter): boolean {
  const element = raceElement(call);
  const list = element.parent;
  const race = list.parent;
  if (
    !ts.isArrayLiteralExpression(list) ||
    !ts.isCallExpression(race) ||
    !ts.isPropertyAccessExpression(race.expression)
  )
    return false;
  const { expression, name } = race.expression;
  if (!ts.isIdentifier(expression) || expression.text !== 'Promise' || name.text !== 'race') return false;
  return list.elements.some((sibling) => sibling !== element && hasTimerDeadline(sibling, checker));
}

function firstUrlText(call: CallExpression): string | undefined {
  const url = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (!url) return;
  if (ts.isStringLiteral(url) || ts.isNoSubstitutionTemplateLiteral(url)) return url.text;
  if (ts.isTemplateExpression(url)) return url.head.text;
}

function contextualReason(call: CallExpression, { raced, browserOptions }: TimeoutEvidence): string | undefined {
  const fileName = rootRelativePath(call.getSourceFile().fileName);
  if (toolingPath.test(fileName) || isOneOffTaskFile(call, fileName)) {
    return 'Runs in a script or release tool rather than a request path; assess only if it shares a process with request handling.';
  }
  if (sdkPath.test(fileName)) {
    return 'Client SDK code that usually runs in the browser; assess only if it is also used from a server.';
  }
  if (raced) {
    return 'The surrounding Promise.race stops the caller waiting, but the request itself is not aborted and keeps its socket until the upstream answers.';
  }
  if (browserOptions) {
    return 'The fetch options (mode or credentials) suggest browser code, though Node accepts them; assess only if this also runs on a server.';
  }
  if (loopbackUrl.test(firstUrlText(call) ?? '')) {
    return 'Calls a service on this machine (loopback address); assess only if that service can hang.';
  }
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  const target = describeCall(
    node,
    (receiver) => receiver.text === 'axios' || importsDefaultAxios(receiver, context.checker),
    (argument) => isUrlSyntax(argument) || mayBeUrlType(context.checker.getTypeAtLocation(argument), context.checker),
  );
  if (!target) return;
  const sourceFile = node.getSourceFile();
  if (node.arguments.length === 0 || node.arguments.some(ts.isSpreadElement)) return;
  // A loader or route handler runs on the server even when its module also renders components.
  const serverCode = runsOnServerInJsxFile(node);
  if (serverCode ? isTestFile(sourceFile) : isClientFile(sourceFile, context.checker)) return;
  const runtime = classifyExecutionContext(sourceFile, context.program).runtime;
  if (target.library === 'fetch' && runtime === 'browser' && !serverCode) return;
  const evidence: TimeoutEvidence = { raced: false, browserOptions: false };
  if (target.library === 'fetch') {
    if (!isGlobalFetch(target.receiver, context) || isRequestObject(node.arguments[0], context)) return;
    if (isRootRelativeUrl(node.arguments[0], context.checker)) return;
    if (isNonUrlPrimitive(node.arguments[0], context.checker)) return;
    evidence.raced = isRacedAgainstTimer(node, context.checker);
  } else if (
    !isDefaultAxios(target.receiver, context) ||
    hasPriorAxiosTimeout(node, target.receiver, context.checker)
  ) {
    return;
  }
  const options = node.arguments[target.optionsIndex];
  if (options) {
    let literal: Expression | undefined = unwrapExpression(options);
    if (ts.isIdentifier(literal)) literal = unchangedOptionsLiteral(literal, target.limitKeys, context.checker);
    if (
      !literal ||
      !ts.isObjectLiteralExpression(literal) ||
      !(
        target.limitKeys.every((key) => isEffectivelySet(literal, key, context.checker) === false) ||
        (target.library === 'fetch' && spreadsOmitSignal(literal, context.checker))
      ) ||
      (target.library === 'fetch' && mayInheritFetchSignal(literal, context.checker))
    ) {
      return;
    }
    evidence.browserOptions = target.library === 'fetch' && hasBrowserOnlyOption(literal);
  }
  context.report(node, rule, message(target), contextualReason(node, evidence));
}

function isAwsSdkClient(node: Node, context: PerformanceRuleContext): boolean {
  const declaration = context.checker.getResolvedSignature(node)?.declaration;
  const filename = declaration && normalizeSlashes(declaration.getSourceFile().fileName);
  return !!filename && filename.includes('/node_modules/@aws-sdk/client-');
}

function isPrivateMember(member: PropertyDeclaration): boolean {
  return (
    ts.isPrivateIdentifier(member.name) ||
    !!member.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.PrivateKeyword)
  );
}

// Every use of the private field `this.<name>` within its class.
function privateFieldUses(classNode: ClassLikeDeclaration, name: string): PropertyAccessExpression[] | undefined {
  const member = classNode.members.find(
    (candidate): candidate is PropertyDeclaration =>
      ts.isPropertyDeclaration(candidate) && candidate.name.getText() === name,
  );
  if (!member || !isPrivateMember(member)) return;
  const uses: PropertyAccessExpression[] = [];
  (function visit(node: Node): void {
    if (
      ts.isPropertyAccessExpression(node) &&
      node.expression.kind === ts.SyntaxKind.ThisKeyword &&
      node.name.getText() === name
    )
      uses.push(node);
    ts.forEachChild(node, visit);
  })(classNode);
  return uses;
}

// Every use of a non-exported const in its file.
function constUses(declaration: VariableDeclaration, checker: CheckerAdapter): Identifier[] | undefined {
  const statement = declaration.parent.parent;
  if (!(declaration.parent.flags & ts.NodeFlags.Const) || !ts.isIdentifier(declaration.name)) return;
  if (
    ts.isVariableStatement(statement) &&
    statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return;
  return bindingUses(declaration, checker);
}

// The uses of the variable or private field that holds this client, when every one of them is
// visible here.
function clientUses(node: Node, checker: CheckerAdapter): ClientUse[] | undefined {
  let expression = node;
  while (ts.isParenthesizedExpression(expression.parent)) expression = expression.parent;
  const holder = expression.parent;
  if (ts.isVariableDeclaration(holder) && holder.initializer === expression) return constUses(holder, checker);
  const classNode = ts.findAncestor(holder, ts.isClassLike);
  if (!classNode) return;
  if (ts.isPropertyDeclaration(holder) && holder.initializer === expression) {
    return privateFieldUses(classNode, holder.name.getText());
  }
  if (
    ts.isBinaryExpression(holder) &&
    holder.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    holder.right === expression &&
    ts.isPropertyAccessExpression(holder.left) &&
    holder.left.expression.kind === ts.SyntaxKind.ThisKeyword
  ) {
    return privateFieldUses(classNode, holder.left.name.getText())?.filter((use) => use !== holder.left);
  }
}

// `client.send(command, { abortSignal })` sets its own deadline.
function isLimitedSend(use: ClientUse): boolean {
  const access = use.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== use || access.name.text !== 'send') return false;
  const call = access.parent;
  if (!ts.isCallExpression(call) || call.expression !== access) return false;
  const options = call.arguments[1] && unwrapExpression(call.arguments[1]);
  return (
    !!options &&
    ts.isObjectLiteralExpression(options) &&
    options.properties.some((property) => staticPropertyName(property.name) === 'abortSignal')
  );
}

// Uses that make no request: a presence check, or presigning a URL locally.
function isOfflineUse(use: ClientUse): boolean {
  const parent = use.parent;
  if (ts.isPrefixUnaryExpression(parent) && parent.operator === ts.SyntaxKind.ExclamationToken) return true;
  if (ts.isIfStatement(parent) && parent.expression === use) return true;
  return (
    ts.isCallExpression(parent) &&
    parent.arguments[0] === use &&
    ts.isIdentifier(parent.expression) &&
    parent.expression.text === 'getSignedUrl'
  );
}

function everySendHasDeadline(node: Node, checker: CheckerAdapter): boolean {
  const uses = clientUses(node, checker);
  if (!uses) return false;
  const sends = uses.filter(isLimitedSend);
  return sends.length > 0 && uses.every((use) => sends.includes(use) || isOfflineUse(use));
}

// AWS SDK v3 clients default to no request or connection timeout, so a hung endpoint holds the
// caller.
function checkAwsClient(node: NewExpression, context: PerformanceRuleContext): void {
  const callee = node.expression;
  const name = ts.isIdentifier(callee) ? callee : ts.isPropertyAccessExpression(callee) ? callee.name : undefined;
  if (!name?.text.endsWith('Client') || isClientFile(node.getSourceFile(), context.checker)) return;
  const [config] = node.arguments ?? [];
  if (config) {
    const literal = unwrapExpression(config);
    if (!ts.isObjectLiteralExpression(literal) || !literalLacksLimit(literal, ['requestHandler'])) return;
  }
  if (!isAwsSdkClient(node, context) || everySendHasDeadline(node, context.checker)) return;
  context.report(
    node,
    rule,
    `\`new ${name.text}()\` has no \`requestHandler\` timeouts, and AWS SDK v3 waits indefinitely by default, so a slow or hung endpoint holds every request that calls it and can exhaust the server's sockets. ` +
      'Pass `requestHandler: { requestTimeout: 30_000, connectionTimeout: 5_000 }` (pick limits that fit the largest expected transfer).',
  );
}

function message(target: HttpCallDescription): string {
  if (target.library === 'fetch') {
    return (
      '`fetch()` has no overall timeout (Node waits up to 5 minutes for response headers and again between body chunks, the undici defaults), ' +
      'so a slow or hung upstream holds this request (and its socket) for that long, and a few stuck upstream calls can exhaust the server. Pass `signal: AbortSignal.timeout(10_000)` ' +
      '(pick a limit that fits this API) and handle the resulting `TimeoutError`. Skip it only for streams that are meant to stay open.'
    );
  }
  return (
    '`axios` call has no timeout (axios waits forever by default), so a slow or hung upstream holds this request ' +
    '(and its socket) indefinitely, and a few stuck calls can exhaust the server. Pass `timeout: 10_000` ' +
    '(pick a limit that fits this API) or set it once with `axios.create({ timeout })`. Skip it only for long-lived streams.'
  );
}

export {
  check,
  checkAwsClient,
  contextualReason,
  describeCall,
  isClientFile,
  isDefaultAxios,
  isGlobalFetch,
  isRacedAgainstTimer,
  isUrlSyntax,
  unchangedOptionsLiteral,
  unwrapExpression as skipParentheses,
};
